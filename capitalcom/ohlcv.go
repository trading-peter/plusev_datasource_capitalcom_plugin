package capitalcom

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange"
	tt "github.com/plusev-terminal/go-plugin-common/v2/trading"
)

// GetOHLCV serves historical candles in chronological order, the candle in
// progress last (IsClosed=false). A window that holds no candle — a market
// closed through it — answers the newest candles that end at its end.
func (c *Client) GetOHLCV(params exchange.GetOHLCVParams) ([]tt.OHLCVRecord, error) {
	return c.prices(params.Market.Symbol, params.Timeframe, params.StartTime, params.EndTime, params.Limit)
}

// GetRecentOHLCV serves the newest limit candles.
func (c *Client) GetRecentOHLCV(params exchange.GetOHLCVParams) ([]tt.OHLCVRecord, error) {
	return c.prices(params.Market.Symbol, params.Timeframe, nil, nil, params.Limit)
}

// prices calls GET /prices/{epic}.
func (c *Client) prices(epic, timeframe string, start, end *time.Time, limit int) ([]tt.OHLCVRecord, error) {
	epic = strings.TrimSpace(epic)
	if epic == "" {
		return nil, fmt.Errorf("market symbol is required")
	}

	resolution, barSeconds, err := ResolutionForTimeframe(timeframe)
	if err != nil {
		return nil, err
	}

	if limit <= 0 {
		limit = DefaultLimit
	}

	limit = min(limit, MaxLimit)

	nowTime := now()
	from, to, ok := PriceWindow(start, end, nowTime, barSeconds)
	if !ok {
		return []tt.OHLCVRecord{}, nil
	}

	query := url.Values{"resolution": {resolution}, "max": {strconv.Itoa(limit)}}
	if from != nil {
		query.Set("from", from.UTC().Format(apiTimeFormat))
	}

	if to != nil {
		query.Set("to", to.UTC().Format(apiTimeFormat))
	}

	path := "/api/v1/prices/" + url.PathEscape(epic)

	var out pricesResponse
	if _, err := c.call("GET", path, query, nil, &out); err != nil {
		if !NoPrices(err) {
			return nil, fmt.Errorf("failed to fetch %s candles of %s: %w", resolution, epic, err)
		}

		// The venue answers a window without one candle — a market closed
		// through it, GOLD over a weekend — with error.prices.not-found
		// (measured 2026-12-27); a missing market is error.not-found.epic and
		// stays an error. What the caller sees at the window's end is the
		// newest candles up to it: a chart opened on a Sunday shows Friday's
		// session, and a page of older history skips the closure. Nothing
		// anchors that without an end — nothing exists from start on — and a
		// market without any candle before the end answers empty as well.
		if from == nil || to == nil {
			return []tt.OHLCVRecord{}, nil
		}

		latest := url.Values{"resolution": {resolution}, "max": {strconv.Itoa(limit)}, "to": {to.UTC().Format(apiTimeFormat)}}
		if _, err := c.call("GET", path, latest, nil, &out); err != nil {
			if !NoPrices(err) {
				return nil, fmt.Errorf("failed to fetch %s candles of %s: %w", resolution, epic, err)
			}

			return []tt.OHLCVRecord{}, nil
		}

		// these candles lie before start by construction; the window must not clip them
		return priceRecords(out.Prices, c.priceSide, barSeconds, nowTime), nil
	}

	records := priceRecords(out.Prices, c.priceSide, barSeconds, nowTime)
	if start != nil || end != nil {
		records = withinWindow(records, start, end)
	}

	return records, nil
}

// PriceWindow resolves the from/to bounds of a prices request (nil = not
// sent), and ok=false when the request asks for a range that holds nothing.
//
// The venue serves the OLDEST max candles of a [from, to] window (to is
// inclusive; measured 2026-12-25: from 23:00 + to 23:10 + max=3 answers
// 23:00, 23:01, 23:02), which is the forward-fill the host's pagers rely
// on. So every case sends max=limit and lets from/to pick the anchor:
//
//	no start, no end → the newest limit candles
//	end only         → the newest limit candles ending at end
//	start only       → limit candles forward from start
//	start + end      → limit candles forward from start, clipped at end
//
// A window may span at most 999 candles — exactly 1000 minutes of MINUTE
// candles is refused with error.invalid.max.daterange (measured 2026-12-25)
// — so a wider window drops its end: from + max serves the oldest limit
// candles from start either way, and the caller's end is applied to the
// answer instead.
//
// A future end is clipped to now (the venue refuses a future bound with
// error.invalid.daterange); a start in the future, or after end, serves
// nothing instead of an error. A zero nowTime disables the clipping.
//
// A window that holds no candle at all is not decided here — the venue only
// reveals it by answering error.prices.not-found; see prices.
func PriceWindow(start, end *time.Time, nowTime time.Time, barSeconds int64) (from, to *time.Time, ok bool) {
	if end != nil && !nowTime.IsZero() && end.After(nowTime) {
		clipped := nowTime
		end = &clipped
	}

	if start != nil {
		if end != nil && start.After(*end) {
			return nil, nil, false
		}

		if !nowTime.IsZero() && start.After(nowTime) {
			return nil, nil, false
		}
	}

	if start != nil && end != nil && end.Sub(*start) >= time.Duration(MaxLimit)*time.Duration(barSeconds)*time.Second {
		end = nil
	}

	return start, end, true
}

// withinWindow keeps the candles whose open time lies in [start, end].
func withinWindow(records []tt.OHLCVRecord, start, end *time.Time) []tt.OHLCVRecord {
	out := records[:0]
	for _, r := range records {
		open := time.Unix(r.OpenTime, 0)
		if (start != nil && open.Before(*start)) || (end != nil && open.After(*end)) {
			continue
		}

		out = append(out, r)
	}

	return out
}

// pickSide returns the chosen side of a bid/ask pair.
func pickSide(p *priceSide, side PriceSide) *float64 {
	if p == nil {
		return nil
	}

	if side == PriceAsk {
		return p.Ask
	}

	return p.Bid
}

// priceRecords converts the venue's candles (oldest first, bid/ask pairs)
// into contract records: OpenTime in seconds, prices as strings, the candle
// in progress flagged IsClosed=false. Rows with a missing side are dropped —
// a candle without a price is worse than a gap the caller can see.
func priceRecords(ticks []priceTick, side PriceSide, barSeconds int64, nowTime time.Time) []tt.OHLCVRecord {
	out := make([]tt.OHLCVRecord, 0, len(ticks))
	sorted := true

	for _, t := range ticks {
		openTime, err := time.Parse(apiTimeMillisFormat, strings.TrimSpace(t.SnapshotTimeUTC))
		if err != nil {
			continue
		}

		o := pickSide(t.OpenPrice, side)
		h := pickSide(t.HighPrice, side)
		l := pickSide(t.LowPrice, side)
		cl := pickSide(t.ClosePrice, side)
		if o == nil || h == nil || l == nil || cl == nil {
			continue
		}

		open := openTime.Unix()
		if len(out) > 0 && open < out[len(out)-1].OpenTime {
			sorted = false
		}

		closed := true
		if !nowTime.IsZero() {
			closed = !openTime.Add(time.Duration(barSeconds) * time.Second).After(nowTime)
		}

		volume := "0"
		if t.LastTradedVolume != nil {
			volume = num(*t.LastTradedVolume)
		}

		out = append(out, tt.OHLCVRecord{
			OpenTime: open,
			Open:     num(*o),
			High:     num(*h),
			Low:      num(*l),
			Close:    num(*cl),
			Volume:   volume,
			IsClosed: closed,
		})
	}

	if !sorted {
		sort.SliceStable(out, func(i, j int) bool { return out[i].OpenTime < out[j].OpenTime })
	}

	return out
}
