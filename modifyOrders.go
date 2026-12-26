package main

import (
	ex "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange"
	"github.com/plusev-terminal/go-plugin-common/v2/plugin"
)

// handleModifyOrders moves orders in place: a pending order's level or an
// attached stop/take level's trigger.
func (p *CapitalComPlugin) handleModifyOrders(params map[string]any) plugin.Response {
	if p.client == nil {
		return plugin.ErrorResponseMsg("client not initialized")
	}

	parsed := ex.ModifyOrdersParamsFromMap(params)
	if err := parsed.Validate(); err != nil {
		return plugin.ErrorResponse(err)
	}

	resp, err := p.client.ModifyOrders(parsed)
	if err != nil {
		log.ErrorWithData("handleModifyOrders error", map[string]any{"error": err.Error()})
		return plugin.ErrorResponse(err)
	}

	return plugin.SuccessResponse(resp)
}
