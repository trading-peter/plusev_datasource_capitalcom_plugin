package capitalcom

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	rt "github.com/plusev-terminal/go-plugin-common/v2/requester/types"
	tt "github.com/plusev-terminal/go-plugin-common/v2/trading"
)

// The paged list keeps nothing between its calls but the session: the cursor
// carries the epics still to resolve, every page is a few details requests,
// and a market without its details is never answered.
func TestMarketsPage(t *testing.T) {
	const n = 5*marketDetailBatch + 7 // 257 epics in scope

	epics := make([]string, n)
	for i := range epics {
		epics[i] = fmt.Sprintf("E%d", i)
	}

	var summary, details, largestBatch int
	c, _ := testClient(t, func(req capturedRequest) *rt.Response {
		if strings.Contains(req.URL, "epics=") {
			q, err := url.ParseQuery(req.URL[strings.Index(req.URL, "?")+1:])
			if err != nil {
				t.Fatal(err)
			}

			list := strings.Split(q.Get("epics"), ",")
			if len(list) > marketDetailBatch {
				t.Fatalf("a details request takes at most %d epics, got %d", marketDetailBatch, len(list))
			}

			largestBatch = max(largestBatch, len(list))
			details++

			rows := make([]string, 0, len(list))
			for _, e := range list {
				rows = append(rows, fmt.Sprintf(`{"instrument":{"epic":%q,"symbol":"E/USD","expiry":"-","type":"CRYPTOCURRENCIES"},"snapshot":{"marketStatus":"TRADEABLE","marketModes":["REGULAR"]}}`, e))
			}

			return jsonResponse(200, `{"marketDetails":[`+strings.Join(rows, ",")+`]}`)
		}

		summary++

		rows := []string{`{"epic":"","instrumentType":"CRYPTOCURRENCIES"}`, `{"epic":"AAPL","instrumentType":"SHARES"}`}
		for _, e := range epics {
			rows = append(rows, fmt.Sprintf(`{"epic":%q,"instrumentType":"CRYPTOCURRENCIES"}`, e))
		}

		return jsonResponse(200, `{"markets":[`+strings.Join(rows, ",")+`]}`)
	})

	markets, cursor, err := c.MarketsPage("")
	if err != nil {
		t.Fatal(err)
	}
	if len(markets) != 0 || markets == nil {
		t.Fatalf("the first call answers no markets, got %#v", markets)
	}
	if want := strings.Join(epics, ","); cursor != want {
		t.Fatalf("the cursor is the in-scope epics in order: %d vs %d bytes", len(cursor), len(want))
	}

	var all []tt.Market
	pages := 0
	for cursor != "" {
		markets, cursor, err = c.MarketsPage(cursor)
		if err != nil {
			t.Fatal(err)
		}
		if len(markets) > pageBatches*marketDetailBatch {
			t.Fatalf("a page is at most %d markets, got %d", pageBatches*marketDetailBatch, len(markets))
		}

		pages++
		all = append(all, markets...)
	}

	if len(all) != n || pages != 2 {
		t.Fatalf("%d markets in %d pages, want %d in 2", len(all), pages, n)
	}
	for i, m := range all {
		if m.Symbol != epics[i] {
			t.Fatalf("market %d = %s, want %s", i, m.Symbol, epics[i])
		}
	}

	if summary != 1 || details != 6 || largestBatch != marketDetailBatch {
		t.Fatalf("requests: %d summary, %d details of up to %d; want 1 and 6 of up to %d", summary, details, largestBatch, marketDetailBatch)
	}
}

// A details request that fails fails the page: nothing without rules.
func TestMarketsPageFailsWithAFailedBatch(t *testing.T) {
	c, _ := testClient(t, func(req capturedRequest) *rt.Response {
		return jsonResponse(200, `{"marketDetails":[]}`)
	})

	_, cursor, err := c.MarketsPage("")
	if err != nil || cursor != "" {
		t.Fatalf("empty venue: %q %v", cursor, err)
	}

	// A cursor the venue knows nothing about anymore still resolves in pages.
	_, next, err := c.MarketsPage("A,B,C")
	if err != nil || next != "" {
		t.Fatalf("page: %q %v", next, err)
	}

	c2, _ := testClient(t, func(req capturedRequest) *rt.Response {
		return jsonResponse(500, `{}`)
	})
	if _, _, err := c2.MarketsPage("A"); err == nil {
		t.Fatal("a failed details request must fail the page")
	}
}

func f(v float64) *float64 { return &v }

func TestMarketFromDetail(t *testing.T) {
	d := marketDetail{
		Instrument: instrument{Epic: "BTCUSD", Symbol: "BTC/USD", Expiry: "-", Name: "Bitcoin/USD", LotSize: 1, Type: "CRYPTOCURRENCIES", Currency: "USD", MarginFactor: f(50), MarginFactorUnit: "PERCENTAGE"},
		DealingRules: dealingRules{
			MinStepDistance:  dealingRule{Value: f(0.05)},
			MinDealSize:      dealingRule{Value: f(0.0001)},
			MaxDealSize:      dealingRule{Value: f(50)},
			MinSizeIncrement: dealingRule{Value: f(0.0001)},
		},
		Snapshot: snapshot{MarketStatus: "TRADEABLE", MarketModes: []string{"REGULAR"}},
	}

	m := MarketFromDetail(marketRow{Epic: "BTCUSD", TickSize: f(0.05)}, d)

	if m.Symbol != "BTCUSD" || m.Base != "BTC" || m.Quote != "USD" || m.Label != "Bitcoin/USD" {
		t.Fatalf("identity: %+v", m)
	}

	if m.AssetType != tt.AssetTypePerpetual || m.ExpiryTimestamp != 0 {
		t.Fatalf("a CFD without expiry is a perpetual: %s %d", m.AssetType, m.ExpiryTimestamp)
	}

	if m.PriceTick != "0.05" || m.QuantityTick != "0.0001" || m.MinQuantity != "0.0001" || m.MaxQuantity != "50" {
		t.Fatalf("dealing rules: %+v", m)
	}

	if m.PricePrecision != 2 || m.QuantityPrecision != 4 {
		t.Fatalf("precision: %d %d", m.PricePrecision, m.QuantityPrecision)
	}

	if m.MaxLeverage != "2" || m.InitialMarginRate != "0.5" {
		t.Fatalf("leverage: 50%% margin is 2x: %s %s", m.MaxLeverage, m.InitialMarginRate)
	}

	// quantities count base units: the contract's default, left empty
	if m.Status != "TRADING" || m.QuantityDenomination != "" {
		t.Fatalf("status/denomination: %q %q", m.Status, m.QuantityDenomination)
	}
}

func TestMarketFromDetailVariants(t *testing.T) {
	// a BTC-quoted pair: the venue spells the instrument currency "BTCc"
	btc := MarketFromDetail(marketRow{}, marketDetail{Instrument: instrument{Epic: "LTCBTC", Symbol: "LTC/BTC", Expiry: "-", Currency: "BTCc"}, Snapshot: snapshot{MarketStatus: "TRADEABLE", MarketModes: []string{"LONG_ONLY"}}})
	if btc.Quote != "BTC" || btc.Base != "LTC" || btc.Status != "TRADING+LONG_ONLY" {
		t.Fatalf("BTC-quoted long-only market: %+v", btc)
	}

	// an index without a slash takes the instrument currency as quote
	idx := MarketFromDetail(marketRow{}, marketDetail{Instrument: instrument{Epic: "C10X", Symbol: "C10X", Currency: "USD"}})
	if idx.Base != "C10X" || idx.Quote != "USD" || idx.Status != "" {
		t.Fatalf("index market: %+v", idx)
	}

	// a dated contract is a future
	dated := MarketFromDetail(marketRow{Expiry: "2027-03-26"}, marketDetail{Instrument: instrument{Epic: "BTCUSD-270326", Symbol: "BTC/USD"}})
	if dated.AssetType != tt.AssetTypeFutures || dated.ExpiryTimestamp == 0 {
		t.Fatalf("dated contract: %+v", dated)
	}

	// a lot that is not one unit sizes quantities in contracts
	lot := MarketFromDetail(marketRow{LotSize: 100}, marketDetail{Instrument: instrument{Epic: "HK1234", Symbol: "1234/HKD", LotSize: 100}})
	if lot.QuantityDenomination != tt.QuantityContracts || lot.ContractSize != "100" {
		t.Fatalf("lot-sized market: %+v", lot)
	}

	// the summary row fills a tick the detail node lacks
	tick := MarketFromDetail(marketRow{TickSize: f(1e-8)}, marketDetail{Instrument: instrument{Epic: "X", Symbol: "X/USD"}})
	if tick.PriceTick != "0.00000001" || tick.PricePrecision != 8 {
		t.Fatalf("tick fallback: %+v", tick)
	}
}

func TestMarketStatusText(t *testing.T) {
	cases := []struct {
		detailStatus, rowStatus string
		detailModes, rowModes   []string
		want                    string
	}{
		{"TRADEABLE", "CLOSED", []string{"REGULAR"}, []string{"REGULAR"}, "TRADING"},
		{"", "CLOSED", nil, []string{"REGULAR"}, "CLOSED"},
		{"TRADEABLE", "", []string{"LONG_ONLY"}, nil, "TRADING+LONG_ONLY"},
		{"CLOSED", "", []string{"LONG_ONLY"}, nil, "CLOSED+LONG_ONLY"},
		{"", "", nil, []string{"CLOSE_ONLY", "REGULAR"}, "TRADING+CLOSE_ONLY"},
		{"SUSPENDED", "", nil, []string{"VIEW_ONLY"}, "HALTED+VIEW_ONLY"},
		{"OFFLINE", "", nil, nil, "OFFLINE"},
		{"", "", nil, nil, ""},
	}

	for _, c := range cases {
		if got := marketStatusText(c.detailStatus, c.detailModes, c.rowStatus, c.rowModes); got != c.want {
			t.Fatalf("status(%q %v | %q %v) = %q, want %q", c.detailStatus, c.detailModes, c.rowStatus, c.rowModes, got, c.want)
		}
	}
}

func TestMarketScopeInScope(t *testing.T) {
	if !ScopeCrypto.inScope("CRYPTOCURRENCIES") || ScopeCrypto.inScope("SHARES") || ScopeCrypto.inScope("") || ScopeCrypto.inScope("UNKNOWN") {
		t.Fatal("crypto scope must list cryptocurrencies only")
	}

	if !ScopeAll.inScope("SHARES") || ScopeAll.inScope("UNKNOWN") || ScopeAll.inScope("") {
		t.Fatal("all scope lists every typed instrument")
	}
}

func TestParseMarketScopeAndPriceSide(t *testing.T) {
	for _, raw := range []string{"", "CRYPTO", "crypto", "bogus"} {
		if ParseMarketScope(raw) != ScopeCrypto {
			t.Fatalf("market scope %q must default to crypto", raw)
		}
	}

	if ParseMarketScope("ALL") != ScopeAll {
		t.Fatal("ALL must select the all scope")
	}

	for _, raw := range []string{"", "bid", "BID", "bogus"} {
		if ParsePriceSide(raw) != PriceBid {
			t.Fatalf("price side %q must default to bid", raw)
		}
	}

	if ParsePriceSide("ASK") != PriceAsk {
		t.Fatal("ASK must select the ask side")
	}
}
