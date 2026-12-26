package capitalcom

import (
	"testing"

	acct "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange/account"
)

func TestNormalizeWorkingOrder(t *testing.T) {
	goodTill := "2026-12-26T02:00:00.000"
	limit, ok := normalizeWorkingOrder(workingOrderEntry{
		WorkingOrderData: workingOrder{DealID: "w1", Direction: "BUY", Epic: "BTCUSD", OrderSize: 0.0001, OrderLevel: 46000.05, TimeInForce: tifGoodTillDate, GoodTillDateUTC: &goodTill, CreatedDateUTC: "2026-12-25T23:41:36.835", OrderType: orderTypeLimit},
		MarketData:       marketRow{Epic: "BTCUSD", MarketStatus: "TRADEABLE"},
	})
	if !ok {
		t.Fatal("a complete row normalizes")
	}

	if limit.OrderID != "w1" || limit.Symbol != "BTCUSD" || string(limit.Side) != "buy" || string(limit.Type) != "limit" {
		t.Fatalf("limit identity: %+v", limit)
	}

	if limit.Price != "46000.05" || limit.TriggerPrice != "" || limit.Quantity != "0.0001" || limit.RemainingQuantity != "0.0001" || string(limit.Status) != "new" {
		t.Fatalf("limit fields: %+v", limit)
	}

	if string(limit.TimeInForce) != "gtd" || limit.Components["good_till_date"] != goodTill || limit.CreatedAt.UTC().Format(apiTimeMillisFormat) != "2026-12-25T23:41:36.835" {
		t.Fatalf("limit tif/time: %+v", limit)
	}

	stop, _ := normalizeWorkingOrder(workingOrderEntry{WorkingOrderData: workingOrder{DealID: "w2", Direction: "SELL", Epic: "BTCUSD", OrderSize: 2, OrderLevel: 50000, TimeInForce: tifGoodTillCancelled, OrderType: orderTypeStop}})
	if string(stop.Type) != "stop_market" || stop.TriggerPrice != "50000" || stop.Price != "" || string(stop.TimeInForce) != "gtc" || string(stop.Side) != "sell" {
		t.Fatalf("a STOP pending order is a stop-market order: %+v", stop)
	}

	if _, ok := normalizeWorkingOrder(workingOrderEntry{WorkingOrderData: workingOrder{DealID: "w3", OrderType: "WEIRD"}}); ok {
		t.Fatal("an unknown venue type must not normalize")
	}
}

func TestProtectionLegs(t *testing.T) {
	trailing := false
	pos := positionEntry{
		Position: position{DealID: "p1", DealReference: "p_1", Direction: directionBuy, Size: 0.0001, StopLevel: f(48000.05), ProfitLevel: f(52000), TrailingStop: &trailing, CreatedDateUTC: "2026-12-25T23:41:01.272"},
		Market:   marketRow{Epic: "BTCUSD"},
	}

	legs := protectionLegsOfPosition(pos)
	if len(legs) != 2 {
		t.Fatalf("two levels, two legs: %+v", legs)
	}

	stop, take := legs[0], legs[1]
	if stop.OrderID != "psl-p1" || string(stop.Type) != "stop_market" || stop.TriggerPrice != "48000.05" || !stop.ReduceOnly || string(stop.Side) != "sell" || stop.Quantity != "0.0001" {
		t.Fatalf("stop leg: %+v", stop)
	}

	if take.OrderID != "ptp-p1" || string(take.Type) != "take_profit_market" || take.TriggerPrice != "52000" || take.Components["owner_deal_id"] != "p1" || take.Components["attached_to"] != "position" {
		t.Fatalf("take leg: %+v", take)
	}

	// a pending entry's levels ride under the wsl-/wtp- prefixes
	orderLegs := protectionLegsOfOrder(workingOrderEntry{WorkingOrderData: workingOrder{DealID: "w1", Direction: directionSell, Epic: "BTCUSD", OrderSize: 1, StopLevel: f(10)}, MarketData: marketRow{Epic: "BTCUSD"}})
	if len(orderLegs) != 1 || orderLegs[0].OrderID != "wsl-w1" || string(orderLegs[0].Side) != "buy" || orderLegs[0].Components["attached_to"] != "working_order" {
		t.Fatalf("pending order legs: %+v", orderLegs)
	}

	if protectionLegsOfPosition(positionEntry{Position: position{DealID: "p2"}}) != nil {
		t.Fatal("no levels, no legs")
	}
}

func TestLegIDRoundTrip(t *testing.T) {
	cases := []struct {
		id    string
		deal  string
		level string
		pend  bool
	}{
		{"psl-abc", "abc", "stop", false},
		{"ptp-abc", "abc", "take", false},
		{"wsl-abc", "abc", "stop", true},
		{"wtp-abc", "abc", "take", true},
	}

	for _, c := range cases {
		deal, level, pending, synthetic := parseDealID(c.id)
		if deal != c.deal || level != c.level || pending != c.pend || !synthetic {
			t.Fatalf("%s → %s %s %v %v", c.id, deal, level, pending, synthetic)
		}

		if protectionLegID(c.level, c.deal, c.pend) != c.id {
			t.Fatalf("protectionLegID(%s %s %v) != %s", c.level, c.deal, c.pend, c.id)
		}
	}

	if deal, _, _, synthetic := parseDealID("000940dd-0001-54c4"); deal != "000940dd-0001-54c4" || synthetic {
		t.Fatal("a venue deal id is not synthetic")
	}
}

func TestCurrentAccount(t *testing.T) {
	accounts := []account{
		{AccountID: "a1", Preferred: true},
		{AccountID: "a2"},
	}

	if currentAccount(accounts, &session{accountID: "a2"}).AccountID != "a2" {
		t.Fatal("the session's account wins")
	}

	if currentAccount(accounts, &session{}).AccountID != "a1" {
		t.Fatal("then the preferred one")
	}

	if currentAccount(accounts, nil).AccountID != "a1" || currentAccount([]account{}, nil) != nil {
		t.Fatal("then the first; none is none")
	}
}

func TestBalanceScope(t *testing.T) {
	scopeType, scope := balanceScope(&account{AccountID: "a1", Currency: "EUR", Balance: balance{Balance: 9.2, Deposit: 9.2, ProfitLoss: 0, Available: 7.2}})

	if string(scopeType) != "cfd" || scope.ScopeID != "a1" {
		t.Fatalf("scope: %s %s", scopeType, scope.ScopeID)
	}

	eur := scope.Balances["EUR"]
	if eur.Total != "9.2" || eur.AvailableToTrade != "7.2" || eur.Components["margin_used"] != "2" || scope.State.AvailableMargin != "7.2" {
		t.Fatalf("balance: %+v %+v", eur, scope.State)
	}
}

func TestNormalizePosition(t *testing.T) {
	p, ok := normalizePosition(positionEntry{
		Position: position{DealID: "p1", DealReference: "p_1", ContractSize: 1, Size: 0.0001, Level: 49892.25, Direction: directionBuy, UPL: f(-0.05), Leverage: 2, StopLevel: f(48000), GuaranteedStop: false, CreatedDateUTC: "2026-12-25T23:41:01.272"},
		Market:   marketRow{Epic: "BTCUSD", Bid: f(49844.9), Offer: f(49897.4), MarketModes: []string{"REGULAR"}, MarketStatus: "TRADEABLE"},
	})
	if !ok {
		t.Fatal("a complete position normalizes")
	}

	if p.Symbol != "BTCUSD" || p.Side != "long" || p.Quantity != "0.0001" || p.EntryPrice != "49892.25" || p.MarkPrice != "49844.9" || p.UnrealizedPnL != "-0.05" || p.Leverage != 2 {
		t.Fatalf("position: %+v", p)
	}

	if p.Components["stop_level"] != "48000" || p.Components["deal_id"] != "p1" || p.Components["guaranteed_stop"] != "false" {
		t.Fatalf("components: %+v", p.Components)
	}

	if _, ok := p.Components["profit_level"]; ok {
		t.Fatal("an absent level is absent, not 0")
	}

	short, _ := normalizePosition(positionEntry{Position: position{DealID: "p2", Direction: directionSell}, Market: marketRow{Epic: "BTCUSD", Bid: f(1), Offer: f(2)}})
	if short.Side != "short" || short.MarkPrice != "2" {
		t.Fatalf("a short is marked at the offer: %+v", short)
	}
}

func TestSideDirection(t *testing.T) {
	if string(sideOf("BUY")) != "buy" || string(sideOf("sell")) != "sell" || string(sideOf("")) != "unknown" {
		t.Fatal("sideOf")
	}

	if directionOf(acct.OrderSideSell) != directionSell || directionOf(acct.OrderSideBuy) != directionBuy {
		t.Fatal("directionOf")
	}
}
