package capitalcom

import (
	"encoding/json"
	"strings"
	"testing"

	rt "github.com/plusev-terminal/go-plugin-common/v2/requester/types"
	"time"

	"github.com/plusev-terminal/go-plugin-common/v2/plugin"
	tt "github.com/plusev-terminal/go-plugin-common/v2/trading"
)

func quoteMsg(epic string, bid, ofr float64, ts int64) []byte {
	raw, _ := json.Marshal(map[string]any{"status": "OK", "destination": "quote", "payload": map[string]any{"epic": epic, "bid": bid, "ofr": ofr, "timestamp": ts}})
	return raw
}

func ohlcMsg(epic, resolution, priceType string, t int64, o, h, l, c float64) []byte {
	raw, _ := json.Marshal(map[string]any{"status": "OK", "destination": "ohlc.event", "payload": map[string]any{"epic": epic, "resolution": resolution, "type": "classic", "priceType": priceType, "t": t, "o": o, "h": h, "l": l, "c": c}})
	return raw
}

func message(streamID string, raw []byte) plugin.StreamMessageRequest {
	return plugin.StreamMessageRequest{StreamID: streamID, Message: raw, MessageType: "data", StreamContext: map[string]any{"symbol": "BTCUSD", "timeframe": "1m"}}
}

func dataOf(t *testing.T, resp plugin.StreamMessageResponse) tt.OHLCVRecord {
	t.Helper()

	if resp.Action != "data" || resp.DataType != "ohlcv" {
		t.Fatalf("expected an ohlcv data update, got %+v", resp)
	}

	rec, ok := resp.Data.(tt.OHLCVRecord)
	if !ok {
		t.Fatalf("data is %T", resp.Data)
	}

	return rec
}

// The stream subscribes twice on one socket: closed bars from the OHLC
// feed, ticks from the quote feed; the session travels in every message.
func TestPrepareStream(t *testing.T) {
	withClock(t, time.Date(2026, 12, 25, 23, 37, 52, 0, time.UTC))

	c, _ := testClient(t, func(req capturedRequest) *rt.Response {
		return jsonResponse(200, `{"prices":[{"snapshotTimeUTC":"2026-12-25T23:37:00","openPrice":{"bid":100,"ask":101},"closePrice":{"bid":103,"ask":104},"highPrice":{"bid":105,"ask":106},"lowPrice":{"bid":99,"ask":100},"lastTradedVolume":5}]}`)
	})
	c.streamingHost = "wss://api-streaming-capital.backend-capital.com/"

	setup, err := c.PrepareStream(plugin.StreamSetupRequest{StreamID: "s1", StreamType: "ohlcv", Parameters: map[string]any{"streamContext": map[string]any{"symbol": "BTCUSD", "timeframe": "1m"}}})
	if err != nil || !setup.Success {
		t.Fatalf("setup: %+v %v", setup, err)
	}

	if setup.WebSocketURL != "wss://api-streaming-capital.backend-capital.com/connect" {
		t.Fatalf("url: %s", setup.WebSocketURL)
	}

	if len(setup.InitialMessages) != 2 {
		t.Fatalf("two subscriptions expected: %v", setup.InitialMessages)
	}

	var first, second map[string]any
	_ = json.Unmarshal([]byte(setup.InitialMessages[0]), &first)
	_ = json.Unmarshal([]byte(setup.InitialMessages[1]), &second)

	if first["destination"] != "OHLCMarketData.subscribe" || first["cst"] != "s1" || first["securityToken"] != "t1" {
		t.Fatalf("ohlc subscription: %v", first)
	}

	if second["destination"] != "marketData.subscribe" || second["securityToken"] != "t1" {
		t.Fatalf("quote subscription: %v", second)
	}

	// the candle in progress seeds the bar the first tick continues
	seed := c.streams["s1"].seed
	if seed == nil || seed.OpenTime != 1798241820 || seed.Open != "100" || seed.High != "105" {
		t.Fatalf("seed: %+v", seed)
	}
}

func TestPrepareStreamRefusesUnknownTimeframe(t *testing.T) {
	c, _ := testClient(t, func(req capturedRequest) *rt.Response { return jsonResponse(200, `{}`) })

	setup, _ := c.PrepareStream(plugin.StreamSetupRequest{StreamID: "s1", Parameters: map[string]any{"streamContext": map[string]any{"symbol": "BTCUSD", "timeframe": "6h"}}})
	if setup.Success || !strings.Contains(setup.Error, "6h") {
		t.Fatalf("setup: %+v", setup)
	}
}

// Ticks build the bar in progress: the first tick of a bar sets all four
// prices, the next ones move high/low/close, a repeat close is not re-sent.
func TestQuoteBuildsTheFormingBar(t *testing.T) {
	clock := withClock(t, time.Date(2026, 12, 25, 23, 41, 0, 0, time.UTC))
	c, _ := testClient(t, func(req capturedRequest) *rt.Response { return jsonResponse(200, `{}`) })
	c.streams["s1"] = &streamState{epic: "BTCUSD", resolution: "MINUTE", barSeconds: 60, lastPing: now()}

	minute := int64(1798242060) // 23:41:00
	resp, _ := c.HandleStreamMessage(message("s1", quoteMsg("BTCUSD", 100, 101, minute*1000+200)))
	bar := dataOf(t, resp)
	if bar.OpenTime != minute || bar.Open != "100" || bar.High != "100" || bar.Low != "100" || bar.Close != "100" || bar.IsClosed {
		t.Fatalf("first tick: %+v", bar)
	}

	resp, _ = c.HandleStreamMessage(message("s1", quoteMsg("BTCUSD", 103, 104, minute*1000+3200)))
	if bar = dataOf(t, resp); bar.Open != "100" || bar.High != "103" || bar.Low != "100" || bar.Close != "103" {
		t.Fatalf("higher tick: %+v", bar)
	}

	resp, _ = c.HandleStreamMessage(message("s1", quoteMsg("BTCUSD", 98, 99, minute*1000+5100)))
	if bar = dataOf(t, resp); bar.Low != "98" || bar.High != "103" || bar.Close != "98" {
		t.Fatalf("lower tick: %+v", bar)
	}

	// another epic and a repeated close are ignored
	resp, _ = c.HandleStreamMessage(message("s1", quoteMsg("ETHUSD", 5, 6, minute*1000+6000)))
	if resp.Action != "ignore" {
		t.Fatalf("other epic: %+v", resp)
	}

	resp, _ = c.HandleStreamMessage(message("s1", quoteMsg("BTCUSD", 98, 99, minute*1000+7000)))
	if resp.Action != "ignore" {
		t.Fatalf("repeated close must not be re-sent: %+v", resp)
	}

	// the ask side is a setting
	c.priceSide = PriceAsk
	resp, _ = c.HandleStreamMessage(message("s1", quoteMsg("BTCUSD", 98, 105, minute*1000+8000)))
	if bar = dataOf(t, resp); bar.Close != "105" {
		t.Fatalf("ask side: %+v", bar)
	}

	_ = clock
}

// The seed (the candle in progress at stream start) continues with the
// first tick of its bar; a tick of the next bar opens a new one.
func TestQuoteContinuesTheSeedAndRollsTheBar(t *testing.T) {
	withClock(t, time.Date(2026, 12, 25, 23, 41, 0, 0, time.UTC))
	c, _ := testClient(t, func(req capturedRequest) *rt.Response { return jsonResponse(200, `{}`) })

	minute := int64(1798242060)
	c.streams["s1"] = &streamState{epic: "BTCUSD", resolution: "MINUTE", barSeconds: 60, lastPing: now(), seed: &tt.OHLCVRecord{OpenTime: minute, Open: "90", High: "95", Low: "88", Close: "92"}}

	resp, _ := c.HandleStreamMessage(message("s1", quoteMsg("BTCUSD", 93, 94, minute*1000+1000)))
	if bar := dataOf(t, resp); bar.Open != "90" || bar.High != "95" || bar.Low != "88" || bar.Close != "93" {
		t.Fatalf("seed continued: %+v", bar)
	}

	resp, _ = c.HandleStreamMessage(message("s1", quoteMsg("BTCUSD", 97, 98, (minute+60)*1000+500)))
	if bar := dataOf(t, resp); bar.OpenTime != minute+60 || bar.Open != "97" || bar.Low != "97" {
		t.Fatalf("new bar: %+v", bar)
	}
}

// ohlc.event carries the bar that just closed, once per priceType; it is
// emitted closed, once, and it retires the ticks' version of that bar.
func TestOHLCEventEmitsTheClosedBar(t *testing.T) {
	c, _ := testClient(t, func(req capturedRequest) *rt.Response { return jsonResponse(200, `{}`) })

	minute := int64(1798242060)
	c.streams["s1"] = &streamState{epic: "BTCUSD", resolution: "MINUTE", barSeconds: 60, lastPing: now(), bar: formingBar{open: minute, o: 1, h: 2, l: 0.5, c: 1.5, live: true}}

	// the ask copy, another resolution and another epic are not this stream's
	for _, raw := range [][]byte{
		ohlcMsg("BTCUSD", "MINUTE", "ask", minute*1000, 1, 2, 0.5, 1.6),
		ohlcMsg("BTCUSD", "MINUTE_5", "bid", minute*1000, 1, 2, 0.5, 1.6),
		ohlcMsg("ETHUSD", "MINUTE", "bid", minute*1000, 1, 2, 0.5, 1.6),
	} {
		if resp, _ := c.HandleStreamMessage(message("s1", raw)); resp.Action != "ignore" {
			t.Fatalf("must be ignored: %+v", resp)
		}
	}

	resp, _ := c.HandleStreamMessage(message("s1", ohlcMsg("BTCUSD", "MINUTE", "bid", minute*1000, 1.1, 2.2, 0.6, 1.7)))
	bar := dataOf(t, resp)
	if !bar.IsClosed || bar.OpenTime != minute || bar.Open != "1.1" || bar.High != "2.2" || bar.Low != "0.6" || bar.Close != "1.7" || bar.Volume != "0" {
		t.Fatalf("closed bar: %+v", bar)
	}

	if c.streams["s1"].bar.open != 0 {
		t.Fatal("the ticks' version of the closed bar is retired")
	}

	// the same event again is a duplicate
	if resp, _ := c.HandleStreamMessage(message("s1", ohlcMsg("BTCUSD", "MINUTE", "bid", minute*1000, 1.1, 2.2, 0.6, 1.7))); resp.Action != "ignore" {
		t.Fatalf("duplicate: %+v", resp)
	}
}

// A quiet session is kept alive by a ping that rides on the quote traffic;
// a busy one (REST calls) is not.
func TestStreamPingsWhenTheSessionIdles(t *testing.T) {
	clock := withClock(t, time.Date(2026, 12, 25, 23, 41, 0, 0, time.UTC))
	c, _ := testClient(t, func(req capturedRequest) *rt.Response { return jsonResponse(200, `{}`) })

	minute := int64(1798242060)
	c.streams["s1"] = &streamState{epic: "BTCUSD", resolution: "MINUTE", barSeconds: 60, bar: formingBar{open: minute, o: 1, h: 2, l: 0.5, c: 1.5, live: true, emittedC: 1.5}}

	// four quiet minutes: the next tick's slot carries the ping
	*clock = clock.Add(wsPingInterval + time.Second)
	resp, _ := c.HandleStreamMessage(message("s1", quoteMsg("BTCUSD", 1.6, 1.7, minute*1000+2000)))
	if resp.Action != "send" || !strings.Contains(resp.SendMessage, `"destination":"ping"`) || !strings.Contains(resp.SendMessage, `"cst":"s1"`) {
		t.Fatalf("ping: %+v", resp)
	}

	// the bar state was still updated; the next tick emits it
	resp, _ = c.HandleStreamMessage(message("s1", quoteMsg("BTCUSD", 1.8, 1.9, minute*1000+3000)))
	if bar := dataOf(t, resp); bar.Close != "1.8" {
		t.Fatalf("after the ping: %+v", bar)
	}

	// REST traffic keeps the session alive: no ping before the interval
	*clock = clock.Add(wsPingInterval + time.Second)
	c.session.lastActivity = *clock
	if resp, _ = c.HandleStreamMessage(message("s1", quoteMsg("BTCUSD", 1.9, 2, minute*1000+4000))); resp.Action != "data" {
		t.Fatalf("no ping while REST keeps the session alive: %+v", resp)
	}
}

// The plugin instance can lose its memory under a live stream; the context
// the host echoes back rebuilds the state.
func TestStreamStateRestoresFromContext(t *testing.T) {
	c, _ := testClient(t, func(req capturedRequest) *rt.Response { return jsonResponse(200, `{}`) })

	minute := int64(1798242060)
	req := message("s9", quoteMsg("BTCUSD", 100, 101, minute*1000+200))
	resp, _ := c.HandleStreamMessage(req)
	if bar := dataOf(t, resp); bar.OpenTime != minute {
		t.Fatalf("restored stream: %+v", bar)
	}

	// and nothing can be done without a usable context
	req.StreamContext = map[string]any{"symbol": "BTCUSD", "timeframe": "6h"}
	if resp, _ := c.HandleStreamMessage(req); resp.Action == "data" {
		t.Fatal("no state, no data")
	}
}

func TestConnectionEventDropsTheState(t *testing.T) {
	c, _ := testClient(t, func(req capturedRequest) *rt.Response { return jsonResponse(200, `{}`) })
	c.streams["s1"] = &streamState{epic: "BTCUSD"}

	resp, err := c.HandleConnectionEvent(plugin.StreamConnectionEvent{StreamID: "s1", EventType: "disconnected"})
	if err != nil || resp.Action != "ignore" {
		t.Fatalf("disconnect: %+v %v", resp, err)
	}

	if _, live := c.streams["s1"]; live {
		t.Fatal("the state of an ended stream is dropped")
	}
}
