package capitalcom

import (
	"fmt"
	"strings"
	"time"

	acct "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange/account"
)

// exchangeName tags the normalized account.
const exchangeName = "capital.com"

// CurrentAccount reads the account the session is bound to (GET /accounts
// lists every financial account of the login; the session works on one).
func (c *Client) CurrentAccount() (*account, error) {
	var list accountsResponse
	if _, err := c.call("GET", "/api/v1/accounts", nil, nil, &list); err != nil {
		return nil, fmt.Errorf("failed to fetch accounts: %w", err)
	}

	return currentAccount(list.Accounts, c.session), nil
}

// currentAccount picks the session's account: the one the login named as
// current, else the preferred one, else the first.
func currentAccount(accounts []account, s *session) *account {
	if len(accounts) == 0 {
		return nil
	}

	if s != nil && s.accountID != "" {
		for i := range accounts {
			if accounts[i].AccountID == s.accountID {
				return &accounts[i]
			}
		}
	}

	for i := range accounts {
		if accounts[i].Preferred {
			return &accounts[i]
		}
	}

	return &accounts[0]
}

// fetchedAt is the snapshot time: the host clock, else the runtime's.
func fetchedAt() time.Time {
	if n := now(); !n.IsZero() {
		return n
	}

	return time.Now()
}

// balanceScope maps the account's money onto the contract's cfd scope —
// the single margin pool a CFD broker trades from.
func balanceScope(a *account) (acct.ScopeType, acct.BalanceScope) {
	scope := acct.BalanceScope{
		ScopeID:  a.AccountID,
		Balances: map[string]acct.AssetBalance{},
		State:    &acct.ScopeState{},
		Extra:    map[string]any{},
	}

	asset := strings.ToUpper(strings.TrimSpace(a.Currency))
	scope.Balances[asset] = acct.AssetBalance{
		Asset:            asset,
		Total:            num(a.Balance.Balance),
		AvailableToTrade: num(a.Balance.Available),
		Components: map[string]string{
			"deposit":     num(a.Balance.Deposit),
			"profit_loss": num(a.Balance.ProfitLoss),
			"margin_used": money(a.Balance.Balance - a.Balance.Available),
		},
	}

	scope.State.Equity = num(a.Balance.Balance)
	scope.State.AvailableMargin = num(a.Balance.Available)
	scope.State.UnrealizedPnL = num(a.Balance.ProfitLoss)
	scope.State.UsedMargin = money(a.Balance.Balance - a.Balance.Available)

	return acct.ScopeCFD, scope
}

// Account is the normalized getAccount answer: one synthetic-custody margin
// account with its cfd scope, plus the dealing mode the order path depends
// on (hedging on = positions close whole, by deal).
func (c *Client) Account() (*acct.Account, error) {
	a, err := c.CurrentAccount()
	if err != nil {
		return nil, err
	}

	if a == nil {
		return nil, fmt.Errorf("capital.com: the account holds no financial accounts")
	}

	scopeType, scope := balanceScope(a)

	hedging, err := c.HedgingMode()
	if err != nil {
		return nil, err
	}

	account := &acct.Account{
		Exchange:     exchangeName,
		AccountID:    a.AccountID,
		Type:         acct.AccountTypeMargin,
		Status:       strings.ToLower(strings.TrimSpace(a.Status)),
		BaseCurrency: a.Currency,
		CustodyModel: acct.CustodyModelSynthetic,
		IsCustodial:  false,
		Features:     []string{"cfd"},
		FetchedAt:    fetchedAt(),
		Scopes:       map[acct.ScopeType]acct.BalanceScope{scopeType: scope},
		Extra: map[string]any{
			"account_type":    a.AccountType,
			"account_name":    a.AccountName,
			"hedging_mode":    hedging,
			"trailing_stops":  c.session.trailingStops,
			"timezone_offset": c.session.timezone,
			"environment":     string(c.env),
		},
	}

	return account, nil
}

// Balances is the normalized getBalances answer.
func (c *Client) Balances() (*acct.BalancesResponse, error) {
	a, err := c.CurrentAccount()
	if err != nil {
		return nil, err
	}

	if a == nil {
		return nil, fmt.Errorf("capital.com: the account holds no financial accounts")
	}

	scopeType, scope := balanceScope(a)

	return &acct.BalancesResponse{
		FetchedAt: fetchedAt(),
		Scopes:    map[acct.ScopeType]acct.BalanceScope{scopeType: scope},
		Extra:     map[string]any{},
	}, nil
}
