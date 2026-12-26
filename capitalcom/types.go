package capitalcom

import "encoding/json"

// ── Wire constants ───────────────────────────────────────────────────────────

// apiTimeFormat is the venue's timestamp format (UTC, no zone): snapshot
// times, from/to price filters and goodTillDate all use it.
const apiTimeFormat = "2006-01-02T15:04:05"

// apiTimeMillisFormat parses the venue's own timestamps that carry millis.
const apiTimeMillisFormat = "2006-01-02T15:04:05.999"

// dealID separators of the synthetic order ids that stand for a position's
// (or a pending order's) attached protection levels — see protectionLegID.
const (
	stopLegPrefix   = "psl-"
	takeLegPrefix   = "ptp-"
	orderStopPrefix = "wsl-"
	orderTakePrefix = "wtp-"
)

// ── Session ──────────────────────────────────────────────────────────────────

type sessionRequest struct {
	Identifier string `json:"identifier"`
	Password   string `json:"password"`
}

// sessionResponse is the body POST /session answers with. The tokens travel
// in the CST / X-SECURITY-TOKEN headers, not here.
type sessionResponse struct {
	AccountType          string  `json:"accountType"`
	CurrencyIsoCode      string  `json:"currencyIsoCode"`
	CurrentAccountID     string  `json:"currentAccountId"`
	StreamingHost        string  `json:"streamingHost"`
	TimezoneOffset       float64 `json:"timezoneOffset"`
	TrailingStopsEnabled bool    `json:"trailingStopsEnabled"`
}

// ── Accounts ─────────────────────────────────────────────────────────────────

type accountsResponse struct {
	Accounts []account `json:"accounts"`
}

type account struct {
	AccountID   string  `json:"accountId"`
	AccountName string  `json:"accountName"`
	Status      string  `json:"status"`
	AccountType string  `json:"accountType"`
	Preferred   bool    `json:"preferred"`
	Balance     balance `json:"balance"`
	Currency    string  `json:"currency"`
	Symbol      string  `json:"symbol"`
}

type balance struct {
	Balance    float64 `json:"balance"`
	Deposit    float64 `json:"deposit"`
	ProfitLoss float64 `json:"profitLoss"`
	Available  float64 `json:"available"`
}

type preferencesResponse struct {
	HedgingMode bool `json:"hedgingMode"`
}

// ── Markets ──────────────────────────────────────────────────────────────────

// marketRow is the flat market summary: one entry of GET /markets and the
// `market` / `marketData` object riding on every position and working order.
type marketRow struct {
	InstrumentName           string   `json:"instrumentName"`
	InstrumentID             int64    `json:"instrumentId"`
	Expiry                   string   `json:"expiry"`
	Epic                     string   `json:"epic"`
	Symbol                   string   `json:"symbol"`
	InstrumentType           string   `json:"instrumentType"`
	MarketStatus             string   `json:"marketStatus"`
	LotSize                  float64  `json:"lotSize"`
	Bid                      *float64 `json:"bid"`
	Offer                    *float64 `json:"offer"`
	ScalingFactor            float64  `json:"scalingFactor"`
	MarketModes              []string `json:"marketModes"`
	PipPosition              int      `json:"pipPosition"`
	TickSize                 *float64 `json:"tickSize"`
	StreamingPricesAvailable bool     `json:"streamingPricesAvailable"`
}

type marketsResponse struct {
	Markets []marketRow `json:"markets"`
}

// marketDetail is the nested node of GET /markets/{epic} and of every
// marketDetails[] entry GET /markets?epics= answers with.
type marketDetail struct {
	Instrument   instrument   `json:"instrument"`
	DealingRules dealingRules `json:"dealingRules"`
	Snapshot     snapshot     `json:"snapshot"`
}

type marketDetailsResponse struct {
	MarketDetails []marketDetail `json:"marketDetails"`
}

type instrument struct {
	Epic                     string        `json:"epic"`
	Symbol                   string        `json:"symbol"`
	Expiry                   string        `json:"expiry"`
	Name                     string        `json:"name"`
	LotSize                  float64       `json:"lotSize"`
	Type                     string        `json:"type"`
	GuaranteedStopAllowed    bool          `json:"guaranteedStopAllowed"`
	StreamingPricesAvailable bool          `json:"streamingPricesAvailable"`
	Currency                 string        `json:"currency"`
	MarginFactor             *float64      `json:"marginFactor"`
	MarginFactorUnit         string        `json:"marginFactorUnit"`
	OvernightFee             *overnightFee `json:"overnightFee"`
}

type overnightFee struct {
	LongRate            float64 `json:"longRate"`
	ShortRate           float64 `json:"shortRate"`
	SwapChargeTimestamp int64   `json:"swapChargeTimestamp"`
	SwapChargeInterval  int     `json:"swapChargeInterval"`
}

// dealingRule is the venue's {unit, value} pair; value is a pointer because
// the venue omits it on markets that have no such rule.
type dealingRule struct {
	Unit  string   `json:"unit"`
	Value *float64 `json:"value"`
}

type dealingRules struct {
	MinStepDistance           dealingRule `json:"minStepDistance"`
	MinDealSize               dealingRule `json:"minDealSize"`
	MaxDealSize               dealingRule `json:"maxDealSize"`
	MinSizeIncrement          dealingRule `json:"minSizeIncrement"`
	MinGuaranteedStopDistance dealingRule `json:"minGuaranteedStopDistance"`
	MinStopOrProfitDistance   dealingRule `json:"minStopOrProfitDistance"`
	MaxStopOrProfitDistance   dealingRule `json:"maxStopOrProfitDistance"`
	MarketOrderPreference     string      `json:"marketOrderPreference"`
	TrailingStopsPreference   string      `json:"trailingStopsPreference"`
}

type snapshot struct {
	MarketStatus        string   `json:"marketStatus"`
	NetChange           *float64 `json:"netChange"`
	PercentageChange    *float64 `json:"percentageChange"`
	UpdateTime          string   `json:"updateTime"`
	DelayTime           int      `json:"delayTime"`
	Bid                 *float64 `json:"bid"`
	Offer               *float64 `json:"offer"`
	High                *float64 `json:"high"`
	Low                 *float64 `json:"low"`
	DecimalPlacesFactor int      `json:"decimalPlacesFactor"`
	ScalingFactor       float64  `json:"scalingFactor"`
	MarketModes         []string `json:"marketModes"`
}

// ── Prices ───────────────────────────────────────────────────────────────────

type pricesResponse struct {
	InstrumentType string      `json:"instrumentType"`
	Prices         []priceTick `json:"prices"`
}

// priceTick is one candle. Every price is a {bid, ask} pair.
type priceTick struct {
	SnapshotTimeUTC  string     `json:"snapshotTimeUTC"`
	SnapshotTime     string     `json:"snapshotTime"`
	OpenPrice        *priceSide `json:"openPrice"`
	ClosePrice       *priceSide `json:"closePrice"`
	HighPrice        *priceSide `json:"highPrice"`
	LowPrice         *priceSide `json:"lowPrice"`
	LastTradedVolume *float64   `json:"lastTradedVolume"`
}

type priceSide struct {
	Bid *float64 `json:"bid"`
	Ask *float64 `json:"ask"`
}

// ── Positions ────────────────────────────────────────────────────────────────

type positionsResponse struct {
	Positions []positionEntry `json:"positions"`
}

type positionEntry struct {
	Position position  `json:"position"`
	Market   marketRow `json:"market"`
}

// position is one open CFD position. The protection fields are pointers:
// absent (null) means "no level set", which is not the same as a level of 0.
type position struct {
	ContractSize   float64  `json:"contractSize"`
	CreatedDateUTC string   `json:"createdDateUTC"`
	DealID         string   `json:"dealId"`
	DealReference  string   `json:"dealReference"`
	WorkingOrderID string   `json:"workingOrderId"`
	Size           float64  `json:"size"`
	Leverage       int      `json:"leverage"`
	UPL            *float64 `json:"upl"`
	Direction      string   `json:"direction"`
	Level          float64  `json:"level"`
	Currency       string   `json:"currency"`
	GuaranteedStop bool     `json:"guaranteedStop"`
	TrailingStop   *bool    `json:"trailingStop"`
	StopLevel      *float64 `json:"stopLevel"`
	ProfitLevel    *float64 `json:"profitLevel"`
	StopDistance   *float64 `json:"stopDistance"`
	ProfitDistance *float64 `json:"profitDistance"`
}

// ── Working orders ───────────────────────────────────────────────────────────

type workingOrdersResponse struct {
	WorkingOrders []workingOrderEntry `json:"workingOrders"`
}

type workingOrderEntry struct {
	WorkingOrderData workingOrder `json:"workingOrderData"`
	MarketData       marketRow    `json:"marketData"`
}

// workingOrder is a pending LIMIT or STOP order. A STOP fills at market when
// the level trades, so it is a stop-market order in the contract's terms.
type workingOrder struct {
	DealID          string   `json:"dealId"`
	Direction       string   `json:"direction"`
	Epic            string   `json:"epic"`
	OrderSize       float64  `json:"orderSize"`
	Leverage        int      `json:"leverage"`
	OrderLevel      float64  `json:"orderLevel"`
	TimeInForce     string   `json:"timeInForce"`
	GoodTillDateUTC *string  `json:"goodTillDateUTC"`
	CreatedDateUTC  string   `json:"createdDateUTC"`
	GuaranteedStop  bool     `json:"guaranteedStop"`
	TrailingStop    *bool    `json:"trailingStop"`
	OrderType       string   `json:"orderType"`
	CurrencyCode    string   `json:"currencyCode"`
	StopLevel       *float64 `json:"stopLevel"`
	ProfitLevel     *float64 `json:"profitLevel"`
}

// ── Requests ─────────────────────────────────────────────────────────────────

// positionRequest is POST /positions (a market order) and PUT /positions/{id}
// (the protection levels of an open position).
type positionRequest struct {
	Epic           string   `json:"epic,omitempty"`
	Direction      string   `json:"direction,omitempty"`
	Size           *float64 `json:"size,omitempty"`
	GuaranteedStop bool     `json:"guaranteedStop"`
	TrailingStop   bool     `json:"trailingStop"`
	StopLevel      *float64 `json:"stopLevel,omitempty"`
	ProfitLevel    *float64 `json:"profitLevel,omitempty"`
}

// workingOrderRequest is POST /workingorders and PUT /workingorders/{id}.
// The venue resets whatever a PUT leaves out (level, goodTillDate and both
// attached levels), so an amend always re-sends the whole order.
type workingOrderRequest struct {
	Epic         string   `json:"epic,omitempty"`
	Direction    string   `json:"direction,omitempty"`
	Size         *float64 `json:"size,omitempty"`
	Level        float64  `json:"level"`
	Type         string   `json:"type,omitempty"`
	GoodTillDate string   `json:"goodTillDate,omitempty"`
	StopLevel    *float64 `json:"stopLevel,omitempty"`
	ProfitLevel  *float64 `json:"profitLevel,omitempty"`
}

type dealReferenceResponse struct {
	DealReference string `json:"dealReference"`
}

// confirm is GET /confirms/{dealReference}. dealStatus is the verdict:
// ACCEPTED or REJECTED (with rejectReason). status is the lifecycle label
// (OPEN, AMENDED, CLOSED, DELETED) and affectedDeals names what happened to
// which deal. For a market entry the opened position is the affectedDeals
// entry with status OPENED — the top-level dealId is the order's own id.
type confirm struct {
	Date           string         `json:"date"`
	Status         string         `json:"status"`
	DealStatus     string         `json:"dealStatus"`
	RejectReason   string         `json:"rejectReason"`
	Epic           string         `json:"epic"`
	DealReference  string         `json:"dealReference"`
	DealID         string         `json:"dealId"`
	AffectedDeals  []affectedDeal `json:"affectedDeals"`
	Level          *float64       `json:"level"`
	Size           *float64       `json:"size"`
	Direction      string         `json:"direction"`
	GuaranteedStop bool           `json:"guaranteedStop"`
	TrailingStop   bool           `json:"trailingStop"`
	StopLevel      *float64       `json:"stopLevel"`
	ProfitLevel    *float64       `json:"profitLevel"`
	Expiry         string         `json:"expiry"`
	Profit         *float64       `json:"profit"`
	ProfitCurrency string         `json:"profitCurrency"`
}

type affectedDeal struct {
	DealID string `json:"dealId"`
	Status string `json:"status"`
}

// ── Streaming ────────────────────────────────────────────────────────────────

// wsEnvelope is the streaming message frame. Requests carry the session in
// cst/securityToken (auth is per message, not per connection); replies carry
// status OK or ERROR.
type wsEnvelope struct {
	Destination   string          `json:"destination"`
	CorrelationID string          `json:"correlationId,omitempty"`
	CST           string          `json:"cst,omitempty"`
	SecurityToken string          `json:"securityToken,omitempty"`
	Status        string          `json:"status,omitempty"`
	Payload       json.RawMessage `json:"payload,omitempty"`
}

// wsOHLC is the payload of an ohlc.event: one COMPLETED bar, pushed when the
// bar closes. t is the bar's open time in epoch milliseconds. Events arrive
// once per priceType ("bid" and "ask").
type wsOHLC struct {
	Resolution string   `json:"resolution"`
	Epic       string   `json:"epic"`
	Type       string   `json:"type"`
	PriceType  string   `json:"priceType"`
	T          int64    `json:"t"`
	O          float64  `json:"o"`
	H          float64  `json:"h"`
	L          float64  `json:"l"`
	C          float64  `json:"c"`
	Volume     *float64 `json:"lastTradedVolume"`
}

// wsQuote is the payload of a quote event: a tick. The offer is spelled ofr.
type wsQuote struct {
	Epic      string   `json:"epic"`
	Bid       *float64 `json:"bid"`
	Ofr       *float64 `json:"ofr"`
	Offer     *float64 `json:"offer"`
	Timestamp int64    `json:"timestamp"`
}

type wsSubscribePayload struct {
	Epics       []string `json:"epics"`
	Resolutions []string `json:"resolutions,omitempty"`
	Type        string   `json:"type,omitempty"`
}
