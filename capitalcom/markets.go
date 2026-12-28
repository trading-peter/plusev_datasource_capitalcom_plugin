package capitalcom

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	tt "github.com/plusev-terminal/go-plugin-common/v2/trading"
)

// cryptoInstrumentType is the venue's type of cryptocurrency CFDs.
const cryptoInstrumentType = "CRYPTOCURRENCIES"

// marketDetailBatch is the largest number of epics one details request takes
// (the venue refuses more with error.too-many.epics).
const marketDetailBatch = 50

// pageBatches is how many details requests one page of MarketsPage makes.
const pageBatches = 4

// GetMarkets lists the venue's markets in the configured scope.
//
// GET /markets is one ~3.5 MB document of flat summary rows (7,947 markets
// on 2026-12-25) that lacks the dealing rules; those live on the detail
// node, fetched 50 epics at a time through GET /markets?epics=. A failing
// details batch logs and continues — a market without rules still charts,
// it only loses its size and step hints.
func (c *Client) GetMarkets() ([]tt.Market, error) {
	var list marketsResponse
	if _, err := c.call("GET", "/api/v1/markets", nil, nil, &list); err != nil {
		return nil, fmt.Errorf("failed to list markets: %w", err)
	}

	var rows []marketRow
	for _, row := range list.Markets {
		if row.Epic != "" && c.marketScope.inScope(row.InstrumentType) {
			rows = append(rows, row)
		}
	}

	details := make(map[string]marketDetail, len(rows))

	for start := 0; start < len(rows); start += marketDetailBatch {
		end := min(start+marketDetailBatch, len(rows))

		epics := make([]string, 0, end-start)
		for _, row := range rows[start:end] {
			epics = append(epics, row.Epic)
		}

		query := url.Values{"epics": {strings.Join(epics, ",")}}

		var batch marketDetailsResponse
		if _, err := c.call("GET", "/api/v1/markets", query, nil, &batch); err != nil {
			c.log.ErrorWithData("Failed to fetch market details", map[string]any{
				"error": err.Error(),
				"first": epics[0],
				"count": len(epics),
			})
			continue
		}

		for _, d := range batch.MarketDetails {
			if d.Instrument.Epic != "" {
				details[d.Instrument.Epic] = d
			}
		}
	}

	markets := make([]tt.Market, 0, len(rows))
	for _, row := range rows {
		d, ok := details[row.Epic]
		if !ok {
			// rules unavailable for this batch: still list the market
			d = marketDetail{Instrument: instrument{Epic: row.Epic, Symbol: row.Symbol, Expiry: row.Expiry, Name: row.InstrumentName, LotSize: row.LotSize, Type: row.InstrumentType}, Snapshot: snapshot{MarketStatus: row.MarketStatus, MarketModes: row.MarketModes}}
		}

		markets = append(markets, MarketFromDetail(row, d))
	}

	return markets, nil
}

// MarketsPage is GetMarkets in pages, for a host that fetches the list as
// several short commands so that an order never waits behind the whole
// download. The first call reads the summary and answers no markets, only
// the cursor: the epics still to resolve. Every later call resolves
// pageBatches batches and answers them with the cursor of what remains, ""
// at the end. Nothing is kept between the calls but the session, so the host
// may ask for a failed page again and nothing is lost; a failed page is an
// error, never a market without its rules.
func (c *Client) MarketsPage(cursor string) ([]tt.Market, string, error) {
	if cursor == "" {
		var list marketsResponse
		if _, err := c.call("GET", "/api/v1/markets", nil, nil, &list); err != nil {
			return nil, "", fmt.Errorf("failed to list markets: %w", err)
		}

		var epics []string
		for _, row := range list.Markets {
			if row.Epic != "" && c.marketScope.inScope(row.InstrumentType) {
				epics = append(epics, row.Epic)
			}
		}

		return []tt.Market{}, strings.Join(epics, ","), nil
	}

	epics := strings.Split(cursor, ",")
	markets := make([]tt.Market, 0, pageBatches*marketDetailBatch)

	for range pageBatches {
		if len(epics) == 0 {
			break
		}

		n := min(marketDetailBatch, len(epics))

		query := url.Values{"epics": {strings.Join(epics[:n], ",")}}

		var batch marketDetailsResponse
		if _, err := c.call("GET", "/api/v1/markets", query, nil, &batch); err != nil {
			return nil, "", err
		}

		for _, d := range batch.MarketDetails {
			if d.Instrument.Epic != "" {
				markets = append(markets, MarketFromDetail(marketRow{}, d))
			}
		}

		epics = epics[n:]
	}

	return markets, strings.Join(epics, ","), nil
}

// GetMarket returns one market by epic.
func (c *Client) GetMarket(epic string) (tt.Market, error) {
	epic = strings.TrimSpace(epic)
	if epic == "" {
		return tt.Market{}, fmt.Errorf("market symbol is required")
	}

	var d marketDetail
	if _, err := c.call("GET", "/api/v1/markets/"+url.PathEscape(epic), nil, nil, &d); err != nil {
		return tt.Market{}, fmt.Errorf("failed to fetch market %s: %w", epic, err)
	}

	return MarketFromDetail(marketRow{}, d), nil
}

// MarketFromDetail converts a market's detail node (and, when available, its
// summary row) into the contract's Market.
//
//   - Symbol is the epic — the id every prices, positions and orders call
//     uses. Label is the venue's display name ("Bitcoin/USD").
//   - Every market here is a CFD. A contract without expiry (expiry "-")
//     is a daily-funded contract — cash-settled, never delivered, financed
//     once a day — which is what the contract calls a perpetual; a dated
//     one is a future.
//   - Status is the open/closed state in the contract's vocabulary (TRADING,
//     CLOSED, HALTED) plus, when there is one, the dealing restriction that
//     matters for trading: LONG_ONLY, CLOSE_ONLY or VIEW_ONLY — as in
//     "TRADING+LONG_ONLY" (measured 2026-12-25: 364 of 545 crypto CFDs were
//     LONG_ONLY on a retail account, 137 CLOSE_ONLY).
func MarketFromDetail(row marketRow, d marketDetail) tt.Market {
	inst := d.Instrument

	// the summary row fills whatever the detail node leaves out
	if inst.Epic == "" {
		inst.Epic = row.Epic
	}

	if inst.Symbol == "" {
		inst.Symbol = row.Symbol
	}

	if inst.Expiry == "" {
		inst.Expiry = row.Expiry
	}

	if inst.Name == "" {
		inst.Name = row.InstrumentName
	}

	if inst.Type == "" {
		inst.Type = row.InstrumentType
	}

	if inst.LotSize == 0 {
		inst.LotSize = row.LotSize
	}

	base, quote := splitInstrument(inst.Symbol, inst.Epic, inst.Currency)
	assetType, expiry := assetTypeOf(inst.Expiry)

	priceTick := d.DealingRules.MinStepDistance.Value
	if priceTick == nil {
		priceTick = row.TickSize
	}

	market := tt.Market{
		Label:             labelOf(inst, base, quote),
		Symbol:            inst.Epic,
		Base:              base,
		Quote:             quote,
		AssetType:         assetType,
		PriceTick:         numPtr(priceTick),
		QuantityTick:      numPtr(d.DealingRules.MinSizeIncrement.Value),
		MinQuantity:       numPtr(d.DealingRules.MinDealSize.Value),
		MaxQuantity:       numPtr(d.DealingRules.MaxDealSize.Value),
		ExpiryTimestamp:   expiry,
		Status:            marketStatusText(d.Snapshot.MarketStatus, d.Snapshot.MarketModes, row.MarketStatus, row.MarketModes),
		PricePrecision:    decimalsOf(numPtr(priceTick)),
		QuantityPrecision: decimalsOf(numPtr(d.DealingRules.MinSizeIncrement.Value)),
	}

	if inst.MarginFactorUnit == "PERCENTAGE" && inst.MarginFactor != nil && *inst.MarginFactor > 0 {
		// marginFactor 50 = 50% margin = 2x leverage
		leverage := 100 / *inst.MarginFactor
		market.MaxLeverage = num(leverage)
		market.InitialMarginRate = num(*inst.MarginFactor / 100)
	}

	// A size counts contracts; one contract is lotSize units of the base.
	// Every crypto CFD has lotSize 1 (base units, the contract's default),
	// other instrument classes may not.
	if inst.LotSize > 0 && inst.LotSize != 1 {
		market.QuantityDenomination = tt.QuantityContracts
		market.ContractSize = num(inst.LotSize)
	}

	return market
}

// splitInstrument derives base and quote from the venue's display symbol
// ("BTC/USD"). Symbols without a slash (index CFDs such as C10X) take the
// instrument's currency as quote; the venue spells crypto quotes with a
// trailing c ("BTCc").
func splitInstrument(symbol, epic, currency string) (base, quote string) {
	if i := strings.IndexByte(symbol, '/'); i > 0 && i < len(symbol)-1 {
		return strings.TrimSpace(symbol[:i]), strings.TrimSpace(symbol[i+1:])
	}

	quote = strings.TrimSpace(currency)
	if strings.HasSuffix(quote, "c") {
		quote = strings.TrimSuffix(quote, "c")
	}

	return epic, quote
}

func labelOf(inst instrument, base, quote string) string {
	if name := strings.TrimSpace(inst.Name); name != "" {
		return name
	}

	if base != "" && quote != "" {
		return base + "/" + quote
	}

	return inst.Epic
}

// assetTypeOf maps the venue's expiry onto the contract's vocabulary.
func assetTypeOf(expiry string) (tt.AssetType, int64) {
	expiry = strings.TrimSpace(expiry)

	if expiry == "" || expiry == "-" {
		return tt.AssetTypePerpetual, 0
	}

	for _, layout := range []string{apiTimeFormat, "2006-01-02T15:04", "2006-01-02", "02/01/2006", "Jan 06", "January 06"} {
		if t, err := time.Parse(layout, expiry); err == nil {
			return tt.AssetTypeFutures, t.Unix()
		}
	}

	// dated, in a format nobody parsed: still a dated contract
	return tt.AssetTypeFutures, 0
}

// marketStatusText is the Status a market publishes: the open/closed state
// and, when it differs from the default, the dealing restriction, joined
// with "+" — TRADING, TRADING+LONG_ONLY, CLOSED+LONG_ONLY, HALTED. Both
// halves matter to a caller: a LONG_ONLY market rejects a short even while
// it is still open, and stays long-only over a closed weekend.
//
// The detail snapshot is fresher than the summary row; the row fills gaps.
func marketStatusText(detailStatus string, detailModes []string, rowStatus string, rowModes []string) string {
	status := strings.ToUpper(strings.TrimSpace(detailStatus))
	if status == "" {
		status = strings.ToUpper(strings.TrimSpace(rowStatus))
	}

	// the venue's words for open and halted are the contract's TRADING and
	// HALTED; anything else it answers (CLOSED, OFFLINE, ...) passes as is
	switch status {
	case "TRADEABLE":
		status = "TRADING"
	case "SUSPENDED":
		status = "HALTED"
	}

	modes := detailModes
	if len(modes) == 0 {
		modes = rowModes
	}

	restricted := ""
	for _, mode := range modes {
		mode = strings.ToUpper(strings.TrimSpace(mode))
		if mode == "" || mode == "REGULAR" {
			continue
		}

		if restricted != "" {
			restricted += "+"
		}

		restricted += mode
	}

	switch {
	case status == "" && restricted == "":
		return ""
	case status == "":
		return "TRADING+" + restricted
	case restricted == "":
		return status
	}

	return status + "+" + restricted
}
