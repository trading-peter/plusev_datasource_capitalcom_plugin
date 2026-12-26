package main

import (
	"strings"

	ex "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange"
	"github.com/plusev-terminal/go-plugin-common/v2/plugin"
	commonstream "github.com/plusev-terminal/go-plugin-common/v2/stream"
)

// handleOHLCVStream sets up the live candle stream of one market: one socket
// carrying the venue's OHLC subscription (closed bars) and its quote
// subscription (ticks that build the bar in progress).
//
// Keepalive is the transport ping only. The venue's application ping is
// answered with destination "ping" itself, which the host's auto-reply would
// answer again, forever — and the plugin sends the authenticated ping the
// session needs itself, riding on the quote traffic.
func (p *CapitalComPlugin) handleOHLCVStream(params map[string]any) plugin.Response {
	if p.client == nil {
		return plugin.ErrorResponseMsg("client not initialized")
	}

	streamParams := ex.OHLCVStreamParamsFromMap(params)

	streamReq := plugin.StreamSetupRequest{
		StreamID:   "capitalcom_ohlcv_" + streamParams.Market.Symbol + "_" + streamParams.Timeframe,
		StreamType: "ohlcv",
		Parameters: map[string]any{
			"streamContext": map[string]any{
				"symbol":    strings.TrimSpace(streamParams.Market.Symbol),
				"timeframe": streamParams.Timeframe,
				"assetType": string(streamParams.Market.AssetType),
			},
		},
	}

	setupResp, err := p.client.PrepareStream(streamReq)
	if err != nil {
		log.ErrorWithData("handleOHLCVStream PrepareStream failed", map[string]any{"error": err.Error()})
		return plugin.ErrorResponse(err)
	}

	if !setupResp.Success {
		return plugin.ErrorResponseMsg(setupResp.Error)
	}

	marker := commonstream.StreamMarker{
		Stream:          true,
		StreamID:        streamReq.StreamID,
		WebSocketURL:    setupResp.WebSocketURL,
		Headers:         setupResp.Headers,
		Subprotocol:     setupResp.Subprotocol,
		InitialMessages: setupResp.InitialMessages,
		StreamContext:   setupResp.StreamContext,
		Heartbeat: &commonstream.StreamHeartbeatSpec{
			// control-frame ping: the venue answers with a pong, which also
			// resets the host's read deadline on a quiet market
			Transport: &commonstream.TransportHeartbeatSpec{PingIntervalMs: 30000},
		},
	}

	if err := marker.Validate(); err != nil {
		return plugin.ErrorResponseMsg(err.Error())
	}

	return plugin.SuccessTypedResponse("StreamMarker", marker)
}
