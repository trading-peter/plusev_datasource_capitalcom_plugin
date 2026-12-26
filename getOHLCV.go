package main

import (
	"time"

	ex "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange"
	"github.com/plusev-terminal/go-plugin-common/v2/plugin"
	tt "github.com/plusev-terminal/go-plugin-common/v2/trading"
)

// handleGetOHLCV returns historical candles, oldest first, the candle in
// progress last.
func (p *CapitalComPlugin) handleGetOHLCV(params map[string]any) plugin.Response {
	return p.candles(params, p.client.GetOHLCV)
}

// handleGetRecentOHLCV returns the newest N candles (no start/end).
func (p *CapitalComPlugin) handleGetRecentOHLCV(params map[string]any) plugin.Response {
	return p.candles(params, p.client.GetRecentOHLCV)
}

// candles runs a candle command and applies the caller's cache hint.
func (p *CapitalComPlugin) candles(params map[string]any, fetch func(ex.GetOHLCVParams) ([]tt.OHLCVRecord, error)) plugin.Response {
	if p.client == nil {
		return plugin.ErrorResponseMsg("client not initialized")
	}

	ohlcvParams := ex.GetOHLCVParamsFromMap(params)

	records, err := fetch(ohlcvParams)
	if err != nil {
		log.ErrorWithData("candles error", map[string]any{
			"error":     err.Error(),
			"symbol":    ohlcvParams.Market.Symbol,
			"timeframe": ohlcvParams.Timeframe,
		})
		return plugin.ErrorResponse(err)
	}

	if ohlcvParams.CacheForSeconds > 0 {
		return plugin.SuccessResponse(records, time.Duration(ohlcvParams.CacheForSeconds)*time.Second)
	}

	return plugin.SuccessResponse(records)
}
