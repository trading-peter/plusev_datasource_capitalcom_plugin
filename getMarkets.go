package main

import (
	"time"

	ex "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange"
	"github.com/plusev-terminal/go-plugin-common/v2/plugin"
)

// handleGetMarkets lists the venue's markets in the configured scope. The
// list costs a 3.5 MB download plus one details call per 50 markets, so it
// is cached for 12 hours like the other exchange plugins.
//
// A host that sends paged gets the list one page per call ({items, next},
// see Client.MarketsPage) and caches the assembled list itself; a host
// without it gets the whole list in one call.
func (p *CapitalComPlugin) handleGetMarkets(params map[string]any) plugin.Response {
	if p.client == nil {
		return plugin.ErrorResponseMsg("client not initialized")
	}

	if paged, _ := params["paged"].(bool); paged {
		cursor, _ := params["cursor"].(string)

		markets, next, err := p.client.MarketsPage(cursor)
		if err != nil {
			log.ErrorWithData("handleGetMarkets page error", map[string]any{"error": err.Error()})
			return plugin.ErrorResponse(err)
		}

		return plugin.SuccessResponse(map[string]any{"items": markets, "next": next}, time.Hour*12)
	}

	markets, err := p.client.GetMarkets()
	if err != nil {
		log.ErrorWithData("handleGetMarkets error", map[string]any{"error": err.Error()})
		return plugin.ErrorResponse(err)
	}

	return plugin.SuccessResponse(markets, time.Hour*12)
}

// handleGetMarket returns one market with its current dealing rules.
func (p *CapitalComPlugin) handleGetMarket(params map[string]any) plugin.Response {
	if p.client == nil {
		return plugin.ErrorResponseMsg("client not initialized")
	}

	getParams := ex.GetMarketParamsFromMap(params)
	if err := getParams.Validate(); err != nil {
		return plugin.ErrorResponse(err)
	}

	market, err := p.client.GetMarket(getParams.Symbol)
	if err != nil {
		log.ErrorWithData("handleGetMarket error", map[string]any{"error": err.Error(), "symbol": getParams.Symbol})
		return plugin.ErrorResponse(err)
	}

	if getParams.AssetType != "" && getParams.AssetType != market.AssetType {
		return plugin.ErrorResponseMsg("market " + getParams.Symbol + " is a " + string(market.AssetType) + " market on Capital.com, not " + string(getParams.AssetType))
	}

	return plugin.SuccessResponse(market, time.Minute*5)
}
