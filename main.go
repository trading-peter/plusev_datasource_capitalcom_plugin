package main

import (
	"fmt"
	"time"

	ex "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange"
	acct "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange/account"
	"github.com/plusev-terminal/go-plugin-common/v2/logging"
	m "github.com/plusev-terminal/go-plugin-common/v2/meta"
	"github.com/plusev-terminal/go-plugin-common/v2/plugin"
	"github.com/plusev-terminal/go-plugin-common/v2/requester"
	tt "github.com/plusev-terminal/go-plugin-common/v2/trading"
	"github.com/trading-peter/plusev_datasource_capitalcom_plugin/capitalcom"
)

// ============================================================================
// Main - Register the plugin
// ============================================================================

func init() {
	p := &CapitalComPlugin{}

	plugin.RegisterPlugin(p)

	plugin.RegisterStreamHandler(&streamHandlerWrapper{p: p})
}

var log = logging.NewLogger("capitalcom-datasource")

func main() {
	// Required for WASM, but can be empty
}

// ============================================================================
// Plugin Implementation
// ============================================================================

// CapitalComPlugin implements the DataSourcePlugin interface
type CapitalComPlugin struct {
	config *plugin.ConfigStore
	client *capitalcom.Client
}

// GetMeta returns the plugin metadata
func (p *CapitalComPlugin) GetMeta() m.Meta {
	limits := capitalComAPILimits()

	return m.Meta{
		PluginID:    "capitalcom-datasource",
		Name:        "Capital.com",
		AppID:       "datasrc",
		Category:    "cex",
		Description: "Capital.com CFD data source — cryptocurrency CFDs: candles, live stream, account, positions and orders",
		Author:      "trading_peter",
		Version:     "v1.0.2",
		Repository:  "https://github.com/trading-peter/plusev_datasource_capitalcom_plugin",
		Tags:        []string{"capital.com", "cfd", "crypto", "trading"},
		Contacts: []m.AuthorContact{
			{
				Kind:  "x.com",
				Value: "https://x.com/trading_peter",
			},
		},
		Resources: m.ResourceAccess{
			AllowedNetworkTargets: []m.NetworkTargetRule{
				{Pattern: "https://api-capital.backend-capital.com/*", Limits: limits, TradingReserve: &tradingReserve},
				{Pattern: "https://demo-api-capital.backend-capital.com/*", Limits: capitalComAPILimits(), TradingReserve: &tradingReserve},
				{Pattern: "wss://api-streaming-capital.backend-capital.com/*"},
			},
		},
		Features: []string{},
	}
}

// tradingReserve keeps 30% of each API host's budget for order commands,
// which share the host with data pulls (positions, orders, candles).
var tradingReserve = 0.3

// capitalComAPILimits declares Capital.com's documented budgets
// (https://open-api.capital.com/, FAQ "Do you have any limitations on our
// API?", read 2026-12-25). All of them are per user, i.e. per credential.
func capitalComAPILimits() []m.RateLimitRule {
	return []m.RateLimitRule{
		// POST /session: 1 per second and 20 per 5 minutes per API key.
		m.NewRateLimitRule("session", 1, time.Second).WithLabel("Logins (per API key)").PerCredential().ForPaths("/api/v1/session").ForMethods("POST"),
		m.NewRateLimitRule("session-5m", 20, 5*time.Minute).WithLabel("Logins per 5 min (per API key)").PerCredential().ForPaths("/api/v1/session").ForMethods("POST"),

		// Every endpoint: 10 requests per second per user. Requests carry
		// their endpoint as the rate key (endpointKey in the client), so
		// /prices/BTCUSD and /prices/ETHUSD share the /prices budget like
		// they do on the venue's side.
		m.NewRateLimitRule("endpoint", 10, time.Second).WithLabel("Requests per endpoint").PerCredential().PerKey(),

		// POST /positions and POST /workingorders: 1,000 per hour each.
		m.NewRateLimitRule("orders-hour", 1000, time.Hour).WithLabel("Orders per hour").PerCredential().ForPaths("/api/v1/positions", "/api/v1/workingorders").ForMethods("POST"),
	}
}

// GetRateLimits intentionally returns an empty slice: the budgets are
// declared as manifest limits on the network targets (capitalComAPILimits),
// and the empty array opts out of the legacy per-command limiter so the two
// layers don't double-throttle.
func (p *CapitalComPlugin) GetRateLimits() []plugin.RateLimit {
	return []plugin.RateLimit{}
}

// GetOrderCapabilities declares the order features the create path really
// implements — keep in sync with capitalcom.PlanOrders; the host rejects any
// order feature not declared here.
//
//   - AssetTypes are what GetMarkets publishes: every market is a CFD; one
//     without expiry is a perpetual, a dated one a future.
//   - A triggered order fills at market (CFDs have no order book), so
//     stop-limit and trailing stops do not exist; neither do post-only,
//     IOC/FOK, a trigger price source or a client order id.
//   - ReduceOnly is honoured through the venue's position protection: a
//     reduce-only stop/take leg becomes an attached level of the entry's
//     position (it can only ever close it), a reduce-only market order
//     closes the position. A reduce-only LIMIT is not offered.
//   - GTD applies to pending orders (goodTillDate).
func (p *CapitalComPlugin) GetOrderCapabilities() ex.OrderCapabilities {
	return ex.OrderCapabilities{
		AssetTypes: []tt.AssetType{
			tt.AssetTypePerpetual,
			tt.AssetTypeFutures,
		},
		OrderTypes: []acct.OrderType{
			acct.OrderTypeLimit,
			acct.OrderTypeMarket,
			acct.OrderTypeStop,
			acct.OrderTypeStopMarket,
			acct.OrderTypeTakeProfit,
			acct.OrderTypeTakeProfitMarket,
		},
		TimeInForce: []acct.TimeInForce{
			acct.TimeInForceGTC,
			acct.TimeInForceGTD,
		},
		ReduceOnly:           true,
		CancelGroupOnFailure: true,
	}
}

// The host reads the declaration through the plugin.OrderCapabilityProvider
// export; keep the wiring compiling.
var _ plugin.OrderCapabilityProvider = (*CapitalComPlugin)(nil)

// GetConfigFields returns the configuration fields needed by this plugin
func (p *CapitalComPlugin) GetConfigFields() []plugin.ConfigField {
	if p.client == nil {
		p.client = capitalcom.NewClient(requester.NewRequester(), capitalcom.Options{})
	}

	return p.client.GetConfigFields()
}

// OnInit is called when the plugin is initialized with user configuration.
// It only stores the configuration: the session login happens lazily, on
// the first request that needs it (a login costs budget and may fail on a
// saved-but-unused connection).
func (p *CapitalComPlugin) OnInit(config *plugin.ConfigStore) error {
	p.config = config

	client := capitalcom.NewClient(requester.NewRequester(), capitalcom.Options{
		Environment: capitalcom.ParseEnvironment(config.GetString("environment")),
		MarketScope: capitalcom.ParseMarketScope(config.GetString("marketScope")),
		PriceSide:   capitalcom.ParsePriceSide(config.GetString("priceSide")),
	})

	client.SetCredentials(capitalcom.Credentials{
		Identifier:  config.GetString("identifier"),
		APIKey:      config.GetString("apiKey"),
		APIPassword: config.GetString("apiPassword"),
	})

	p.client = client

	log.InfoWithData("capital.com client configured", map[string]any{
		"environment": string(client.Environment()),
		"marketScope": string(client.MarketScope()),
		"priceSide":   string(client.PriceSide()),
	})

	return nil
}

// OnShutdown is called when the plugin is being shut down
func (p *CapitalComPlugin) OnShutdown() error {
	if p.client != nil {
		p.client.Logout()
	}

	return nil
}

// RegisterCommands registers all command handlers
func (p *CapitalComPlugin) RegisterCommands(router *plugin.CommandRouter) {
	router.Register(ex.CMD_GET_MARKETS, p.handleGetMarkets)
	router.Register(ex.CMD_GET_MARKET, p.handleGetMarket)
	router.Register(ex.CMD_GET_TIMEFRAMES, p.handleGetTimeframes)
	router.Register(ex.CMD_OHLCV_STREAM, p.handleOHLCVStream)
	router.Register(ex.CMD_GET_OHLCV, p.handleGetOHLCV)
	router.Register(ex.CMD_GET_ACCOUNT, p.handleGetAccount)
	router.Register(ex.CMD_GET_BALANCES, p.handleGetBalances)
	router.Register(ex.CMD_GET_POSITIONS, p.handleGetPositions)
	router.Register(ex.CMD_GET_ORDERS, p.handleGetOrders)
	router.Register(ex.CMD_CREATE_ORDERS, p.handleCreateOrders)
	router.Register(ex.CMD_MODIFY_ORDERS, p.handleModifyOrders)
	router.Register(ex.CMD_CANCEL_ORDERS, p.handleCancelOrders)
	router.Register("getRecentOHLCV", p.handleGetRecentOHLCV)
}

// ============================================================================
// Stream Handler Wrapper
// ============================================================================

type streamHandlerWrapper struct {
	p *CapitalComPlugin
}

func (w *streamHandlerWrapper) HandleStreamMessage(req plugin.StreamMessageRequest) (plugin.StreamMessageResponse, error) {
	if w.p.client == nil {
		log.ErrorWithData("streamHandlerWrapper.HandleStreamMessage: client not initialized", map[string]any{})
		return plugin.StreamMessageResponse{Success: false, Action: "ignore"}, fmt.Errorf("client not initialized")
	}

	response, err := w.p.client.HandleStreamMessage(req)

	if err != nil {
		log.ErrorWithData("streamHandlerWrapper.HandleStreamMessage client response", map[string]any{
			"response": response,
			"error":    err,
		})
	}

	return response, err
}

func (w *streamHandlerWrapper) HandleConnectionEvent(event plugin.StreamConnectionEvent) (plugin.StreamConnectionResponse, error) {
	if w.p.client == nil {
		log.ErrorWithData("streamHandlerWrapper.HandleConnectionEvent: client not initialized", map[string]any{})
		return plugin.StreamConnectionResponse{Success: false, Action: "ignore"}, fmt.Errorf("client not initialized")
	}

	response, err := w.p.client.HandleConnectionEvent(event)

	if err != nil {
		log.ErrorWithData("streamHandlerWrapper.HandleConnectionEvent client response", map[string]any{
			"response": response,
			"error":    err,
		})
	}

	return response, err
}
