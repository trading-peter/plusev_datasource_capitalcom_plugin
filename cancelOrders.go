package main

import (
	ex "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange"
	"github.com/plusev-terminal/go-plugin-common/v2/plugin"
)

// handleCancelOrders cancels orders by id, or — without ids — every pending
// order of the market. Ids may be pending-order deals or the synthetic ids
// of attached stop/take levels.
func (p *CapitalComPlugin) handleCancelOrders(params map[string]any) plugin.Response {
	if p.client == nil {
		return plugin.ErrorResponseMsg("client not initialized")
	}

	parsed := ex.CancelOrdersParamsFromMap(params)
	if err := parsed.Validate(); err != nil {
		return plugin.ErrorResponse(err)
	}

	resp, err := p.client.CancelOrders(parsed)
	if err != nil {
		log.ErrorWithData("handleCancelOrders error", map[string]any{"error": err.Error()})
		return plugin.ErrorResponse(err)
	}

	return plugin.SuccessResponse(resp)
}
