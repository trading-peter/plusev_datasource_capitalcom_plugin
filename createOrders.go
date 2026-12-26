package main

import (
	ex "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange"
	"github.com/plusev-terminal/go-plugin-common/v2/plugin"
)

// handleCreateOrders places orders. Orders sharing a GroupID form a bracket:
// the entry carries the group's reduce-only stop/take legs as attached
// levels (see capitalcom.PlanOrders).
func (p *CapitalComPlugin) handleCreateOrders(params map[string]any) plugin.Response {
	if p.client == nil {
		return plugin.ErrorResponseMsg("client not initialized")
	}

	parsed := ex.CreateOrdersParamsFromMap(params)
	if err := parsed.Validate(); err != nil {
		return plugin.ErrorResponse(err)
	}

	resp, err := p.client.CreateOrders(parsed)
	if err != nil {
		log.ErrorWithData("handleCreateOrders error", map[string]any{"error": err.Error()})
		return plugin.ErrorResponse(err)
	}

	return plugin.SuccessResponse(resp)
}
