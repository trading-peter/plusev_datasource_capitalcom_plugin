package main

import (
	"time"

	"github.com/plusev-terminal/go-plugin-common/v2/plugin"
)

// handleGetTimeframes returns the candle resolutions the venue serves — the
// charts picker renders exactly this list, and getOHLCV and ohlcvStream
// accept every entry of it.
func (p *CapitalComPlugin) handleGetTimeframes(params map[string]any) plugin.Response {
	if p.client == nil {
		return plugin.ErrorResponseMsg("client not initialized")
	}

	return plugin.SuccessResponse(p.client.GetTimeframes(), time.Hour*12)
}
