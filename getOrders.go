package main

import (
	"time"

	"github.com/plusev-terminal/go-plugin-common/v2/plugin"
)

// handleGetOrders returns every pending order plus the stop/take levels
// attached to open positions and pending entries (the cfd scope). The venue
// only holds open orders, so OpenOnly makes no difference.
func (p *CapitalComPlugin) handleGetOrders(params map[string]any) plugin.Response {
	if p.client == nil {
		return plugin.ErrorResponseMsg("client not initialized")
	}

	orders, err := p.client.NormalizedOrders()
	if err != nil {
		log.ErrorWithData("handleGetOrders error", map[string]any{"error": err.Error()})
		return plugin.ErrorResponse(err)
	}

	return plugin.SuccessResponse(orders, time.Second*3)
}
