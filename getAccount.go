package main

import (
	"time"

	"github.com/plusev-terminal/go-plugin-common/v2/plugin"
)

// handleGetAccount returns the account: one synthetic-custody CFD margin
// account with its balances in the cfd scope.
func (p *CapitalComPlugin) handleGetAccount(params map[string]any) plugin.Response {
	if p.client == nil {
		return plugin.ErrorResponseMsg("client not initialized")
	}

	account, err := p.client.Account()
	if err != nil {
		return plugin.ErrorResponse(err)
	}

	return plugin.SuccessResponse(account, time.Second*5)
}

// handleGetBalances returns the balance snapshot.
func (p *CapitalComPlugin) handleGetBalances(params map[string]any) plugin.Response {
	if p.client == nil {
		return plugin.ErrorResponseMsg("client not initialized")
	}

	balances, err := p.client.Balances()
	if err != nil {
		return plugin.ErrorResponse(err)
	}

	return plugin.SuccessResponse(balances, time.Second*3)
}
