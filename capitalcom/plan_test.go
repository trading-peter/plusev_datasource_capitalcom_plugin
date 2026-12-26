package capitalcom

import (
	"strconv"
	"strings"
	"testing"
	"time"

	ex "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange"
	acct "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange/account"
	tt "github.com/plusev-terminal/go-plugin-common/v2/trading"
)

var btc = tt.Market{Symbol: "BTCUSD", AssetType: tt.AssetTypePerpetual}

func order(side acct.OrderSide, t acct.OrderType, qty, price, trigger, group string, reduceOnly bool) ex.CreateOrderParams {
	o := ex.CreateOrderParams{Market: btc, Side: side, Type: t, Quantity: qty, Price: price, TriggerPrice: trigger, ReduceOnly: reduceOnly, GroupID: group}
	return o
}

// A GLF bracket: a market entry and its reduce-only stop/take legs share a
// GroupID and become ONE plan — the legs attach to the entry.
func TestPlanOrdersBracketAttachesLegs(t *testing.T) {
	orders := []ex.CreateOrderParams{
		order(acct.OrderSideBuy, acct.OrderTypeMarket, "0.0001", "", "", "glf_1", false),
		order(acct.OrderSideSell, acct.OrderTypeStopMarket, "0.0001", "", "48000", "glf_1", true),
		order(acct.OrderSideSell, acct.OrderTypeTakeProfitMarket, "0.0001", "", "52000", "glf_1", true),
	}

	plans, errs := PlanOrders(orders)
	if len(errs) != 0 || len(plans) != 1 {
		t.Fatalf("plans=%+v errs=%v", plans, errs)
	}

	p := plans[0]
	if p.kind != planOpenPosition || p.entry != 0 || p.stop != 1 || p.take != 2 {
		t.Fatalf("bracket plan: %+v", p)
	}
}

func TestPlanOrdersPendingEntryWithLegs(t *testing.T) {
	orders := []ex.CreateOrderParams{
		order(acct.OrderSideSell, acct.OrderTypeLimit, "1", "60000", "", "g", false),
		order(acct.OrderSideBuy, acct.OrderTypeTakeProfit, "1", "", "55000", "g", true),
	}

	plans, errs := PlanOrders(orders)
	if len(errs) != 0 || len(plans) != 1 || plans[0].kind != planPlaceOrder || plans[0].take != 1 || plans[0].stop != -1 {
		t.Fatalf("plans=%+v errs=%v", plans, errs)
	}
}

// A stop or take-profit ENTRY (not reduce-only) is a pending order: a stop
// fills at market when the level trades, a take-profit trigger is a limit.
func TestPlanOrdersEntryKinds(t *testing.T) {
	cases := map[acct.OrderType]planKind{
		acct.OrderTypeMarket:           planOpenPosition,
		acct.OrderTypeLimit:            planPlaceOrder,
		acct.OrderTypeStop:             planPlaceOrder,
		acct.OrderTypeStopMarket:       planPlaceOrder,
		acct.OrderTypeTakeProfit:       planPlaceOrder,
		acct.OrderTypeTakeProfitMarket: planPlaceOrder,
	}

	for kind, want := range cases {
		plans, errs := PlanOrders([]ex.CreateOrderParams{order(acct.OrderSideBuy, kind, "1", "100", "100", "", false)})
		if len(errs) != 0 || len(plans) != 1 || plans[0].kind != want {
			t.Fatalf("%s: plans=%+v errs=%v", kind, plans, errs)
		}
	}
}

func TestPlanOrdersRefusesWhatTheVenueCannotPlace(t *testing.T) {
	unsupported := []acct.OrderType{acct.OrderTypeStopLimit, acct.OrderTypeTakeProfitLimit, acct.OrderTypeTrailingStop}
	for _, kind := range unsupported {
		orders := []ex.CreateOrderParams{order(acct.OrderSideBuy, kind, "1", "100", "90", "g", false), order(acct.OrderSideSell, acct.OrderTypeStopMarket, "1", "", "80", "g", true)}
		plans, errs := PlanOrders(orders)
		if len(plans) != 0 || errs[0] == nil || errs[1] == nil {
			t.Fatalf("%s: a refused entry refuses its legs too: plans=%+v errs=%v", kind, plans, errs)
		}
	}

	// a reduce-only limit has no counterpart: the venue has no reduce-only
	// working orders (GLF's scale-out legs must fail loudly here)
	_, errs := PlanOrders([]ex.CreateOrderParams{order(acct.OrderSideSell, acct.OrderTypeLimit, "1", "60000", "", "", true)})
	if errs[0] == nil || !strings.Contains(errs[0].Error(), "reduceOnly limit") {
		t.Fatalf("reduce-only limit: %v", errs[0])
	}

	// only one stop and one take level per entry
	_, errs = PlanOrders([]ex.CreateOrderParams{
		order(acct.OrderSideBuy, acct.OrderTypeMarket, "1", "", "", "g", false),
		order(acct.OrderSideSell, acct.OrderTypeStopMarket, "1", "", "80", "g", true),
		order(acct.OrderSideSell, acct.OrderTypeStop, "1", "", "70", "g", true),
	})
	if len(errs) != 1 || errs[2] == nil {
		t.Fatalf("a second stop leg is refused: %v", errs)
	}

	// a reduce-only limit cannot be attached to an entry either
	_, errs = PlanOrders([]ex.CreateOrderParams{
		order(acct.OrderSideBuy, acct.OrderTypeMarket, "1", "", "", "g", false),
		order(acct.OrderSideSell, acct.OrderTypeLimit, "1", "60000", "", "g", true),
	})
	if len(errs) != 1 || errs[1] == nil {
		t.Fatalf("an attachable leg must be a stop/take level: %v", errs)
	}
}

func TestPlanOrdersStandaloneReduceOnly(t *testing.T) {
	plans, errs := PlanOrders([]ex.CreateOrderParams{
		order(acct.OrderSideSell, acct.OrderTypeMarket, "1", "", "", "", true),
		order(acct.OrderSideSell, acct.OrderTypeStopMarket, "1", "", "48000", "", true),
		order(acct.OrderSideBuy, acct.OrderTypeTakeProfit, "1", "", "45000", "", true),
	})
	if len(errs) != 0 || len(plans) != 3 {
		t.Fatalf("plans=%+v errs=%v", plans, errs)
	}

	if plans[0].kind != planClosePosition || plans[1].kind != planAttachLevel || plans[1].stop != 1 || plans[2].kind != planAttachLevel || plans[2].take != 2 {
		t.Fatalf("standalone plans: %+v", plans)
	}
}

func TestPlanOrdersSeveralEntriesInAGroupStandAlone(t *testing.T) {
	plans, errs := PlanOrders([]ex.CreateOrderParams{
		order(acct.OrderSideBuy, acct.OrderTypeMarket, "1", "", "", "g", false),
		order(acct.OrderSideBuy, acct.OrderTypeLimit, "1", "50000", "", "g", false),
	})
	if len(errs) != 0 || len(plans) != 2 || plans[0].kind != planOpenPosition || plans[1].kind != planPlaceOrder || plans[0].stop != -1 {
		t.Fatalf("plans=%+v errs=%v", plans, errs)
	}
}

func TestEntryPriceAndLegLevel(t *testing.T) {
	if v, err := entryPrice(order(acct.OrderSideBuy, acct.OrderTypeLimit, "1", "50000", "", "", false)); err != nil || v != 50000 {
		t.Fatalf("limit price: %v %v", v, err)
	}

	if v, err := entryPrice(order(acct.OrderSideBuy, acct.OrderTypeStopMarket, "1", "", "51000", "", false)); err != nil || v != 51000 {
		t.Fatalf("stop trigger: %v %v", v, err)
	}

	// the contract's TriggerPrice outranks the type alias
	if v, err := entryPrice(order(acct.OrderSideBuy, acct.OrderTypeStopMarket, "1", "", "51000", "", false)); err != nil || v != 51000 {
		t.Fatalf("stop trigger: %v %v", v, err)
	}

	if v, err := levelPrice(ex.CreateOrderParams{Type: acct.OrderTypeTakeProfitMarket, TakeProfitPrice: "52000"}); err != nil || v != 52000 {
		t.Fatalf("take alias: %v %v", v, err)
	}

	if _, err := levelPrice(ex.CreateOrderParams{Type: acct.OrderTypeStopMarket}); err == nil {
		t.Fatal("a leg without a level must fail")
	}
}

func TestOpenedDealID(t *testing.T) {
	cf := &confirm{DealID: "order", AffectedDeals: []affectedDeal{{DealID: "x", Status: "AMENDED"}, {DealID: "pos", Status: "OPENED"}}}
	if openedDealID(cf) != "pos" {
		t.Fatalf("the OPENED deal is the position: %s", openedDealID(cf))
	}

	if openedDealID(&confirm{DealID: "only"}) != "only" || openedDealID(&confirm{DealID: "o", AffectedDeals: []affectedDeal{{DealID: "a"}}}) != "a" {
		t.Fatal("fallbacks to the confirm's own deal")
	}
}

func TestGoodTillDate(t *testing.T) {
	withClock(t, time.Date(2026, 12, 25, 23, 0, 0, 0, time.UTC))

	got, err := goodTillDate(strconv.FormatInt(time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC).UnixMilli(), 10))
	if err != nil || got != "2026-12-26T02:00:00" {
		t.Fatalf("goodTillDate: %q %v", got, err)
	}

	if _, err := goodTillDate("not-a-number"); err == nil {
		t.Fatal("a non-timestamp must fail")
	}

	if _, err := goodTillDate(strconv.FormatInt(time.Date(2026, 12, 25, 22, 0, 0, 0, time.UTC).UnixMilli(), 10)); err == nil {
		t.Fatal("a past expiry must fail")
	}
}
