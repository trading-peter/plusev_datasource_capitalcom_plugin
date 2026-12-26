package capitalcom

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	ex "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange"
	acct "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange/account"
	rt "github.com/plusev-terminal/go-plugin-common/v2/requester/types"
)

// venueFake is the smallest Capital.com: positions with attached levels,
// pending orders, confirmations — and the two quirks that matter: a
// PUT resets every level it does not name, and an entry's confirmation says
// OPENED with level 0 before the fill price lands.
type venueFake struct {
	hedging   bool
	positions []positionEntry
	orders    []workingOrderEntry
	confirms  map[string]confirm
	nextID    int
	reject    string // rejectReason for the next write
	ops       []string
}

func newVenue(hedging bool) *venueFake {
	return &venueFake{hedging: hedging, confirms: map[string]confirm{}}
}

func (v *venueFake) json(status int, body any) *rt.Response {
	raw, _ := json.Marshal(body)
	return jsonResponse(status, string(raw))
}

func (v *venueFake) positionJSON(e positionEntry) positionEntry {
	e.Market = marketRow{Epic: e.Market.Epic, Bid: f(49844.9), Offer: f(49897.4), MarketStatus: "TRADEABLE", MarketModes: []string{"REGULAR"}}
	return e
}

func (v *venueFake) handle(req capturedRequest) *rt.Response {
	u, _ := url.Parse(req.URL)
	path := u.Path
	v.ops = append(v.ops, req.Method+" "+path)

	switch {
	case req.Method == "GET" && path == "/api/v1/accounts/preferences":
		return v.json(200, preferencesResponse{HedgingMode: v.hedging})

	case req.Method == "GET" && path == "/api/v1/positions":
		return v.json(200, positionsResponse{Positions: v.positions})

	case req.Method == "GET" && path == "/api/v1/workingorders":
		return v.json(200, workingOrdersResponse{WorkingOrders: v.orders})

	case req.Method == "GET" && strings.HasPrefix(path, "/api/v1/confirms/"):
		ref := strings.TrimPrefix(path, "/api/v1/confirms/")
		cf, ok := v.confirms[ref]
		if !ok {
			return v.json(404, map[string]string{"errorCode": confirmNotFoundErr})
		}

		return v.json(200, cf)

	case req.Method == "GET" && strings.HasPrefix(path, "/api/v1/positions/"):
		for _, p := range v.positions {
			if p.Position.DealID == strings.TrimPrefix(path, "/api/v1/positions/") {
				return v.json(200, v.positionJSON(p))
			}
		}

		return v.json(404, map[string]string{"errorCode": "error.not-found.dealId"})
	}

	// writes: a queued rejection wins
	if v.reject != "" {
		reason := v.reject
		v.reject = ""
		ref := v.newRef("o")
		v.confirms[ref] = confirm{Status: "DELETED", DealStatus: "REJECTED", RejectReason: reason, DealReference: ref}

		return v.json(200, dealReferenceResponse{DealReference: ref})
	}

	switch {
	case req.Method == "POST" && path == "/api/v1/positions":
		var body positionRequest
		_ = json.Unmarshal([]byte(req.Body), &body)

		v.nextID++
		id := "p" + strconv.Itoa(v.nextID)
		size := 0.0
		if body.Size != nil {
			size = *body.Size
		}

		v.positions = append(v.positions, positionEntry{Position: position{DealID: id, DealReference: "p_" + id, Size: size, Direction: body.Direction, Level: 49892.25, StopLevel: body.StopLevel, ProfitLevel: body.ProfitLevel, CreatedDateUTC: "2026-12-25T23:41:01.272"}, Market: marketRow{Epic: body.Epic}})

		ref := v.newRef("o")
		v.confirms[ref] = confirm{Status: "OPEN", DealStatus: "ACCEPTED", DealReference: ref, DealID: "o" + id, AffectedDeals: []affectedDeal{{DealID: id, Status: "OPENED"}}, Level: f(0), Size: body.Size, Direction: body.Direction, StopLevel: body.StopLevel, ProfitLevel: body.ProfitLevel}

		return v.json(200, dealReferenceResponse{DealReference: ref})

	case req.Method == "DELETE" && strings.HasPrefix(path, "/api/v1/positions/"):
		id := strings.TrimPrefix(path, "/api/v1/positions/")
		for i, p := range v.positions {
			if p.Position.DealID == id {
				v.positions = append(v.positions[:i], v.positions[i+1:]...)
				ref := "p_" + id
				v.confirms[ref] = confirm{Status: "CLOSED", DealStatus: "ACCEPTED", DealReference: ref, DealID: id, AffectedDeals: []affectedDeal{{DealID: id, Status: "FULLY_CLOSED"}}, Level: f(49844.9), Profit: f(-0.01), ProfitCurrency: "USD"}

				return v.json(200, dealReferenceResponse{DealReference: ref})
			}
		}

		return v.json(404, map[string]string{"errorCode": "error.not-found.dealId"})

	case req.Method == "PUT" && strings.HasPrefix(path, "/api/v1/positions/"):
		id := strings.TrimPrefix(path, "/api/v1/positions/")
		for i := range v.positions {
			p := &v.positions[i].Position
			if p.DealID != id {
				continue
			}

			var body positionRequest
			_ = json.Unmarshal([]byte(req.Body), &body)
			p.StopLevel, p.ProfitLevel = body.StopLevel, body.ProfitLevel
			p.GuaranteedStop = body.GuaranteedStop

			ref := "p_" + id
			v.confirms[ref] = confirm{Status: "AMENDED", DealStatus: "ACCEPTED", DealReference: ref, DealID: id, AffectedDeals: []affectedDeal{{DealID: id, Status: "AMENDED"}}, StopLevel: p.StopLevel, ProfitLevel: p.ProfitLevel, Level: f(p.Level)}

			return v.json(200, dealReferenceResponse{DealReference: ref})
		}

		return v.json(404, map[string]string{"errorCode": "error.not-found.dealId"})

	case req.Method == "POST" && path == "/api/v1/workingorders":
		var body workingOrderRequest
		_ = json.Unmarshal([]byte(req.Body), &body)

		v.nextID++
		id := "w" + strconv.Itoa(v.nextID)
		size := 0.0
		if body.Size != nil {
			size = *body.Size
		}

		v.orders = append(v.orders, workingOrderEntry{WorkingOrderData: workingOrder{DealID: id, Direction: body.Direction, Epic: body.Epic, OrderSize: size, OrderLevel: body.Level, OrderType: body.Type, TimeInForce: tifGoodTillCancelled, StopLevel: body.StopLevel, ProfitLevel: body.ProfitLevel, CreatedDateUTC: "2026-12-25T23:41:36.835"}, MarketData: marketRow{Epic: body.Epic}})
		if body.GoodTillDate != "" {
			n := len(v.orders) - 1
			v.orders[n].WorkingOrderData.TimeInForce = tifGoodTillDate
			v.orders[n].WorkingOrderData.GoodTillDateUTC = &body.GoodTillDate
		}

		ref := v.newRef("o")
		v.confirms[ref] = confirm{Status: "OPEN", DealStatus: "ACCEPTED", DealReference: ref, DealID: id, AffectedDeals: []affectedDeal{{DealID: id, Status: "OPENED"}}, Level: f(body.Level), StopLevel: body.StopLevel, ProfitLevel: body.ProfitLevel}

		return v.json(200, dealReferenceResponse{DealReference: ref})

	case req.Method == "PUT" && strings.HasPrefix(path, "/api/v1/workingorders/"):
		id := strings.TrimPrefix(path, "/api/v1/workingorders/")
		for i := range v.orders {
			w := &v.orders[i].WorkingOrderData
			if w.DealID != id {
				continue
			}

			var body workingOrderRequest
			_ = json.Unmarshal([]byte(req.Body), &body)
			w.OrderLevel, w.StopLevel, w.ProfitLevel = body.Level, body.StopLevel, body.ProfitLevel
			if body.GoodTillDate == "" {
				w.TimeInForce, w.GoodTillDateUTC = tifGoodTillCancelled, nil
			} else {
				w.TimeInForce, w.GoodTillDateUTC = tifGoodTillDate, &body.GoodTillDate
			}

			ref := v.newRef("o")
			v.confirms[ref] = confirm{Status: "AMENDED", DealStatus: "ACCEPTED", DealReference: ref, DealID: id, AffectedDeals: []affectedDeal{{DealID: id, Status: "AMENDED"}}, Level: f(body.Level)}

			return v.json(200, dealReferenceResponse{DealReference: ref})
		}

		return v.json(404, map[string]string{"errorCode": "error.not-found.dealId"})

	case req.Method == "DELETE" && strings.HasPrefix(path, "/api/v1/workingorders/"):
		id := strings.TrimPrefix(path, "/api/v1/workingorders/")
		for i, o := range v.orders {
			if o.WorkingOrderData.DealID == id {
				v.orders = append(v.orders[:i], v.orders[i+1:]...)
				ref := v.newRef("o")
				v.confirms[ref] = confirm{Status: "DELETED", DealStatus: "ACCEPTED", DealReference: ref, DealID: id, AffectedDeals: []affectedDeal{{DealID: id, Status: "DELETED"}}}

				return v.json(200, dealReferenceResponse{DealReference: ref})
			}
		}

		return v.json(404, map[string]string{"errorCode": "error.not-found.dealId"})
	}

	return v.json(500, map[string]string{"errorCode": "error.unexpected"})
}

func (v *venueFake) newRef(prefix string) string {
	v.nextID++
	return fmt.Sprintf("%s_ref%d", prefix, v.nextID)
}

func (v *venueFake) countOps(prefix string) int {
	n := 0
	for _, op := range v.ops {
		if strings.HasPrefix(op, prefix) {
			n++
		}
	}

	return n
}

// withVenue is a client on a fresh venue, logged in.
func withVenue(t *testing.T, hedging bool) (*Client, *venueFake) {
	t.Helper()

	withClock(t, time.Date(2026, 12, 25, 23, 41, 0, 0, time.UTC))
	v := newVenue(hedging)
	c, _ := testClient(t, v.handle)

	return c, v
}

func (v *venueFake) addPosition(id string, size float64, stop, take *float64) {
	v.positions = append(v.positions, positionEntry{Position: position{DealID: id, DealReference: "p_" + id, Size: size, Direction: directionBuy, Level: 49892.25, StopLevel: stop, ProfitLevel: take}, Market: marketRow{Epic: "BTCUSD"}})
}

func resultOf(t *testing.T, results []acct.CreateOrderResult, i int) acct.CreateOrderResult {
	t.Helper()

	if len(results) <= i {
		t.Fatalf("result %d missing (%d results)", i, len(results))
	}

	return results[i]
}

// ── createOrders ─────────────────────────────────────────────────────────────

// GLF's bracket: one venue call, the levels attached to the position, the
// fill price read from the position (the confirmation says 0), and the legs
// answered under the ids getOrders will list them by.
func TestCreateOrdersBracket(t *testing.T) {
	c, v := withVenue(t, true)

	resp, err := c.CreateOrders(ex.CreateOrdersParams{Orders: []ex.CreateOrderParams{
		order(acct.OrderSideBuy, acct.OrderTypeMarket, "0.0001", "", "", "glf_1", false),
		order(acct.OrderSideSell, acct.OrderTypeStopMarket, "0.0001", "", "48000", "glf_1", true),
		order(acct.OrderSideSell, acct.OrderTypeTakeProfitMarket, "0.0001", "", "52000", "glf_1", true),
	}})
	if err != nil {
		t.Fatal(err)
	}

	if v.countOps("POST /api/v1/positions") != 1 {
		t.Fatalf("the bracket is one venue call: %v", v.ops)
	}

	if len(v.positions) != 1 || v.positions[0].Position.StopLevel == nil || *v.positions[0].Position.StopLevel != 48000 || v.positions[0].Position.ProfitLevel == nil || *v.positions[0].Position.ProfitLevel != 52000 {
		t.Fatalf("levels attached: %+v", v.positions)
	}

	entry, stop, take := resultOf(t, resp.Results, 0), resultOf(t, resp.Results, 1), resultOf(t, resp.Results, 2)
	if !entry.Success || entry.Order == nil || entry.Order.OrderID != "p1" || entry.Order.Status != acct.OrderStatusFilled || entry.Order.AveragePrice != "49892.25" {
		t.Fatalf("entry: %+v", entry)
	}

	if !stop.Success || stop.Order.OrderID != "psl-p1" || stop.Order.TriggerPrice != "48000" || !stop.Order.ReduceOnly || stop.Order.Side != acct.OrderSideSell || stop.Order.Type != acct.OrderTypeStopMarket {
		t.Fatalf("stop leg: %+v", stop)
	}

	if !take.Success || take.Order.OrderID != "ptp-p1" || take.Order.Type != acct.OrderTypeTakeProfitMarket {
		t.Fatalf("take leg: %+v", take)
	}

	// and getOrders lists exactly those legs
	orders, err := c.NormalizedOrders()
	if err != nil {
		t.Fatal(err)
	}

	listed := orders.Scopes[acct.ScopeCFD].Orders
	if len(listed) != 2 || listed[0].OrderID != "psl-p1" || listed[1].OrderID != "ptp-p1" {
		t.Fatalf("listed: %+v", listed)
	}
}

// A rejected deal answers HTTP 200 and a deal reference; the verdict is in
// the confirmation. The entry and its legs all fail, nothing is open.
func TestCreateOrdersRejectedBracket(t *testing.T) {
	c, v := withVenue(t, true)
	v.reject = "LONG_ONLY"

	resp, _ := c.CreateOrders(ex.CreateOrdersParams{Orders: []ex.CreateOrderParams{
		order(acct.OrderSideSell, acct.OrderTypeMarket, "1", "", "", "g", false),
		order(acct.OrderSideBuy, acct.OrderTypeStopMarket, "1", "", "11", "g", true),
	}})

	for i, r := range resp.Results {
		if r.Success || !strings.Contains(r.Error, "LONG_ONLY") {
			t.Fatalf("result %d: %+v", i, r)
		}
	}

	if len(v.positions) != 0 {
		t.Fatalf("nothing may be open: %+v", v.positions)
	}
}

func TestCreateOrdersPlanningErrorsOnlyTouchTheirOrder(t *testing.T) {
	c, _ := withVenue(t, true)

	resp, _ := c.CreateOrders(ex.CreateOrdersParams{Orders: []ex.CreateOrderParams{
		order(acct.OrderSideBuy, acct.OrderTypeLimit, "1", "46000", "", "", false),
		order(acct.OrderSideSell, acct.OrderTypeLimit, "1", "60000", "", "", true),          // reduce-only limit: refused
		order(acct.OrderSideBuy, acct.OrderTypeStopLimit, "1", "46000", "47000", "", false), // no stop-limit on the venue
	}})

	if !resp.Results[0].Success || !strings.Contains(resp.Results[1].Error, "reduceOnly limit") || !strings.Contains(resp.Results[2].Error, "stop_limit") {
		t.Fatalf("results: %+v", resp.Results)
	}
}

// Hedging account: opposite deals open new positions, so a reduce-only
// market order for the position's full size closes the deal whole.
func TestCreateOrdersCloseWholeInHedgingMode(t *testing.T) {
	c, v := withVenue(t, true)
	v.addPosition("p7", 0.0001, nil, nil)

	resp, _ := c.CreateOrders(ex.CreateOrdersParams{Orders: []ex.CreateOrderParams{order(acct.OrderSideSell, acct.OrderTypeMarket, "0.0001", "", "", "", true)}})

	r := resultOf(t, resp.Results, 0)
	if !r.Success || r.Order.OrderID != "p7" || !r.Order.ReduceOnly || r.Order.Status != acct.OrderStatusFilled || r.Order.AveragePrice != "49844.9" {
		t.Fatalf("close: %+v", r)
	}

	if len(v.positions) != 0 || v.countOps("POST /api/v1/positions") != 0 || v.countOps("DELETE /api/v1/positions/p7") != 1 {
		t.Fatalf("closed by deal, not by an opposite deal: %v", v.ops)
	}
}

func TestCreateOrdersPartialCloseRefusedInHedgingMode(t *testing.T) {
	c, v := withVenue(t, true)
	v.addPosition("p7", 0.0001, nil, nil)

	resp, _ := c.CreateOrders(ex.CreateOrdersParams{Orders: []ex.CreateOrderParams{order(acct.OrderSideSell, acct.OrderTypeMarket, "0.00005", "", "", "", true)}})

	r := resultOf(t, resp.Results, 0)
	if r.Success || !strings.Contains(r.Error, "hedging mode") {
		t.Fatalf("a partial close on a hedging account must be refused: %+v", r)
	}

	if len(v.positions) != 1 || v.countOps("POST /api/v1/positions") != 0 {
		t.Fatalf("the position must be untouched: %v", v.ops)
	}
}

// Netting account: an opposite deal of the requested size reduces the position.
func TestCreateOrdersPartialCloseInNettingMode(t *testing.T) {
	c, v := withVenue(t, false)
	v.addPosition("p7", 0.0002, nil, nil)

	resp, _ := c.CreateOrders(ex.CreateOrdersParams{Orders: []ex.CreateOrderParams{order(acct.OrderSideSell, acct.OrderTypeMarket, "0.0001", "", "", "", true)}})

	r := resultOf(t, resp.Results, 0)
	if !r.Success || r.Order.Components["close"] != "partial" {
		t.Fatalf("partial close: %+v", r)
	}

	if v.countOps("DELETE") != 0 || v.countOps("POST /api/v1/positions") != 1 {
		t.Fatalf("one opposite deal: %v", v.ops)
	}
}

func TestCreateOrdersCloseNeedsAPosition(t *testing.T) {
	c, v := withVenue(t, true)
	v.addPosition("p7", 0.0001, nil, nil)

	// a BUY closes a short; the only position is long
	resp, _ := c.CreateOrders(ex.CreateOrdersParams{Orders: []ex.CreateOrderParams{order(acct.OrderSideBuy, acct.OrderTypeMarket, "0.0001", "", "", "", true)}})
	if r := resultOf(t, resp.Results, 0); r.Success || !strings.Contains(r.Error, "no open short position") {
		t.Fatalf("close: %+v", r)
	}

	// more than one position could take the close
	v.addPosition("p8", 0.0001, nil, nil)
	resp, _ = c.CreateOrders(ex.CreateOrdersParams{Orders: []ex.CreateOrderParams{order(acct.OrderSideSell, acct.OrderTypeMarket, "0.0001", "", "", "", true)}})
	if r := resultOf(t, resp.Results, 0); r.Success || !strings.Contains(r.Error, "2 open long positions") {
		t.Fatalf("ambiguous close: %+v", r)
	}

	// positionSide narrows it only between directions, not between two longs
	resp, _ = c.CreateOrders(ex.CreateOrdersParams{Orders: []ex.CreateOrderParams{order(acct.OrderSideSell, acct.OrderTypeMarket, "0.0001", "", "", "", true)}})
	if resultOf(t, resp.Results, 0).Success {
		t.Fatal("still ambiguous")
	}

	if len(v.positions) != 2 || v.countOps("DELETE") != 0 {
		t.Fatalf("untouched: %v", v.ops)
	}
}

// A standalone reduce-only stop becomes a level of the open position; the
// PUT re-sends the take level the venue would otherwise reset.
func TestCreateOrdersAttachLegKeepsOtherLevel(t *testing.T) {
	c, v := withVenue(t, true)
	v.addPosition("p7", 0.0001, nil, f(52000))

	resp, _ := c.CreateOrders(ex.CreateOrdersParams{Orders: []ex.CreateOrderParams{order(acct.OrderSideSell, acct.OrderTypeStopMarket, "0.0001", "", "48000.05", "", true)}})

	r := resultOf(t, resp.Results, 0)
	if !r.Success || r.Order.OrderID != "psl-p7" || r.Order.TriggerPrice != "48000.05" {
		t.Fatalf("attach: %+v", r)
	}

	p := v.positions[0].Position
	if p.StopLevel == nil || *p.StopLevel != 48000.05 || p.ProfitLevel == nil || *p.ProfitLevel != 52000 {
		t.Fatalf("the take level must survive the PUT: %+v", p)
	}
}

func TestCreateOrdersAttachLegNeedsExactlyOnePosition(t *testing.T) {
	c, _ := withVenue(t, true)

	resp, _ := c.CreateOrders(ex.CreateOrdersParams{Orders: []ex.CreateOrderParams{order(acct.OrderSideSell, acct.OrderTypeStopMarket, "0.0001", "", "48000", "", true)}})
	if r := resultOf(t, resp.Results, 0); r.Success || !strings.Contains(r.Error, "no open long position") {
		t.Fatalf("nothing to protect: %+v", r)
	}
}

// A pending entry carries its protection like a market entry does.
func TestCreateOrdersPendingEntryWithLegs(t *testing.T) {
	c, v := withVenue(t, true)

	resp, _ := c.CreateOrders(ex.CreateOrdersParams{Orders: []ex.CreateOrderParams{
		order(acct.OrderSideBuy, acct.OrderTypeLimit, "0.0001", "46000.05", "", "g", false),
		order(acct.OrderSideSell, acct.OrderTypeStopMarket, "0.0001", "", "44000", "g", true),
	}})

	entry, leg := resultOf(t, resp.Results, 0), resultOf(t, resp.Results, 1)
	if len(v.orders) != 1 {
		t.Fatalf("one pending order: %+v", v.orders)
	}

	id := v.orders[0].WorkingOrderData.DealID
	if !entry.Success || entry.Order == nil || entry.Order.OrderID != id || entry.Order.Type != acct.OrderTypeLimit || entry.Order.Price != "46000.05" || entry.Order.Status != acct.OrderStatusNew {
		t.Fatalf("pending entry: %+v (want id %s)", entry, id)
	}

	if !leg.Success || leg.Order == nil || leg.Order.OrderID != "wsl-"+id {
		t.Fatalf("pending leg: %+v", leg)
	}

	if len(v.orders) != 1 || v.orders[0].WorkingOrderData.StopLevel == nil {
		t.Fatalf("level attached to the pending order: %+v", v.orders)
	}
}

// cancelGroupOnFailure: when one entry of a group fails, the group's other
// entries are undone — a position is closed, a pending order deleted.
func TestCreateOrdersCancelGroupOnFailure(t *testing.T) {
	c, v := withVenue(t, true)

	// the market entry succeeds; the limit entry is refused by the venue
	resp, _ := c.CreateOrders(ex.CreateOrdersParams{
		CancelGroupOnFailure: true,
		Orders: []ex.CreateOrderParams{
			order(acct.OrderSideBuy, acct.OrderTypeMarket, "0.0001", "", "", "g", false),
			order(acct.OrderSideBuy, acct.OrderTypeLimit, "0.0001", "46000", "", "g", false),
			order(acct.OrderSideSell, acct.OrderTypeLimit, "0.0001", "46000", "", "g", true), // refused while planning
		},
	})

	if resp.Results[0].Success || !strings.Contains(resp.Results[0].Error, "cancelGroupOnFailure") {
		t.Fatalf("the placed entry is undone: %+v", resp.Results[0])
	}

	if len(v.positions) != 0 || v.countOps("DELETE /api/v1/positions/p") != 1 {
		t.Fatalf("group cleanup: %v", v.ops)
	}
}

// ── cancelOrders / modifyOrders ──────────────────────────────────────────────

func TestCancelOrdersLegClearsOnlyThatLevel(t *testing.T) {
	c, v := withVenue(t, true)
	v.addPosition("p7", 0.0001, f(48000), f(52000))

	resp, err := c.CancelOrders(ex.CancelOrdersParams{Market: btc, IDs: []string{"ptp-p7"}})
	if err != nil {
		t.Fatal(err)
	}

	r := resp.Results[0]
	if !r.Success || r.OrderID != "ptp-p7" {
		t.Fatalf("cancel: %+v", r)
	}

	p := v.positions[0].Position
	if p.ProfitLevel != nil || p.StopLevel == nil || *p.StopLevel != 48000 {
		t.Fatalf("only the take level goes: %+v", p)
	}
}

func TestCancelOrdersAlreadyGoneIsSuccess(t *testing.T) {
	c, _ := withVenue(t, true)

	// legs whose position closed (a level fired) and a pending order that
	// already filled or was cancelled
	resp, _ := c.CancelOrders(ex.CancelOrdersParams{Market: btc, IDs: []string{"psl-p7", "ptp-p7", "w1", "wsl-w9"}})
	for i, r := range resp.Results {
		if !r.Success {
			t.Fatalf("result %d: %+v", i, r)
		}
	}

	for _, i := range []int{0, 1, 3} {
		if resp.Results[i].Extra["already_gone"] != true {
			t.Fatalf("a leg whose deal is gone says so: %+v", resp.Results[i])
		}
	}
}

func TestCancelOrdersAllPendingOfTheMarket(t *testing.T) {
	c, v := withVenue(t, true)
	_, _ = c.CreateOrders(ex.CreateOrdersParams{Orders: []ex.CreateOrderParams{order(acct.OrderSideBuy, acct.OrderTypeLimit, "1", "46000", "", "", false)}})
	v.orders = append(v.orders, workingOrderEntry{WorkingOrderData: workingOrder{DealID: "other", Epic: "ETHUSD", OrderType: orderTypeLimit, OrderLevel: 10}})

	resp, _ := c.CancelOrders(ex.CancelOrdersParams{Market: btc})
	r := resp.Results[0]
	if !r.Success || len(r.Extra["cancelled"].([]string)) != 1 {
		t.Fatalf("cancel-all: %+v", r)
	}

	if len(v.orders) != 1 || v.orders[0].WorkingOrderData.DealID != "other" {
		t.Fatalf("only this market's orders go: %+v", v.orders)
	}
}

func TestModifyOrdersMovesLegsAndPendingOrders(t *testing.T) {
	c, v := withVenue(t, true)
	v.addPosition("p7", 0.0001, f(48000), f(52000))

	resp, _ := c.CreateOrders(ex.CreateOrdersParams{Orders: []ex.CreateOrderParams{order(acct.OrderSideBuy, acct.OrderTypeLimit, "1", "46000.05", "", "", false)}})
	pending := resp.Results[0].Order.OrderID

	// give the pending order a GTD so the amend has to preserve it
	goodTill := "2026-12-26T02:00:00.000"
	v.orders[0].WorkingOrderData.TimeInForce = tifGoodTillDate
	v.orders[0].WorkingOrderData.GoodTillDateUTC = &goodTill

	modified, err := c.ModifyOrders(ex.ModifyOrdersParams{Market: btc, Orders: []ex.ModifyOrderParams{
		{OrderID: "psl-p7", TriggerPrice: "47000.05"},
		{OrderID: pending, Price: "46500.05"},
	}})
	if err != nil {
		t.Fatal(err)
	}

	for i, r := range modified.Results {
		if !r.Success {
			t.Fatalf("modify %d: %+v", i, r)
		}
	}

	p := v.positions[0].Position
	if p.StopLevel == nil || *p.StopLevel != 47000.05 || p.ProfitLevel == nil || *p.ProfitLevel != 52000 {
		t.Fatalf("the stop moved, the take stayed: %+v", p)
	}

	w := v.orders[0].WorkingOrderData
	if w.OrderLevel != 46500.05 || w.TimeInForce != tifGoodTillDate || w.GoodTillDateUTC == nil {
		t.Fatalf("the pending order moved and kept its expiry: %+v", w)
	}

	// size cannot be amended
	modified, _ = c.ModifyOrders(ex.ModifyOrdersParams{Market: btc, Orders: []ex.ModifyOrderParams{{OrderID: pending, Quantity: "2"}}})
	if modified.Results[0].Success || !strings.Contains(modified.Results[0].Error, "size") {
		t.Fatalf("size amend: %+v", modified.Results[0])
	}
}
