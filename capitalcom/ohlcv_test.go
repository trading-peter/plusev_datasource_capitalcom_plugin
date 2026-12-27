package capitalcom

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	rt "github.com/plusev-terminal/go-plugin-common/v2/requester/types"
	"time"

	"github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange"
	tt "github.com/plusev-terminal/go-plugin-common/v2/trading"
)

func at(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}

	return &t
}

func str(t *time.Time) string {
	if t == nil {
		return ""
	}

	return t.Format(time.RFC3339)
}

func ohlcvParams(symbol, timeframe string, limit int) exchange.GetOHLCVParams {
	return exchange.GetOHLCVParams{Market: tt.Market{Symbol: symbol, AssetType: tt.AssetTypePerpetual}, Timeframe: timeframe, Limit: limit}
}

// Measured against the live API (2026-12-25, /prices/BTCUSD):
//
//	no from/to, max=N   → newest N candles
//	from + to (no max)  → up to 10 from `from`, to inclusive
//	from + to + max=3   → the OLDEST 3 of the window
//	from + max          → oldest max candles forward
//	to + max            → newest max candles ending at to
//	a window of exactly 1000 candles → error.invalid.max.daterange
func TestPriceWindow(t *testing.T) {
	nowTime := time.Date(2026, 12, 25, 23, 37, 52, 0, time.UTC)
	minute := int64(60)

	cases := []struct {
		name             string
		start, end       *time.Time
		wantFrom, wantTo string
		ok               bool
	}{
		{"newest", nil, nil, "", "", true},
		{"end only", nil, at("2026-12-25T23:10:00Z"), "", "2026-12-25T23:10:00Z", true},
		{"future end clips to now", nil, at("2030-01-01T00:00:00Z"), "", "2026-12-25T23:37:52Z", true},
		{"start only", at("2026-12-25T23:00:00Z"), nil, "2026-12-25T23:00:00Z", "", true},
		{"start + end keeps both", at("2026-12-25T23:00:00Z"), at("2026-12-25T23:10:00Z"), "2026-12-25T23:00:00Z", "2026-12-25T23:10:00Z", true},
		{"999 candles still sends to", at("2026-12-25T06:58:00Z"), at("2026-12-25T23:37:00Z"), "2026-12-25T06:58:00Z", "2026-12-25T23:37:00Z", true},
		{"1000 candles drops to (the venue refuses the window)", at("2026-12-25T06:57:00Z"), at("2026-12-25T23:37:00Z"), "2026-12-25T06:57:00Z", "", true},
		{"future start serves nothing", at("2030-01-01T00:00:00Z"), nil, "", "", false},
		{"start after end serves nothing", at("2026-12-25T23:20:00Z"), at("2026-12-25T23:10:00Z"), "", "", false},
	}

	for _, c := range cases {
		from, to, ok := PriceWindow(c.start, c.end, nowTime, minute)
		if ok != c.ok {
			t.Fatalf("%s: ok = %v, want %v", c.name, ok, c.ok)
		}

		if str(from) != c.wantFrom || str(to) != c.wantTo {
			t.Fatalf("%s: from/to = %s / %s, want %s / %s", c.name, str(from), str(to), c.wantFrom, c.wantTo)
		}
	}
}

func TestPriceRecords(t *testing.T) {
	nowTime := time.Date(2026, 12, 25, 23, 37, 52, 0, time.UTC)
	ticks := []priceTick{
		{SnapshotTimeUTC: "2026-12-25T23:36:00", OpenPrice: &priceSide{Bid: f(1), Ask: f(2)}, ClosePrice: &priceSide{Bid: f(1.5), Ask: f(2.5)}, HighPrice: &priceSide{Bid: f(1.6), Ask: f(2.6)}, LowPrice: &priceSide{Bid: f(0.9), Ask: f(1.9)}, LastTradedVolume: f(12)},
		{SnapshotTimeUTC: "2026-12-25T23:37:00", OpenPrice: &priceSide{Bid: f(1.5), Ask: f(2.5)}, ClosePrice: &priceSide{Bid: f(1.7), Ask: f(2.7)}, HighPrice: &priceSide{Bid: f(1.7), Ask: f(2.7)}, LowPrice: &priceSide{Bid: f(1.4), Ask: f(2.4)}},
		{SnapshotTimeUTC: "2026-12-25T23:35:00", OpenPrice: &priceSide{Bid: nil, Ask: f(2)}, ClosePrice: &priceSide{Bid: f(1), Ask: f(2)}, HighPrice: &priceSide{Bid: f(1), Ask: f(2)}, LowPrice: &priceSide{Bid: f(1), Ask: f(2)}},
	}

	bid := priceRecords(ticks, PriceBid, 60, nowTime)
	if len(bid) != 2 {
		t.Fatalf("a candle without the chosen side is dropped: %d records", len(bid))
	}

	if want := int64(1798241760); bid[0].OpenTime != want { // 2026-12-25T23:36:00Z
		t.Fatalf("first record open = %d, want %d", bid[0].OpenTime, want)
	}

	if bid[0].Open != "1" || bid[0].High != "1.6" || bid[0].Low != "0.9" || bid[0].Close != "1.5" || bid[0].Volume != "12" || !bid[0].IsClosed {
		t.Fatalf("closed candle: %+v", bid[0])
	}

	if bid[1].IsClosed {
		t.Fatalf("the candle in progress (23:37, now is 23:37:52) must not be closed: %+v", bid[1])
	}

	if bid[1].Volume != "0" {
		t.Fatalf("a candle without volume reports 0, got %q", bid[1].Volume)
	}

	// on the ask side the third candle has prices too: three records
	ask := priceRecords(ticks, PriceAsk, 60, nowTime)
	if len(ask) != 3 || ask[0].OpenTime != 1798241700 || ask[1].Open != "2" || ask[1].Close != "2.5" {
		t.Fatalf("ask side: %+v", ask)
	}
}

func TestPriceRecordsSortsNewestFirstInput(t *testing.T) {
	ticks := []priceTick{
		{SnapshotTimeUTC: "2026-12-25T23:37:00", OpenPrice: &priceSide{Bid: f(3)}, ClosePrice: &priceSide{Bid: f(3)}, HighPrice: &priceSide{Bid: f(3)}, LowPrice: &priceSide{Bid: f(3)}},
		{SnapshotTimeUTC: "2026-12-25T23:36:00", OpenPrice: &priceSide{Bid: f(2)}, ClosePrice: &priceSide{Bid: f(2)}, HighPrice: &priceSide{Bid: f(2)}, LowPrice: &priceSide{Bid: f(2)}},
	}

	records := priceRecords(ticks, PriceBid, 60, time.Time{})
	if len(records) != 2 || records[0].OpenTime != 1798241760 || records[1].OpenTime != 1798241820 {
		t.Fatalf("records must be chronological: %+v", records)
	}
}

func TestWithinWindow(t *testing.T) {
	records := []tt.OHLCVRecord{{OpenTime: 100}, {OpenTime: 200}, {OpenTime: 300}}
	got := withinWindow(records, at("1970-01-01T00:01:50Z"), at("1970-01-01T00:05:00Z"))
	if len(got) != 2 || got[0].OpenTime != 200 || got[1].OpenTime != 300 {
		t.Fatalf("window keeps open times in [start, end]: %+v", got)
	}
}

// prices sends the query the measured semantics need: max always, from/to
// only where they anchor something, the endpoint as the rate key.
func TestPricesQuery(t *testing.T) {
	withClock(t, time.Date(2026, 12, 25, 23, 37, 52, 0, time.UTC))

	var query url.Values
	c, transport := testClient(t, func(req capturedRequest) *rt.Response {
		u, _ := url.Parse(req.URL)
		query = u.Query()
		return jsonResponse(200, `{"instrumentType":"CRYPTOCURRENCIES","prices":[{"snapshotTimeUTC":"2026-12-25T07:18:00","openPrice":{"bid":1,"ask":2},"closePrice":{"bid":1.5,"ask":2.5},"highPrice":{"bid":1.6,"ask":2.6},"lowPrice":{"bid":0.9,"ask":1.9},"lastTradedVolume":12}]}`)
	})

	start := time.Date(2026, 12, 25, 6, 57, 0, 0, time.UTC)
	end := time.Date(2026, 12, 25, 23, 37, 0, 0, time.UTC)
	records, err := c.prices("BTCUSD", "1m", &start, &end, 1000)
	if err != nil {
		t.Fatal(err)
	}

	if query.Get("resolution") != "MINUTE" || query.Get("max") != "1000" {
		t.Fatalf("resolution/max: %s", query.Encode())
	}

	if query.Get("from") != "2026-12-25T06:57:00" || query.Has("to") {
		t.Fatalf("a 1000-candle window must drop its end: %s", query.Encode())
	}

	if transport.last("GET", "/api/v1/prices/BTCUSD").RateKey != "/api/v1/prices" {
		t.Fatal("every epic must share the /prices rate bucket")
	}

	if len(records) != 1 || records[0].Open != "1" || !records[0].IsClosed {
		t.Fatalf("records: %+v", records)
	}
}

func TestPricesRejectUnsupportedTimeframeBeforeCalling(t *testing.T) {
	c, transport := testClient(t, func(req capturedRequest) *rt.Response { return jsonResponse(500, `{}`) })

	if _, err := c.GetRecentOHLCV(ohlcvParams("BTCUSD", "6h", 2)); err == nil {
		t.Fatal("an unsupported timeframe must fail before any request")
	}

	if len(transport.calls) != 0 {
		t.Fatalf("no request expected, got %d", len(transport.calls))
	}
}

// Measured against the live API (2026-12-27, /prices/GOLD on a Sunday): a
// window inside the weekend closure answers 404 error.prices.not-found;
// to + max without from answers the newest candles before it; an unknown
// epic is a different code, error.not-found.epic.
func TestPricesEmptyWindowAnswersNewestBeforeEnd(t *testing.T) {
	withClock(t, time.Date(2026, 12, 27, 19, 25, 10, 0, time.UTC))

	c, transport := testClient(t, func(req capturedRequest) *rt.Response {
		u, _ := url.Parse(req.URL)

		if u.Query().Has("from") {
			return jsonResponse(404, `{"errorCode":"error.prices.not-found"}`)
		}

		return jsonResponse(200, `{"instrumentType":"COMMODITIES","prices":[
			{"snapshotTimeUTC":"2026-12-25T20:00:00","openPrice":{"bid":3640.5},"closePrice":{"bid":3641},"highPrice":{"bid":3642},"lowPrice":{"bid":3639}},
			{"snapshotTimeUTC":"2026-12-25T21:00:00","openPrice":{"bid":3641},"closePrice":{"bid":3638.5},"highPrice":{"bid":3641.5},"lowPrice":{"bid":3637}}]}`)
	})

	start, end := time.Date(2026, 12, 26, 16, 25, 10, 0, time.UTC), time.Date(2026, 12, 27, 19, 25, 10, 0, time.UTC)
	records, err := c.prices("GOLD", "1h", &start, &end, 26)
	if err != nil {
		t.Fatalf("a closed market's empty window is not an error: %v", err)
	}

	// 2026-12-25T20:00:00Z and 21:00:00Z
	if len(records) != 2 || records[0].OpenTime != 1798228800 || records[0].Open != "3640.5" || records[1].OpenTime != 1798232400 || records[1].Close != "3638.5" || !records[1].IsClosed {
		t.Fatalf("Friday's last two hourly candles, oldest first: %+v", records)
	}

	calls := transport.count("GET", "/api/v1/prices/GOLD")
	if calls != 2 {
		t.Fatalf("the window request and one retry, got %d calls", calls)
	}

	latest, _ := url.Parse(transport.last("GET", "/api/v1/prices/GOLD").URL)
	if latest.Query().Has("from") || latest.Query().Get("to") != "2026-12-27T19:25:10" || latest.Query().Get("max") != "26" {
		t.Fatalf("the retry asks for the newest candles ending at the window's end: %s", latest.Query().Encode())
	}
}

func TestPricesEmptyWindowCases(t *testing.T) {
	closed := `{"errorCode":"error.prices.not-found"}`

	cases := []struct {
		name       string
		start, end *time.Time
		reply      func(calls int) *rt.Response
		want       int
		wantCalls  int
		wantErr    string
	}{
		{"no history at all", nil, nil, func(int) *rt.Response { return jsonResponse(404, closed) }, 0, 1, ""},
		{"nothing from start on", at("2026-12-26T16:25:10Z"), nil, func(int) *rt.Response { return jsonResponse(404, closed) }, 0, 1, ""},
		{"nothing before end", nil, at("2026-12-27T19:25:10Z"), func(int) *rt.Response { return jsonResponse(404, closed) }, 0, 1, ""},
		{"no candle before the window's end either", at("2026-12-26T16:25:10Z"), at("2026-12-27T19:25:10Z"), func(int) *rt.Response { return jsonResponse(404, closed) }, 0, 2, ""},
		{"unknown market stays an error", at("2026-12-26T16:25:10Z"), at("2026-12-27T19:25:10Z"), func(int) *rt.Response { return jsonResponse(404, `{"errorCode":"error.not-found.epic"}`) }, 0, 1, "error.not-found.epic"},
		{"a failing retry surfaces its error", at("2026-12-26T16:25:10Z"), at("2026-12-27T19:25:10Z"), func(calls int) *rt.Response {
			if calls == 1 {
				return jsonResponse(404, closed)
			}

			return jsonResponse(429, `{"errorCode":"error.too-many.requests"}`)
		}, 0, 2, "error.too-many.requests"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			calls := 0
			client, transport := testClient(t, func(req capturedRequest) *rt.Response {
				calls++

				return c.reply(calls)
			})

			records, err := client.prices("GOLD", "1h", c.start, c.end, 26)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("want error %q, got %v", c.wantErr, err)
				}
			} else if err != nil || len(records) != c.want {
				t.Fatalf("want %d candles and no error, got %d and %v", c.want, len(records), err)
			}

			if len(transport.calls) != c.wantCalls {
				t.Fatalf("want %d request(s), got %d", c.wantCalls, len(transport.calls))
			}
		})
	}
}

func TestPricesSurfacesVenueError(t *testing.T) {
	c, _ := testClient(t, func(req capturedRequest) *rt.Response {
		return jsonResponse(400, `{"errorCode":"error.invalid.max.daterange"}`)
	})

	_, err := c.GetRecentOHLCV(ohlcvParams("BTCUSD", "1m", 2))
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !strings.Contains(err.Error(), "error.invalid.max.daterange") {
		t.Fatalf("the venue's code must reach the caller: %v", err)
	}
}
