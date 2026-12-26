package capitalcom

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	acct "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange/account"
)

// Venue directions.
const (
	directionBuy  = "BUY"
	directionSell = "SELL"
)

// sideOf maps a venue direction onto the contract's side.
func sideOf(direction string) acct.OrderSide {
	switch strings.ToUpper(strings.TrimSpace(direction)) {
	case directionBuy:
		return acct.OrderSideBuy
	case directionSell:
		return acct.OrderSideSell
	}

	return acct.OrderSideUnknown
}

// directionOf maps the contract's side onto a venue direction; the empty
// side is refused by the contract's validation before it gets here.
func directionOf(side acct.OrderSide) string {
	if side == acct.OrderSideSell {
		return directionSell
	}

	return directionBuy
}

// longShort is the position-side word the contract uses.
func longShort(direction string) string {
	switch sideOf(direction) {
	case acct.OrderSideBuy:
		return "long"
	case acct.OrderSideSell:
		return "short"
	}

	return ""
}

// Positions reads every open position (the endpoint is unpaginated).
func (c *Client) Positions() ([]positionEntry, error) {
	var out positionsResponse
	if _, err := c.call("GET", "/api/v1/positions", nil, nil, &out); err != nil {
		return nil, fmt.Errorf("failed to fetch positions: %w", err)
	}

	return out.Positions, nil
}

// Position reads one position by deal id.
func (c *Client) Position(dealID string) (*positionEntry, error) {
	var out positionEntry
	if _, err := c.call("GET", "/api/v1/positions/"+url.PathEscape(dealID), nil, nil, &out); err != nil {
		return nil, err
	}

	return &out, nil
}

// NormalizedPositions is the getPositions answer: every open position in
// the cfd scope. The venue's deal id rides along in Components because the
// contract's Position has no id field — a consumer closes by market with a
// reduce-only order and this plugin resolves the deal.
func (c *Client) NormalizedPositions() (*acct.PositionsResponse, error) {
	entries, err := c.Positions()
	if err != nil {
		return nil, err
	}

	positions := make([]acct.Position, 0, len(entries))
	for _, e := range entries {
		if p, ok := normalizePosition(e); ok {
			positions = append(positions, p)
		}
	}

	resp := &acct.PositionsResponse{
		FetchedAt: fetchedAt(),
		Scopes:    map[acct.ScopeType]acct.PositionScope{},
		Extra:     map[string]any{},
	}

	if len(entries) > 0 {
		resp.Scopes[acct.ScopeCFD] = acct.PositionScope{ScopeID: c.session.accountID, Positions: positions, Extra: map[string]any{}}
	}

	return resp, nil
}

// normalizePosition maps one venue position onto the contract's shape; ok
// is false for a row without an epic or a deal.
func normalizePosition(e positionEntry) (acct.Position, bool) {
	p := e.Position
	if p.DealID == "" || e.Market.Epic == "" {
		return acct.Position{}, false
	}

	mark := e.Market.Bid
	if sideOf(p.Direction) == acct.OrderSideSell {
		mark = e.Market.Offer
	}

	components := map[string]string{
		"deal_id":        p.DealID,
		"deal_reference": p.DealReference,
		"contract_size":  num(p.ContractSize),
		"currency":       p.Currency,
		"market_modes":   strings.Join(e.Market.MarketModes, "+"),
		"market_status":  e.Market.MarketStatus,
		"opened_at":      p.CreatedDateUTC,
	}

	if p.StopLevel != nil {
		components["stop_level"] = num(*p.StopLevel)
	}

	if p.ProfitLevel != nil {
		components["profit_level"] = num(*p.ProfitLevel)
	}

	if p.StopDistance != nil {
		components["stop_distance"] = num(*p.StopDistance)
	}

	if p.ProfitDistance != nil {
		components["profit_distance"] = num(*p.ProfitDistance)
	}

	if p.TrailingStop != nil {
		components["trailing_stop"] = fmt.Sprintf("%t", *p.TrailingStop)
	}

	components["guaranteed_stop"] = fmt.Sprintf("%t", p.GuaranteedStop)

	return acct.Position{
		Symbol:        e.Market.Epic,
		Side:          longShort(p.Direction),
		Quantity:      num(p.Size),
		EntryPrice:    num(p.Level),
		MarkPrice:     numPtr(mark),
		UnrealizedPnL: numPtr(p.UPL),
		Leverage:      p.Leverage,
		IsIsolated:    false,
		Components:    components,
		Extra:         map[string]any{},
	}, true
}

// parseAPITime reads a venue timestamp (UTC, no zone).
func parseAPITime(s string) time.Time {
	t, err := time.Parse(apiTimeMillisFormat, strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}

	return t
}
