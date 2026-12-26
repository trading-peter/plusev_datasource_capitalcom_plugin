package capitalcom

import (
	"fmt"
	"strings"
	"time"

	acct "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange/account"
)

// Venue working-order types and time-in-force labels.
const (
	orderTypeLimit = "LIMIT"
	orderTypeStop  = "STOP"

	tifGoodTillCancelled = "GOOD_TILL_CANCELLED"
	tifGoodTillDate      = "GOOD_TILL_DATE"
)

// WorkingOrders reads every pending order (the endpoint is unpaginated; it
// only ever holds open ones).
func (c *Client) WorkingOrders() ([]workingOrderEntry, error) {
	var out workingOrdersResponse
	if _, err := c.call("GET", "/api/v1/workingorders", nil, nil, &out); err != nil {
		return nil, fmt.Errorf("failed to fetch working orders: %w", err)
	}

	return out.WorkingOrders, nil
}

// findWorkingOrder reads one pending order. The venue has no single-order
// endpoint, so this lists them all and picks the deal; an unknown deal is
// reported as the venue's own not-found.
func (c *Client) findWorkingOrder(dealID string) (*workingOrderEntry, error) {
	entries, err := c.WorkingOrders()
	if err != nil {
		return nil, err
	}

	for i := range entries {
		if entries[i].WorkingOrderData.DealID == dealID {
			return &entries[i], nil
		}
	}

	return nil, &APIError{Status: 404, Code: "error.not-found.dealId"}
}

// NormalizedOrders is the getOrders answer: every pending order, plus the
// attached stop and take levels of open positions and of pending entries.
//
// An attached level IS an order to every consumer of this contract — it is
// drawn, moved and cancelled like one — so it is listed under a synthetic id
// (protectionLegID) that cancelOrders and modifyOrders resolve back to the
// deal it belongs to.
func (c *Client) NormalizedOrders() (*acct.OrdersResponse, error) {
	entries, err := c.WorkingOrders()
	if err != nil {
		return nil, err
	}

	positions, err := c.Positions()
	if err != nil {
		return nil, err
	}

	orders := make([]acct.Order, 0, len(entries)+2*len(positions))
	for _, e := range entries {
		if o, ok := normalizeWorkingOrder(e); ok {
			orders = append(orders, o)
		}

		orders = append(orders, protectionLegsOfOrder(e)...)
	}

	for _, p := range positions {
		orders = append(orders, protectionLegsOfPosition(p)...)
	}

	resp := &acct.OrdersResponse{
		FetchedAt: fetchedAt(),
		Scopes:    map[acct.ScopeType]acct.OrderScope{},
		Extra:     map[string]any{},
	}

	if len(orders) > 0 {
		resp.Scopes[acct.ScopeCFD] = acct.OrderScope{ScopeID: c.session.accountID, Orders: orders, Extra: map[string]any{}}
	}

	return resp, nil
}

// timeInForceOf maps the venue's label onto the contract's.
func timeInForceOf(tif string) acct.TimeInForce {
	switch strings.ToUpper(strings.TrimSpace(tif)) {
	case tifGoodTillDate:
		return acct.TimeInForceGTD
	case tifGoodTillCancelled:
		return acct.TimeInForceGTC
	}

	return acct.TimeInForceUnknown
}

// normalizeWorkingOrder maps a pending order onto the contract's shape.
// The venue only knows LIMIT and STOP pending orders; a STOP fills at market
// when its level trades, so it is a stop-market order in contract terms.
func normalizeWorkingOrder(e workingOrderEntry) (acct.Order, bool) {
	w := e.WorkingOrderData
	if w.DealID == "" || w.Epic == "" {
		return acct.Order{}, false
	}

	order := acct.Order{
		OrderID:           w.DealID,
		Symbol:            w.Epic,
		Side:              sideOf(w.Direction),
		Status:            acct.OrderStatusNew,
		Quantity:          num(w.OrderSize),
		RemainingQuantity: num(w.OrderSize),
		TimeInForce:       timeInForceOf(w.TimeInForce),
		CreatedAt:         parseAPITime(w.CreatedDateUTC),
		Components: map[string]string{
			"venue_type":    w.OrderType,
			"venue_tif":     w.TimeInForce,
			"market_status": e.MarketData.MarketStatus,
		},
		Extra: map[string]any{},
	}

	switch strings.ToUpper(strings.TrimSpace(w.OrderType)) {
	case orderTypeLimit:
		order.Type = acct.OrderTypeLimit
		order.Price = num(w.OrderLevel)
	case orderTypeStop:
		order.Type = acct.OrderTypeStopMarket
		order.TriggerPrice = num(w.OrderLevel)
	default:
		order.Type = acct.OrderTypeUnknown
	}

	if w.GoodTillDateUTC != nil {
		order.Components["good_till_date"] = *w.GoodTillDateUTC
	}

	return order, true
}

// legSource is the deal an attached stop/take level belongs to.
type legSource struct {
	ownerDealID   string
	dealReference string
	epic          string
	side          acct.OrderSide
	size          float64
	guaranteed    bool
	trailing      *bool
	created       time.Time
	pending       bool // attached to a pending entry rather than to a position
}

// leg renders one attached level as an order: reduce-only by construction
// (it can only close the deal it belongs to) and open as long as that deal.
func (s legSource) leg(level string, price float64) acct.Order {
	orderType := acct.OrderTypeTakeProfitMarket
	if level == "stop" {
		orderType = acct.OrderTypeStopMarket
	}

	trailing := "false"
	if s.trailing != nil && *s.trailing {
		trailing = "true"
	}

	attachedTo := "position"
	if s.pending {
		attachedTo = "working_order"
	}

	components := map[string]string{
		"owner_deal_id":   s.ownerDealID,
		"attached_to":     attachedTo,
		"guaranteed_stop": fmt.Sprintf("%t", s.guaranteed),
		"trailing_stop":   trailing,
	}

	if s.dealReference != "" {
		components["owner_deal_reference"] = s.dealReference
	}

	return acct.Order{
		OrderID:      protectionLegID(level, s.ownerDealID, s.pending),
		Symbol:       s.epic,
		Side:         s.side,
		Type:         orderType,
		Status:       acct.OrderStatusNew,
		Quantity:     num(s.size),
		TriggerPrice: num(price),
		ReduceOnly:   true,
		TimeInForce:  acct.TimeInForceGTC,
		CreatedAt:    s.created,
		Components:   components,
		Extra:        map[string]any{},
	}
}

// protectionLegsOfOrder lists the stop/take levels attached to a pending
// entry; they move onto the position the entry opens.
func protectionLegsOfOrder(e workingOrderEntry) []acct.Order {
	w := e.WorkingOrderData
	if w.DealID == "" {
		return nil
	}

	src := legSource{
		ownerDealID: w.DealID,
		epic:        w.Epic,
		side:        sideOf(w.Direction).Invert(),
		size:        w.OrderSize,
		guaranteed:  w.GuaranteedStop,
		trailing:    w.TrailingStop,
		created:     parseAPITime(w.CreatedDateUTC),
		pending:     true,
	}

	return attachedLegs(src, w.StopLevel, w.ProfitLevel)
}

// protectionLegsOfPosition lists the stop/take levels attached to an open
// position.
func protectionLegsOfPosition(e positionEntry) []acct.Order {
	p := e.Position
	if p.DealID == "" {
		return nil
	}

	src := legSource{
		ownerDealID:   p.DealID,
		dealReference: p.DealReference,
		epic:          e.Market.Epic,
		side:          sideOf(p.Direction).Invert(),
		size:          p.Size,
		guaranteed:    p.GuaranteedStop,
		trailing:      p.TrailingStop,
		created:       parseAPITime(p.CreatedDateUTC),
	}

	return attachedLegs(src, p.StopLevel, p.ProfitLevel)
}

// attachedLegs renders whichever of the two levels is set.
func attachedLegs(src legSource, stop, take *float64) []acct.Order {
	if stop == nil && take == nil {
		return nil
	}

	legs := make([]acct.Order, 0, 2)
	if stop != nil {
		legs = append(legs, src.leg("stop", *stop))
	}

	if take != nil {
		legs = append(legs, src.leg("take", *take))
	}

	return legs
}
