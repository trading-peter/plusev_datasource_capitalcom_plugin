package capitalcom

import (
	"testing"

	tt "github.com/plusev-terminal/go-plugin-common/v2/trading"
)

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
