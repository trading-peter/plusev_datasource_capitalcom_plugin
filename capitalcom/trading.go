package capitalcom

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	ex "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange"
	acct "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange/account"
)

// sizeEpsilon is the relative slack when comparing an order's size with a
// position's (both went through float64).
const sizeEpsilon = 1e-9

// ── createOrders ─────────────────────────────────────────────────────────────

// CreateOrders places a batch (see PlanOrders for how orders group).
func (c *Client) CreateOrders(params ex.CreateOrdersParams) (*acct.CreateOrdersResponse, error) {
	plans, errs := PlanOrders(params.Orders)

	results := make([]acct.CreateOrderResult, len(params.Orders))
	for i := range results {
		results[i] = acct.CreateOrderResult{Index: i, ClientOrderID: params.Orders[i].ClientOrderID, GroupID: params.Orders[i].GroupID}
	}

	for i, err := range errs {
		results[i].Error = err.Error()
	}

	for _, plan := range plans {
		switch plan.kind {
		case planOpenPosition:
			c.openPosition(plan, params.Orders, results)
		case planPlaceOrder:
			c.placeOrder(plan, params.Orders, results)
		case planClosePosition:
			c.closePosition(plan, params.Orders, results)
		case planAttachLevel:
			c.attachLevel(plan, params.Orders, results)
		}
	}

	if params.CancelGroupOnFailure {
		c.cancelFailedGroups(params.Orders, results)
	}

	return &acct.CreateOrdersResponse{SubmittedAt: fetchedAt(), Results: results}, nil
}

// fail marks one result failed.
func fail(results []acct.CreateOrderResult, index int, err error) {
	results[index].Success = false
	results[index].Error = err.Error()
	results[index].Order = nil
}

// failWithLegs fails an entry and the legs attached to it for one reason.
func failWithLegs(plan orderPlan, results []acct.CreateOrderResult, err error) {
	for _, i := range []int{plan.entry, plan.stop, plan.take} {
		if i >= 0 {
			fail(results, i, err)
		}
	}
}

// postPosition places a market order and waits for the verdict.
func (c *Client) postPosition(req positionRequest) (*confirm, error) {
	var ref dealReferenceResponse
	if _, err := c.call("POST", "/api/v1/positions", nil, req, &ref); err != nil {
		return nil, err
	}

	return accepted(c.confirm(ref.DealReference))
}

// postWorkingOrder places a pending order and waits for the verdict.
func (c *Client) postWorkingOrder(req workingOrderRequest) (*confirm, error) {
	var ref dealReferenceResponse
	if _, err := c.call("POST", "/api/v1/workingorders", nil, req, &ref); err != nil {
		return nil, err
	}

	return accepted(c.confirm(ref.DealReference))
}

// openPosition: a market entry with its protection legs as attached levels
// — one POST /positions. The venue rounds the levels to the market's step
// and echoes them in the confirmation.
func (c *Client) openPosition(plan orderPlan, orders []ex.CreateOrderParams, results []acct.CreateOrderResult) {
	entry := orders[plan.entry]

	size, err := parseFloat(entry.Quantity)
	if err != nil {
		failWithLegs(plan, results, fmt.Errorf("orders[%d]: %w", plan.entry, err))
		return
	}

	req := positionRequest{Epic: entry.Market.Symbol, Direction: directionOf(entry.Side), Size: &size}

	if plan.stop >= 0 {
		if req.StopLevel, err = legLevel(orders[plan.stop]); err != nil {
			failWithLegs(plan, results, fmt.Errorf("orders[%d]: %w", plan.stop, err))
			return
		}
	}

	if plan.take >= 0 {
		if req.ProfitLevel, err = legLevel(orders[plan.take]); err != nil {
			failWithLegs(plan, results, fmt.Errorf("orders[%d]: %w", plan.take, err))
			return
		}
	}

	cf, err := c.postPosition(req)
	if err != nil {
		failWithLegs(plan, results, err)
		return
	}

	dealID := openedDealID(cf)

	// The confirmation is written in two phases: read the instant the deal
	// is accepted, it already says OPENED but carries level 0 (measured
	// 2026-12-25) — the fill price lands moments later. The position itself
	// is authoritative from the start.
	fillLevel, stopLevel, takeLevel := cf.Level, cf.StopLevel, cf.ProfitLevel
	if p, err := c.Position(dealID); err == nil {
		fillLevel = &p.Position.Level
		stopLevel, takeLevel = p.Position.StopLevel, p.Position.ProfitLevel
	} else {
		c.log.WarnWithData("capital.com: could not read the opened position", map[string]any{"dealId": dealID, "error": err.Error()})
	}

	results[plan.entry].Success = true
	results[plan.entry].Order = &acct.Order{
		OrderID:          dealID,
		ClientOrderID:    entry.ClientOrderID,
		Symbol:           entry.Market.Symbol,
		Side:             entry.Side,
		Type:             acct.OrderTypeMarket,
		Status:           acct.OrderStatusFilled,
		Quantity:         num(size),
		ExecutedQuantity: num(size),
		AveragePrice:     positivePrice(fillLevel),
		CreatedAt:        fetchedAt(),
		Components: map[string]string{
			"order_deal_id":  cf.DealID,
			"deal_reference": cf.DealReference,
		},
		Extra: map[string]any{},
	}

	c.fillLegs(plan, orders, results, legSource{ownerDealID: dealID, epic: entry.Market.Symbol, side: entry.Side.Invert(), size: size, guaranteed: cf.GuaranteedStop, created: fetchedAt()}, stopLevel, takeLevel)
}

// positivePrice renders a price the venue reported, treating a placeholder
// zero as absent.
func positivePrice(p *float64) string {
	if p == nil || *p <= 0 {
		return ""
	}

	return num(*p)
}

// placeOrder: a pending LIMIT/STOP entry, its protection legs attached.
func (c *Client) placeOrder(plan orderPlan, orders []ex.CreateOrderParams, results []acct.CreateOrderResult) {
	entry := orders[plan.entry]

	size, err := parseFloat(entry.Quantity)
	if err != nil {
		failWithLegs(plan, results, fmt.Errorf("orders[%d]: %w", plan.entry, err))
		return
	}

	level, err := entryPrice(entry)
	if err != nil {
		failWithLegs(plan, results, fmt.Errorf("orders[%d]: %w", plan.entry, err))
		return
	}

	req := workingOrderRequest{Epic: entry.Market.Symbol, Direction: directionOf(entry.Side), Size: &size, Level: level, Type: orderTypeLimit}
	if isStopOrder(entry) {
		req.Type = orderTypeStop
	}

	if entry.TimeInForce == acct.TimeInForceGTD {
		if req.GoodTillDate, err = goodTillDate(entry.ExpireTime); err != nil {
			failWithLegs(plan, results, fmt.Errorf("orders[%d]: %w", plan.entry, err))
			return
		}
	}

	if plan.stop >= 0 {
		if req.StopLevel, err = legLevel(orders[plan.stop]); err != nil {
			failWithLegs(plan, results, fmt.Errorf("orders[%d]: %w", plan.stop, err))
			return
		}
	}

	if plan.take >= 0 {
		if req.ProfitLevel, err = legLevel(orders[plan.take]); err != nil {
			failWithLegs(plan, results, fmt.Errorf("orders[%d]: %w", plan.take, err))
			return
		}
	}

	cf, err := c.postWorkingOrder(req)
	if err != nil {
		failWithLegs(plan, results, err)
		return
	}

	dealID := openedDealID(cf)
	orderType := acct.OrderTypeLimit
	if req.Type == orderTypeStop {
		orderType = acct.OrderTypeStopMarket
	}

	order := &acct.Order{
		OrderID:           dealID,
		ClientOrderID:     entry.ClientOrderID,
		Symbol:            entry.Market.Symbol,
		Side:              entry.Side,
		Type:              orderType,
		Status:            acct.OrderStatusNew,
		Quantity:          num(size),
		RemainingQuantity: num(size),
		TimeInForce:       acct.TimeInForceGTC,
		CreatedAt:         fetchedAt(),
		Components: map[string]string{
			"deal_reference": cf.DealReference,
			"venue_type":     req.Type,
		},
		Extra: map[string]any{},
	}

	// The venue rounds a level to the market's step and reports it in the
	// confirmation — except in a confirmation read before it finished
	// writing it, which says 0 (measured 2026-12-25). The request's level is
	// the fallback.
	reported := level
	if cf.Level != nil && *cf.Level > 0 {
		reported = *cf.Level
	}

	if orderType == acct.OrderTypeLimit {
		order.Price = num(reported)
	} else {
		order.TriggerPrice = num(reported)
	}

	if entry.TimeInForce == acct.TimeInForceGTD {
		order.TimeInForce = acct.TimeInForceGTD
		order.Components["good_till_date"] = req.GoodTillDate
	}

	results[plan.entry].Success = true
	results[plan.entry].Order = order

	c.fillLegs(plan, orders, results, legSource{ownerDealID: dealID, epic: entry.Market.Symbol, side: entry.Side.Invert(), size: size, guaranteed: cf.GuaranteedStop, created: fetchedAt(), pending: true}, cf.StopLevel, cf.ProfitLevel)
}

// fillLegs answers the attached legs of a placed entry with their synthetic
// ids and the levels the venue confirmed (nil falls back to the request).
func (c *Client) fillLegs(plan orderPlan, orders []ex.CreateOrderParams, results []acct.CreateOrderResult, src legSource, stop, take *float64) {
	if plan.stop >= 0 {
		level := stop
		if level == nil {
			if v, err := legLevel(orders[plan.stop]); err == nil {
				level = v
			}
		}

		if level != nil {
			results[plan.stop].Success = true
			results[plan.stop].Order = orderOf(src.leg("stop", *level), orders[plan.stop])
		}
	}

	if plan.take >= 0 {
		level := take
		if level == nil {
			if v, err := legLevel(orders[plan.take]); err == nil {
				level = v
			}
		}

		if level != nil {
			results[plan.take].Success = true
			results[plan.take].Order = orderOf(src.leg("take", *level), orders[plan.take])
		}
	}
}

// orderOf re-types a leg as the order it was requested as, so a caller
// pairing its request with the answer sees the same type on both sides.
func orderOf(leg acct.Order, request ex.CreateOrderParams) *acct.Order {
	if request.Type != "" && request.Type != acct.OrderTypeUnknown {
		leg.Type = request.Type
	}

	leg.ClientOrderID = request.ClientOrderID

	return &leg
}

// legLevel is the price a stop/take leg attaches.
func legLevel(o ex.CreateOrderParams) (*float64, error) {
	v, err := levelPrice(o)
	if err != nil {
		return nil, err
	}

	return &v, nil
}

// goodTillDate converts the contract's expireTime (Unix ms) into the venue's
// UTC timestamp.
func goodTillDate(expireTime string) (string, error) {
	ms, err := strconv.ParseInt(strings.TrimSpace(expireTime), 10, 64)
	if err != nil {
		return "", fmt.Errorf("expireTime %q is not a Unix millisecond timestamp", expireTime)
	}

	t := time.UnixMilli(ms).UTC()
	if n := now(); !n.IsZero() && !t.After(n) {
		return "", fmt.Errorf("expireTime %s is not in the future", t.Format(time.RFC3339))
	}

	return t.Format(apiTimeFormat), nil
}

// closePosition executes a reduce-only market order.
//
// Which deal it closes follows from the order: a sell closes a long. A
// request for the position's full size closes that deal (DELETE
// /positions/{deal}) — the position's attached levels go with it. A smaller
// size needs a netting account: there an opposite deal reduces the position;
// a hedging account would open a second, opposite position instead, so it is
// refused.
func (c *Client) closePosition(plan orderPlan, orders []ex.CreateOrderParams, results []acct.CreateOrderResult) {
	o := orders[plan.entry]

	qty, err := parseFloat(o.Quantity)
	if err != nil {
		fail(results, plan.entry, err)
		return
	}

	positions, err := c.Positions()
	if err != nil {
		fail(results, plan.entry, err)
		return
	}

	// the leg's side is the closing side: a sell closes a long
	want := directionOf(o.Side.Invert())

	matches := make([]positionEntry, 0, 1)
	for _, p := range positions {
		if !strings.EqualFold(p.Position.Direction, want) || !strings.EqualFold(p.Market.Epic, o.Market.Symbol) {
			continue
		}

		switch strings.ToLower(strings.TrimSpace(o.PositionSide)) {
		case "long":
			if want != directionBuy {
				continue
			}
		case "short":
			if want != directionSell {
				continue
			}
		}

		matches = append(matches, p)
	}

	if len(matches) == 0 {
		fail(results, plan.entry, fmt.Errorf("no open %s position on %s to close", longShort(want), o.Market.Symbol))
		return
	}

	full := make([]positionEntry, 0, 1)
	for _, p := range matches {
		if qty >= p.Position.Size*(1-sizeEpsilon) {
			full = append(full, p)
		}
	}

	switch {
	case len(full) > 1:
		fail(results, plan.entry, fmt.Errorf("%d open %s positions on %s could take this close; name positionSide or the exact size of one", len(full), longShort(want), o.Market.Symbol))
		return
	case len(full) == 1:
		c.closeDeal(plan.entry, full[0], o, results)
		return
	}

	hedging, err := c.HedgingMode()
	if err != nil {
		fail(results, plan.entry, err)
		return
	}

	if hedging {
		fail(results, plan.entry, fmt.Errorf("Capital.com is in hedging mode: the %s position on %s (%s) can only be closed whole, a reduce-only order for %s would open an opposite position", longShort(want), o.Market.Symbol, num(matches[0].Position.Size), o.Quantity))
		return
	}

	total := 0.0
	for _, p := range matches {
		total += p.Position.Size
	}

	if qty > total*(1+sizeEpsilon) {
		fail(results, plan.entry, fmt.Errorf("cannot close %s of a %s %s position on %s", o.Quantity, num(total), longShort(want), o.Market.Symbol))
		return
	}

	size := qty
	cf, err := c.postPosition(positionRequest{Epic: o.Market.Symbol, Direction: directionOf(o.Side), Size: &size})
	if err != nil {
		fail(results, plan.entry, err)
		return
	}

	results[plan.entry].Success = true
	results[plan.entry].Order = &acct.Order{
		OrderID:          openedDealID(cf),
		ClientOrderID:    o.ClientOrderID,
		Symbol:           o.Market.Symbol,
		Side:             o.Side,
		Type:             acct.OrderTypeMarket,
		Status:           acct.OrderStatusFilled,
		Quantity:         num(qty),
		ExecutedQuantity: num(qty),
		AveragePrice:     numPtr(cf.Level),
		ReduceOnly:       true,
		CreatedAt:        fetchedAt(),
		Components:       map[string]string{"close": "partial", "deal_reference": cf.DealReference},
		Extra:            map[string]any{},
	}
}

// closeDeal closes one deal whole and answers the order that asked for it.
func (c *Client) closeDeal(index int, p positionEntry, o ex.CreateOrderParams, results []acct.CreateOrderResult) {
	var ref dealReferenceResponse
	if _, err := c.call("DELETE", "/api/v1/positions/"+url.PathEscape(p.Position.DealID), nil, nil, &ref); err != nil {
		if NotFound(err) {
			// gone already (its stop or take level fired): nothing left to close
			ref = dealReferenceResponse{}
		} else {
			fail(results, index, err)
			return
		}
	}

	components := map[string]string{"close": "whole", "position_deal_id": p.Position.DealID}

	var cf *confirm
	if ref.DealReference != "" {
		var err error
		if cf, err = accepted(c.confirm(ref.DealReference)); err != nil {
			fail(results, index, err)
			return
		}

		components["deal_reference"] = cf.DealReference
		components["profit"] = numPtr(cf.Profit)
		components["profit_currency"] = cf.ProfitCurrency
	}

	results[index].Success = true
	results[index].Order = &acct.Order{
		OrderID:          p.Position.DealID,
		ClientOrderID:    o.ClientOrderID,
		Symbol:           o.Market.Symbol,
		Side:             o.Side,
		Type:             acct.OrderTypeMarket,
		Status:           acct.OrderStatusFilled,
		Quantity:         num(p.Position.Size),
		ExecutedQuantity: num(p.Position.Size),
		ReduceOnly:       true,
		CreatedAt:        fetchedAt(),
		Components:       components,
		Extra:            map[string]any{},
	}

	results[index].Order.AveragePrice = numPtr(p.Market.Bid)
	if cf != nil {
		if price := positivePrice(cf.Level); price != "" {
			results[index].Order.AveragePrice = price
		}
	}
}

// attachLevel makes a standalone reduce-only stop/take leg a level of the
// open position it protects. The venue resets every level a PUT leaves out,
// so the other level and the stop flags are re-sent.
func (c *Client) attachLevel(plan orderPlan, orders []ex.CreateOrderParams, results []acct.CreateOrderResult) {
	index, level := plan.stop, "stop"
	if index < 0 {
		index, level = plan.take, "take"
	}

	o := orders[index]

	price, err := legLevel(o)
	if err != nil {
		fail(results, index, err)
		return
	}

	p, err := c.positionToProtect(o)
	if err != nil {
		fail(results, index, err)
		return
	}

	req := positionAmend(p.Position)
	if level == "stop" {
		req.StopLevel = price
	} else {
		req.ProfitLevel = price
	}

	cf, err := c.amendPosition(p.Position.DealID, req)
	if err != nil {
		fail(results, index, err)
		return
	}

	if v := cf.StopLevel; level == "stop" && v != nil {
		price = v
	}

	if v := cf.ProfitLevel; level == "take" && v != nil {
		price = v
	}

	results[index].Success = true
	results[index].Order = orderOf(legSource{ownerDealID: p.Position.DealID, epic: o.Market.Symbol, side: o.Side, size: p.Position.Size, guaranteed: cf.GuaranteedStop, created: fetchedAt()}.leg(level, *price), o)
}

// positionToProtect is the open position a standalone protection leg
// belongs to: the one running opposite to the leg's side on its market.
func (c *Client) positionToProtect(o ex.CreateOrderParams) (*positionEntry, error) {
	positions, err := c.Positions()
	if err != nil {
		return nil, err
	}

	want := directionOf(o.Side.Invert())

	matches := make([]positionEntry, 0, 1)
	for _, p := range positions {
		if !strings.EqualFold(p.Position.Direction, want) || !strings.EqualFold(p.Market.Epic, o.Market.Symbol) {
			continue
		}

		switch strings.ToLower(strings.TrimSpace(o.PositionSide)) {
		case "long":
			if want != directionBuy {
				continue
			}
		case "short":
			if want != directionSell {
				continue
			}
		}

		matches = append(matches, p)
	}

	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("no open %s position on %s to attach the protection to", longShort(want), o.Market.Symbol)
	case 1:
		return &matches[0], nil
	}

	return nil, fmt.Errorf("%d open %s positions on %s: attach protection with the entry order, or name positionSide", len(matches), longShort(want), o.Market.Symbol)
}

// cancelFailedGroups undoes the entries of every group in which an order
// failed (cancelGroupOnFailure): a position is closed, a pending order
// deleted. With attached legs a group is one venue call — an entry whose
// level was refused was never placed — so this only reaches groups that
// carry several entries.
func (c *Client) cancelFailedGroups(orders []ex.CreateOrderParams, results []acct.CreateOrderResult) {
	failedGroups := make(map[string]bool)
	for i, r := range results {
		if !r.Success {
			failedGroups[orders[i].GroupID] = true
		}
	}

	for i, r := range results {
		group := orders[i].GroupID
		if group == "" || !r.Success || r.Order == nil || !failedGroups[group] {
			continue
		}

		var err error
		if r.Order.Status == acct.OrderStatusFilled {
			err = c.deletePosition(r.Order.OrderID)
		} else {
			err = c.deleteWorkingOrder(r.Order.OrderID)
		}

		if err != nil && !NotFound(err) {
			fail(results, i, fmt.Errorf("another order of the group failed and undoing this one failed too: %w", err))
			continue
		}

		results[i].Success = false
		results[i].Order = nil
		results[i].Error = "cancelled: another order of the group failed (cancelGroupOnFailure)"
	}
}

// ── amend / delete primitives ────────────────────────────────────────────────

// positionAmend is the PUT body that keeps a position's protection as it is.
func positionAmend(p position) positionRequest {
	return positionRequest{
		GuaranteedStop: p.GuaranteedStop,
		TrailingStop:   p.TrailingStop != nil && *p.TrailingStop,
		StopLevel:      p.StopLevel,
		ProfitLevel:    p.ProfitLevel,
	}
}

// workingOrderAmend is the PUT body that keeps a pending order as it is.
func workingOrderAmend(w workingOrder) workingOrderRequest {
	req := workingOrderRequest{Level: w.OrderLevel, StopLevel: w.StopLevel, ProfitLevel: w.ProfitLevel}

	if w.GoodTillDateUTC != nil {
		if t := parseAPITime(*w.GoodTillDateUTC); !t.IsZero() {
			req.GoodTillDate = t.Format(apiTimeFormat)
		}
	}

	return req
}

func (c *Client) amendPosition(dealID string, req positionRequest) (*confirm, error) {
	var ref dealReferenceResponse
	if _, err := c.call("PUT", "/api/v1/positions/"+url.PathEscape(dealID), nil, req, &ref); err != nil {
		return nil, err
	}

	return accepted(c.confirm(ref.DealReference))
}

func (c *Client) amendWorkingOrder(dealID string, req workingOrderRequest) (*confirm, error) {
	var ref dealReferenceResponse
	if _, err := c.call("PUT", "/api/v1/workingorders/"+url.PathEscape(dealID), nil, req, &ref); err != nil {
		return nil, err
	}

	return accepted(c.confirm(ref.DealReference))
}

// deletePosition closes a position whole.
func (c *Client) deletePosition(dealID string) error {
	var ref dealReferenceResponse
	if _, err := c.call("DELETE", "/api/v1/positions/"+url.PathEscape(dealID), nil, nil, &ref); err != nil {
		return err
	}

	_, err := accepted(c.confirm(ref.DealReference))
	return err
}

// deleteWorkingOrder cancels a pending order.
func (c *Client) deleteWorkingOrder(dealID string) error {
	var ref dealReferenceResponse
	if _, err := c.call("DELETE", "/api/v1/workingorders/"+url.PathEscape(dealID), nil, nil, &ref); err != nil {
		return err
	}

	_, err := accepted(c.confirm(ref.DealReference))
	return err
}

// ── cancelOrders ─────────────────────────────────────────────────────────────

// CancelOrders cancels by id or, without ids, every pending order of the
// market.
//
// A plain id is a pending order's deal (DELETE /workingorders/{deal}). A
// synthetic leg id (protectionLegID) clears that level of its position or
// pending order through the same PUT that moves it. A deal that is already
// gone counts as cancelled: its level fired, or it filled.
func (c *Client) CancelOrders(params ex.CancelOrdersParams) (*acct.CancelOrdersResponse, error) {
	results := make([]acct.CancelOrderResult, 0, len(params.IDs))

	if len(params.IDs) == 0 {
		cancelled, err := c.cancelAllWorkingOrders(params.Market.Symbol)
		result := acct.CancelOrderResult{Index: 0, Success: err == nil, Extra: map[string]any{"cancelled": cancelled}}

		if err != nil {
			result.Error = err.Error()
		}

		results = append(results, result)

		return &acct.CancelOrdersResponse{SubmittedAt: fetchedAt(), Results: results}, nil
	}

	for i, id := range params.IDs {
		result := acct.CancelOrderResult{Index: i, OrderID: id, Extra: map[string]any{}}
		results = append(results, result)

		if err := c.cancelOne(id, &results[i]); err != nil {
			results[i].Error = err.Error()
			continue
		}

		results[i].Success = true
	}

	return &acct.CancelOrdersResponse{SubmittedAt: fetchedAt(), Results: results}, nil
}

// cancelAllWorkingOrders deletes every pending order on a market.
func (c *Client) cancelAllWorkingOrders(symbol string) ([]string, error) {
	entries, err := c.WorkingOrders()
	if err != nil {
		return nil, err
	}

	cancelled := make([]string, 0)
	var firstErr error

	for _, e := range entries {
		if !strings.EqualFold(e.WorkingOrderData.Epic, symbol) {
			continue
		}

		if err := c.deleteWorkingOrder(e.WorkingOrderData.DealID); err != nil && !NotFound(err) {
			if firstErr == nil {
				firstErr = err
			}

			continue
		}

		cancelled = append(cancelled, e.WorkingOrderData.DealID)
	}

	return cancelled, firstErr
}

// cancelOne cancels one id; nil when the order is gone (either way).
func (c *Client) cancelOne(id string, result *acct.CancelOrderResult) error {
	dealID, level, pending, synthetic := parseDealID(strings.TrimSpace(id))
	if dealID == "" {
		return errors.New("order id is required")
	}

	if !synthetic {
		if err := c.deleteWorkingOrder(dealID); err != nil && !NotFound(err) {
			return err
		}

		result.OrderID = dealID
		return nil
	}

	if err := c.setLevel(dealID, level, pending, nil); err != nil {
		if NotFound(err) {
			result.Extra["already_gone"] = true
			return nil
		}

		return err
	}

	result.OrderID = id
	return nil
}

// setLevel moves (price set) or clears (nil) one attached level of a
// position or pending order, re-sending everything else the PUT would reset.
func (c *Client) setLevel(dealID, level string, pending bool, price *float64) error {
	if pending {
		entry, err := c.findWorkingOrder(dealID)
		if err != nil {
			return err
		}

		req := workingOrderAmend(entry.WorkingOrderData)
		if level == "stop" {
			req.StopLevel = price
		} else {
			req.ProfitLevel = price
		}

		_, err = c.amendWorkingOrder(dealID, req)
		return err
	}

	entry, err := c.Position(dealID)
	if err != nil {
		return err
	}

	req := positionAmend(entry.Position)
	if level == "stop" {
		req.StopLevel = price
	} else {
		req.ProfitLevel = price
	}

	_, err = c.amendPosition(dealID, req)
	return err
}

// ── modifyOrders ─────────────────────────────────────────────────────────────

// ModifyOrders moves orders: the level of a pending one, the trigger of an
// attached stop/take leg. A size change is refused — the venue cannot
// amend size.
func (c *Client) ModifyOrders(params ex.ModifyOrdersParams) (*acct.ModifyOrdersResponse, error) {
	results := make([]acct.ModifyOrderResult, len(params.Orders))

	for i, mod := range params.Orders {
		results[i] = acct.ModifyOrderResult{Index: i, OrderID: mod.OrderID}

		if err := c.modifyOne(mod, &results[i]); err != nil {
			results[i].Error = err.Error()
			continue
		}

		results[i].Success = true
	}

	return &acct.ModifyOrdersResponse{SubmittedAt: fetchedAt(), Results: results}, nil
}

// modifyOne moves one order and fills result with its new state.
func (c *Client) modifyOne(mod ex.ModifyOrderParams, result *acct.ModifyOrderResult) error {
	if strings.TrimSpace(mod.Quantity) != "" {
		return errors.New("Capital.com cannot amend an order's size; cancel and replace it")
	}

	id := strings.TrimSpace(mod.OrderID)
	dealID, level, pending, synthetic := parseDealID(id)

	if synthetic {
		price, err := parseFloat(firstNonEmpty(mod.TriggerPrice, mod.Price))
		if err != nil {
			return err
		}

		if err := c.setLevel(dealID, level, pending, &price); err != nil {
			return err
		}

		result.Order = &acct.Order{OrderID: id, Type: acct.OrderTypeStopMarket, TriggerPrice: num(price), Status: acct.OrderStatusNew, ReduceOnly: true}
		if level == "take" {
			result.Order.Type = acct.OrderTypeTakeProfitMarket
		}

		return nil
	}

	entry, err := c.findWorkingOrder(dealID)
	if err != nil {
		return err
	}

	w := entry.WorkingOrderData

	price := mod.Price
	if w.OrderType == orderTypeStop || price == "" {
		price = firstNonEmpty(mod.TriggerPrice, mod.Price)
	}

	level2, err := parseFloat(price)
	if err != nil {
		return err
	}

	req := workingOrderAmend(w)
	req.Level = level2

	cf, err := c.amendWorkingOrder(dealID, req)
	if err != nil {
		return err
	}

	order, _ := normalizeWorkingOrder(*entry)
	order.OrderID = dealID
	if reported := positivePrice(cf.Level); reported != "" {
		if w.OrderType == orderTypeLimit {
			order.Price = reported
		} else {
			order.TriggerPrice = reported
		}
	}

	result.Order = &order
	return nil
}
