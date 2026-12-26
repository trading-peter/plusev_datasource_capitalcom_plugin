package main

import (
	"time"

	"github.com/plusev-terminal/go-plugin-common/v2/plugin"
)

// handleGetPositions returns every open position (the cfd scope).
func (p *CapitalComPlugin) handleGetPositions(params map[string]any) plugin.Response {
	if p.client == nil {
		return plugin.ErrorResponseMsg("client not initialized")
	}

	positions, err := p.client.NormalizedPositions()
	if err != nil {
		log.ErrorWithData("handleGetPositions error", map[string]any{"error": err.Error()})
		return plugin.ErrorResponse(err)
	}

	return plugin.SuccessResponse(positions, time.Second*3)
}
