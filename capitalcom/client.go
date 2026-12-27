package capitalcom

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/plusev-terminal/go-plugin-common/v2/logging"
	"github.com/plusev-terminal/go-plugin-common/v2/plugin"
	rt "github.com/plusev-terminal/go-plugin-common/v2/requester/types"
	"github.com/plusev-terminal/go-plugin-common/v2/wasmutils"
)

// Client talks to the Capital.com public API (v1) on behalf of one connection.
//
// Capital.com is a CFD broker, not an exchange: nothing is custodial, every
// market is a contract for difference against the venue, and the session
// model is a login (POST /session) whose CST / X-SECURITY-TOKEN headers ride
// on every later call. The session dies 10 minutes after the last REST call
// or streaming ping, so every request goes through call, which renews it.
type Client struct {
	name      string
	baseURL   string
	requester rt.RequestDoer
	log       *logging.Logger

	identifier    string // account login email (decrypted)
	apiKey        string // API key (decrypted)
	apiPassword   string // the API key's custom password (decrypted)
	env           Environment
	marketScope   MarketScope
	priceSide     PriceSide
	streamingHost string // from the session response; defaultStreamingHost before the first login

	session *session

	// hedging is the account's hedgingMode preference, read once per
	// session: with it on, opposite deals open new positions instead of
	// netting, which decides how a position is closed.
	hedging *bool

	streams map[string]*streamState
}

// Options configures a Client.
type Options struct {
	Environment Environment
	MarketScope MarketScope
	PriceSide   PriceSide
}

// NewClient creates a client; credentials arrive through SetCredentials.
func NewClient(req rt.RequestDoer, opts Options) *Client {
	if opts.Environment == "" {
		opts.Environment = EnvLive
	}

	if opts.MarketScope == "" {
		opts.MarketScope = ScopeCrypto
	}

	if opts.PriceSide == "" {
		opts.PriceSide = PriceBid
	}

	return &Client{
		name:          "Capital.com",
		baseURL:       opts.Environment.BaseURL(),
		requester:     req,
		log:           logging.NewLogger("capitalcom-datasource"),
		env:           opts.Environment,
		marketScope:   opts.MarketScope,
		priceSide:     opts.PriceSide,
		streamingHost: defaultStreamingHost,
		streams:       make(map[string]*streamState),
	}
}

// Environment is the Capital.com deployment a client talks to. A demo
// account has its own login and API key and only works against the demo
// host; market data and the streaming host are the same.
type Environment string

const (
	EnvLive Environment = "LIVE"
	EnvDemo Environment = "DEMO"
)

const (
	liveBaseURL = "https://api-capital.backend-capital.com"
	demoBaseURL = "https://demo-api-capital.backend-capital.com"

	// defaultStreamingHost is the documented live stream endpoint. The
	// session response repeats it as streamingHost; no demo stream is
	// documented, so demo sessions use the same host.
	defaultStreamingHost = "wss://api-streaming-capital.backend-capital.com"
)

// ParseEnvironment normalizes a raw config value; anything but DEMO is live.
func ParseEnvironment(raw string) Environment {
	if strings.EqualFold(strings.TrimSpace(raw), string(EnvDemo)) {
		return EnvDemo
	}

	return EnvLive
}

// BaseURL is the environment's REST host.
func (e Environment) BaseURL() string {
	if e == EnvDemo {
		return demoBaseURL
	}

	return liveBaseURL
}

// MarketScope selects which of the venue's ~8,000 markets getMarkets lists.
type MarketScope string

const (
	// ScopeCrypto lists CRYPTOCURRENCIES only (the default).
	ScopeCrypto MarketScope = "CRYPTO"
	// ScopeAll lists every instrument type (shares, currencies, indices…).
	ScopeAll MarketScope = "ALL"
)

// ParseMarketScope normalizes a raw config value; the default is crypto.
func ParseMarketScope(raw string) MarketScope {
	if strings.EqualFold(strings.TrimSpace(raw), string(ScopeAll)) {
		return ScopeAll
	}

	return ScopeCrypto
}

// inScope reports whether a market's instrumentType belongs to the scope.
func (s MarketScope) inScope(instrumentType string) bool {
	switch instrumentType {
	case "", "UNKNOWN":
		return false
	case "CRYPTOCURRENCIES":
		return true
	}

	return s == ScopeAll
}

// PriceSide selects which of a candle's bid/ask pair becomes the OHLC price.
type PriceSide string

const (
	PriceBid PriceSide = "bid"
	PriceAsk PriceSide = "ask"
)

// ParsePriceSide normalizes a raw config value; the default is bid.
func ParsePriceSide(raw string) PriceSide {
	if strings.EqualFold(strings.TrimSpace(raw), string(PriceAsk)) {
		return PriceAsk
	}

	return PriceBid
}

// pick returns the configured side of a bid/ask pair; nil when that side is
// absent.
func (c *Client) pick(p *priceSide) *float64 {
	if p == nil {
		return nil
	}

	if c.priceSide == PriceAsk {
		return p.Ask
	}

	return p.Bid
}

// Credentials are the three values a session login needs.
type Credentials struct {
	Identifier  string
	APIKey      string
	APIPassword string
}

// SetCredentials stores the connection's credentials (already decrypted).
func (c *Client) SetCredentials(creds Credentials) {
	c.identifier = strings.TrimSpace(creds.Identifier)
	c.apiKey = strings.TrimSpace(creds.APIKey)
	c.apiPassword = strings.TrimSpace(creds.APIPassword)

	if c.apiKey == "" || c.apiPassword == "" || c.identifier == "" {
		// incomplete credentials must never keep using a previous login
		c.session = nil
		c.hedging = nil
	}
}

// GetName returns the data source's name.
func (c *Client) GetName() string {
	return c.name
}

// Environment is the deployment the client talks to.
func (c *Client) Environment() Environment { return c.env }

// MarketScope is the configured market universe.
func (c *Client) MarketScope() MarketScope { return c.marketScope }

// PriceSide is the configured candle price side.
func (c *Client) PriceSide() PriceSide { return c.priceSide }

// Logout ends the REST session, if there is one.
func (c *Client) Logout() { c.logout() }

// GetConfigFields returns the connection form.
func (c *Client) GetConfigFields() []plugin.ConfigField {
	return []plugin.ConfigField{
		{
			Label:       "Login email",
			Name:        "identifier",
			Description: "The email address of your Capital.com account. The API creates its session with it.",
			Required:    true,
			Encrypt:     true,
			Mask:        true,
		},
		{
			Label:       "API key",
			Name:        "apiKey",
			Description: "Settings → API integrations → your API key.",
			Required:    true,
			Encrypt:     true,
			Mask:        true,
		},
		{
			Label:       "API key password",
			Name:        "apiPassword",
			Description: "The custom password you assigned to the API key — not your account password.",
			Required:    true,
			Encrypt:     true,
			Mask:        true,
		},
		{
			Label:         "Environment",
			Name:          "environment",
			Description:   "Live, or the demo account (demo API keys only work against the demo environment).",
			Required:      false,
			Type:          "select",
			DefaultOption: string(EnvLive),
			Options: []plugin.ConfigFieldSelectOption{
				{Value: string(EnvLive), Label: "Live"},
				{Value: string(EnvDemo), Label: "Demo"},
			},
		},
		{
			Label:         "Markets",
			Name:          "marketScope",
			Description:   "Which markets to list. Capital.com offers thousands of CFDs; cryptocurrencies only is the default.",
			Required:      false,
			Type:          "select",
			DefaultOption: string(ScopeCrypto),
			Options: []plugin.ConfigFieldSelectOption{
				{Value: string(ScopeCrypto), Label: "Cryptocurrencies only"},
				{Value: string(ScopeAll), Label: "All instrument types"},
			},
		},
		{
			Label:         "Candle price",
			Name:          "priceSide",
			Description:   "Capital.com quotes bid and ask. Which side the candles show.",
			Required:      false,
			Type:          "select",
			DefaultOption: string(PriceBid),
			Options: []plugin.ConfigFieldSelectOption{
				{Value: string(PriceBid), Label: "Bid"},
				{Value: string(PriceAsk), Label: "Ask"},
			},
		},
	}
}

// ── Time ─────────────────────────────────────────────────────────────────────

// now and sleep are package hooks so tests can drive them. The clock is the
// host's (wasmutils.Now — a WASM module has no reliable clock of its own).
// Sleeping is the runtime's time.Sleep: the host's sleep_ms function is not
// part of the datasrc recipe, and on wasip1 time.Sleep spins rather than
// blocks, so it is only used for the rare unsettled confirmation.
var (
	nowFn = func() time.Time {
		t, err := wasmutils.Now()
		if err != nil || t.IsZero() {
			return time.Time{}
		}

		return t
	}
	sleepFn = time.Sleep
)

func now() time.Time { return nowFn() }

// ── Errors ───────────────────────────────────────────────────────────────────

// APIError is a non-2xx answer. Code is the venue's errorCode verbatim; a
// few carry a bound after a colon (error.invalid.stoploss.maxvalue: 49896.55).
type APIError struct {
	Status int
	Code   string
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("capital.com answered HTTP %d", e.Status)
	}

	return "capital.com: " + e.Code
}

// NotFound reports whether err is the venue's not-found answer for a deal
// (position or working order).
func NotFound(err error) bool {
	var apiErr *APIError

	return errors.As(err, &apiErr) && apiErr.Code == "error.not-found.dealId"
}

// NoPrices reports whether err is the venue's answer to a prices request
// whose window holds not one candle (a market closed through it) — as
// opposed to error.not-found.epic, which means no such market.
func NoPrices(err error) bool {
	var apiErr *APIError

	return errors.As(err, &apiErr) && apiErr.Code == "error.prices.not-found"
}

// SessionExpired reports whether err means the session token is gone.
func SessionExpired(err error) bool {
	var apiErr *APIError

	if !errors.As(err, &apiErr) {
		return false
	}

	switch apiErr.Code {
	case "error.invalid.session.token", "error.security.session-expired", "error.security.unauthorized":
		return true
	}

	return false
}
