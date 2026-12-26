package capitalcom

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/plusev-terminal/go-plugin-common/v2/plugin"
	tt "github.com/plusev-terminal/go-plugin-common/v2/trading"
)

// Streaming model (measured 2026-12-25 on BTCUSD):
//
//   - One socket per stream, no handshake auth; the session travels in the
//     cst/securityToken fields of every request message.
//   - OHLCMarketData.subscribe pushes ohlc.event ONCE PER BAR, when the bar
//     closes — the completed bar, `t` being its open time (ms) — once per
//     priceType ("bid" and "ask").
//   - marketData.subscribe pushes quote ticks (~4/s on BTCUSD): bid, ofr and
//     a timestamp.
//
// So a live candle needs both: the quote feed builds the bar in progress,
// the OHLC feed delivers the authoritative bar the moment it closes and
// supersedes what the ticks assembled. A REST seed (the candle in progress
// at stream start) gives the first bar its true open.
const (
	wsPingInterval = 4 * time.Minute

	destinationOHLC      = "ohlc.event"
	destinationQuote     = "quote"
	destinationPing      = "ping"
	subscribeOHLC        = "OHLCMarketData.subscribe"
	subscribeQuotes      = "marketData.subscribe"
	ohlcSubscriptionType = "classic"
)

// streamState is what one live candle stream remembers between messages.
// It lives in plugin memory, keyed by the host's stream id.
type streamState struct {
	epic       string
	resolution string
	barSeconds int64

	// seed is the candle in progress as REST served it at stream start.
	seed *tt.OHLCVRecord
	// bar is the candle the quote ticks are building; zero when none.
	bar formingBar
	// lastClosed is the open time (seconds) of the last bar ohlc.event
	// delivered, which dedupes a repeated event.
	lastClosed int64
	lastPing   time.Time
}

// formingBar is the candle the quote ticks are building; prices stay floats
// until emitted. A bar with no tick in it yet (live=false) has no prices.
type formingBar struct {
	open       int64 // seconds; 0 = no bar
	o, h, l, c float64
	live       bool
	emittedC   float64 // close of the last update pushed; dedupes a repeat
}

// PrepareStream opens a candle stream: it starts (or reuses) the REST
// session the subscriptions authenticate with, seeds the candle in progress
// and hands the host the two subscription messages.
func (c *Client) PrepareStream(request plugin.StreamSetupRequest) (plugin.StreamSetupResponse, error) {
	ctx, _ := request.Parameters["streamContext"].(map[string]any)
	if ctx == nil {
		return plugin.StreamSetupResponse{Success: false, Error: "streamContext is required"}, nil
	}

	symbol, _ := ctx["symbol"].(string)
	timeframe, _ := ctx["timeframe"].(string)
	symbol = strings.TrimSpace(symbol)

	if symbol == "" || strings.TrimSpace(timeframe) == "" {
		return plugin.StreamSetupResponse{Success: false, Error: "streamContext.symbol and streamContext.timeframe are required"}, nil
	}

	resolution, barSeconds, err := ResolutionForTimeframe(timeframe)
	if err != nil {
		return plugin.StreamSetupResponse{Success: false, Error: err.Error()}, nil
	}

	if err := c.ensureSession(); err != nil {
		return plugin.StreamSetupResponse{Success: false, Error: err.Error()}, nil
	}

	state := &streamState{epic: symbol, resolution: resolution, barSeconds: barSeconds, lastPing: now()}

	// Seed: the candle in progress. A failed seed is not worth failing the
	// stream — the first tick then opens the bar instead.
	if records, err := c.prices(symbol, timeframe, nil, nil, 1); err != nil {
		c.log.WarnWithData("capital.com stream seed failed", map[string]any{"epic": symbol, "error": err.Error()})
	} else if len(records) == 1 && !records[0].IsClosed {
		seed := records[0]
		state.seed = &seed
	}

	c.streams[request.StreamID] = state

	auth := wsEnvelope{CST: c.session.cst, SecurityToken: c.session.token}

	correlation := "cc-ohlc-" + request.StreamID
	messages := []string{
		wsMessage(wsEnvelope{Destination: subscribeOHLC, CorrelationID: correlation, CST: auth.CST, SecurityToken: auth.SecurityToken,
			Payload: mustJSON(wsSubscribePayload{Epics: []string{symbol}, Resolutions: []string{resolution}, Type: ohlcSubscriptionType})}),
		wsMessage(wsEnvelope{Destination: subscribeQuotes, CorrelationID: "cc-quote-" + request.StreamID, CST: auth.CST, SecurityToken: auth.SecurityToken,
			Payload: mustJSON(wsSubscribePayload{Epics: []string{symbol}})}),
	}

	return plugin.StreamSetupResponse{
		Success:         true,
		WebSocketURL:    strings.TrimSuffix(c.streamingHost, "/") + "/connect",
		InitialMessages: messages,
		StreamContext:   ctx,
	}, nil
}

// HandleStreamMessage turns one venue message into zero or one data update.
func (c *Client) HandleStreamMessage(request plugin.StreamMessageRequest) (plugin.StreamMessageResponse, error) {
	var env wsEnvelope
	if err := json.Unmarshal(request.Message, &env); err != nil {
		return plugin.IgnoreResponse(), nil
	}

	state := c.streams[request.StreamID]
	if state == nil {
		// the plugin instance was reloaded under a live stream: rebuild
		// from the context the host echoes back
		state = c.restoreStream(request.StreamID, request.StreamContext)
		if state == nil {
			return plugin.IgnoreResponse(), nil
		}
	}

	switch env.Destination {
	case destinationQuote:
		return c.onQuote(state, env), nil
	case destinationOHLC:
		return c.onOHLCEvent(state, env), nil
	case destinationPing:
		return plugin.IgnoreResponse(), nil
	}

	if strings.EqualFold(env.Status, "ERROR") {
		c.log.ErrorWithData("capital.com stream error", map[string]any{
			"destination": env.Destination,
			"payload":     string(env.Payload),
		})
	}

	return plugin.IgnoreResponse(), nil
}

// HandleConnectionEvent drops a stream's state once its socket is gone. The
// host ends the stream on disconnect itself; consumers resubscribe.
func (c *Client) HandleConnectionEvent(event plugin.StreamConnectionEvent) (plugin.StreamConnectionResponse, error) {
	switch event.EventType {
	case "disconnected", "error":
		delete(c.streams, event.StreamID)

		if event.EventType == "error" {
			c.log.ErrorWithData("capital.com stream connection error", map[string]any{
				"streamID": event.StreamID,
				"error":    event.Error,
			})
		}

		return plugin.StreamConnectionResponse{Success: true, Action: "ignore"}, nil
	}

	return plugin.StreamConnectionResponse{Success: true, Action: "ignore"}, nil
}

// onQuote folds a tick into the candle in progress and emits the update. A
// due session ping takes this message's slot instead (the next tick
// re-emits the bar) — the plugin can only speak when spoken to.
func (c *Client) onQuote(state *streamState, env wsEnvelope) plugin.StreamMessageResponse {
	var quote wsQuote
	if err := json.Unmarshal(env.Payload, &quote); err != nil || !strings.EqualFold(quote.Epic, state.epic) {
		return plugin.IgnoreResponse()
	}

	price := quote.Bid
	if c.priceSide == PriceAsk {
		price = quote.Ofr
		if price == nil {
			price = quote.Offer
		}
	}

	if price == nil || quote.Timestamp <= 0 {
		return plugin.IgnoreResponse()
	}

	open := quote.Timestamp / 1000 / state.barSeconds * state.barSeconds
	if state.bar.open != open {
		state.bar = state.barFrom(open)
	}

	bar := &state.bar
	if !bar.live {
		// the first tick of the bar: open = high = low = close
		bar.o, bar.h, bar.l, bar.c = *price, *price, *price, *price
		bar.live = true
	} else {
		bar.c = *price
		bar.h = max(bar.h, *price)
		bar.l = min(bar.l, *price)
	}

	if ping := c.duePing(state); ping != "" {
		return plugin.SendResponse(ping)
	}

	if !bar.live || (bar.emittedC != 0 && bar.emittedC == bar.c) {
		return plugin.IgnoreResponse()
	}

	bar.emittedC = bar.c

	return plugin.StreamResponse("ohlcv", bar.record())
}

// onOHLCEvent emits the bar that just closed and retires the ticks' version
// of it.
func (c *Client) onOHLCEvent(state *streamState, env wsEnvelope) plugin.StreamMessageResponse {
	var event wsOHLC
	if err := json.Unmarshal(env.Payload, &event); err != nil {
		return plugin.IgnoreResponse()
	}

	if !strings.EqualFold(event.Epic, state.epic) || event.Resolution != state.resolution || !strings.EqualFold(event.PriceType, string(c.priceSide)) {
		return plugin.IgnoreResponse()
	}

	open := event.T / 1000
	if open <= state.lastClosed || event.T <= 0 {
		return plugin.IgnoreResponse()
	}

	state.lastClosed = open

	if state.bar.open == open {
		// the ticks have not rolled into the next bar yet
		state.bar = formingBar{}
	}

	volume := "0"
	if event.Volume != nil {
		volume = num(*event.Volume)
	}

	return plugin.StreamResponse("ohlcv", tt.OHLCVRecord{
		OpenTime: open,
		Open:     num(event.O),
		High:     num(event.H),
		Low:      num(event.L),
		Close:    num(event.C),
		Volume:   volume,
		IsClosed: true,
	})
}

// barFrom opens the bar at open: from the REST seed when it is that bar,
// otherwise empty — the first tick sets open, high, low and close.
func (s *streamState) barFrom(open int64) formingBar {
	if s.seed != nil && s.seed.OpenTime == open {
		return formingBar{
			open: open,
			o:    parseFloatOrZero(s.seed.Open),
			h:    parseFloatOrZero(s.seed.High),
			l:    parseFloatOrZero(s.seed.Low),
			c:    parseFloatOrZero(s.seed.Close),
			live: true,
		}
	}

	return formingBar{open: open}
}

// record renders the forming bar for the wire. It is the candle in progress:
// never closed, no volume (the ticks carry none).
func (b *formingBar) record() tt.OHLCVRecord {
	return tt.OHLCVRecord{
		OpenTime: b.open,
		Open:     num(b.o),
		High:     num(b.h),
		Low:      num(b.l),
		Close:    num(b.c),
		Volume:   "0",
		IsClosed: false,
	}
}

// duePing answers an authenticated streaming ping when the session has been
// quiet for wsPingInterval — REST calls refresh it too, so a busy connection
// never pings. An empty answer means no ping.
func (c *Client) duePing(state *streamState) string {
	if c.session == nil {
		return ""
	}

	n := now()
	if n.IsZero() {
		return ""
	}

	if !state.lastPing.IsZero() && n.Sub(state.lastPing) < wsPingInterval {
		return ""
	}

	if !c.session.lastActivity.IsZero() && n.Sub(c.session.lastActivity) < wsPingInterval {
		return ""
	}

	state.lastPing = n
	c.session.lastActivity = n

	return wsMessage(wsEnvelope{Destination: destinationPing, CorrelationID: strconv.FormatInt(n.UnixMilli(), 10), CST: c.session.cst, SecurityToken: c.session.token})
}

// restoreStream rebuilds a stream's state from the context the host echoes
// back on every message, after the plugin instance lost its memory.
func (c *Client) restoreStream(streamID string, ctx map[string]any) *streamState {
	symbol, _ := ctx["symbol"].(string)
	timeframe, _ := ctx["timeframe"].(string)

	resolution, barSeconds, err := ResolutionForTimeframe(timeframe)
	if err != nil || strings.TrimSpace(symbol) == "" {
		return nil
	}

	state := &streamState{epic: strings.TrimSpace(symbol), resolution: resolution, barSeconds: barSeconds, lastPing: now()}
	c.streams[streamID] = state

	return state
}

func mustJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("{}")
	}

	return raw
}

func wsMessage(env wsEnvelope) string {
	raw, err := json.Marshal(env)
	if err != nil {
		return fmt.Sprintf(`{"destination":%q}`, env.Destination)
	}

	return string(raw)
}

func parseFloatOrZero(s string) float64 {
	f, _ := parseFloat(s)
	return f
}
