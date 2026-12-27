# Capital.com Datasource Plugin

A Terminal datasrc WASM plugin for [Capital.com](https://capital.com) — the CFD broker's
public API (v1). It lists Capital.com's cryptocurrency CFDs, serves their candles (history
and live stream) and trades them: positions, pending orders and the stop/take levels
attached to them.

Capital.com is a broker, not an exchange: every market is a contract for difference
against the venue, nothing is custodial, and a triggered order fills at market (there is
no order book). The plugin maps that onto the datasrc contract as described below.

## Build

```bash
./build.sh
```

Produces `plugin.wasm` (`GOOS=wasip1 GOARCH=wasm -buildmode=c-shared`). Native `go build`,
`go vet` and `go test` fail by design — the plugin imports extism's `go-pdk`, whose host
functions are body-less off `wasip1`. Static checks: `GOOS=wasip1 GOARCH=wasm go vet ./...`.

### Tests

The tests run without a WASM host once the body-less host imports have stub bodies. The
recipe (from the Bybit plugin): copy the repo to a scratch directory, `go mod vendor`, give
every `//go:wasmimport` declaration under `vendor/github.com/extism/go-pdk` and
`vendor/github.com/plusev-terminal/go-plugin-common` a zero-returning body, then
`GOFLAGS=-mod=vendor go vet ./... && go test ./...`.

## Configuration

| Field | Required | Description |
|-------|----------|-------------|
| `identifier` | Yes | The email address of the Capital.com account — the API creates its session with it |
| `apiKey` | Yes | Settings → API integrations → the API key |
| `apiPassword` | Yes | The custom password assigned to the API key (not the account password) |
| `environment` | No | `LIVE` (default) or `DEMO` (demo API keys only work against the demo host) |
| `marketScope` | No | `CRYPTO` (default: cryptocurrencies only) or `ALL` (every instrument type — ~8,000 CFDs) |
| `priceSide` | No | `bid` (default) or `ask` — which side of the venue's quotes the candles show |

## Commands

| Command | Venue | Notes |
|---------|-------|-------|
| `getMarkets` | `GET /markets` + `GET /markets?epics=` (50 at a time) | cached 12 h; `Status` carries the dealing restriction |
| `getMarket` | `GET /markets/{epic}` | one market with its current rules |
| `getTimeframes` | static | 1m 2m 5m 15m 30m 1h 2h 4h 1D 1W — the resolutions the venue serves |
| `getOHLCV` | `GET /prices/{epic}` | oldest first; the candle in progress last (`isClosed: false`); a window without a candle answers the newest candles that end at `endTime` |
| `getRecentOHLCV` | same | newest N candles |
| `ohlcvStream` | `OHLCMarketData.subscribe` + `marketData.subscribe` | closed bars from the OHLC feed, the bar in progress from the quote ticks |
| `getAccount`, `getBalances` | `GET /accounts` | one synthetic-custody margin account, balances in the `cfd` scope |
| `getPositions` | `GET /positions` | the `cfd` scope; the venue's deal id rides in `components.deal_id` |
| `getOrders` | `GET /workingorders` + `GET /positions` | pending orders plus the attached stop/take levels |
| `createOrders` | `POST /positions`, `POST /workingorders`, `PUT /positions/{deal}` | see below |
| `modifyOrders` | `PUT /workingorders/{deal}`, `PUT /positions/{deal}` | moves a pending order's level or an attached level's trigger |
| `cancelOrders` | `DELETE /workingorders/{deal}`, `PUT …` | by id, or every pending order of the market |

A window that holds no candle — a market closed through it, gold over a weekend — is answered by the venue
with `error.prices.not-found`. It is not an error here: the call answers the newest `limit` candles that end at
`endTime`, so a chart opened on a Sunday shows the last session and a page of older history skips the closure.
Without an `endTime` there is nothing to anchor on and the answer is empty. An unknown symbol stays an error
(`error.not-found.epic`).

## Market model

- `Symbol` is the venue's **epic** (`BTCUSD`); `Label` is its display name (`Bitcoin/USD`).
- Every market is a CFD. One without expiry (the venue's `-`) is a daily-funded,
  cash-settled contract — the contract's `perpetual`; a dated one is a `futures`.
- `Status` joins the open/closed state — the contract's vocabulary, `TRADING`, `CLOSED`,
  `HALTED` — with the dealing restriction: `TRADING`, `TRADING+LONG_ONLY`,
  `TRADING+CLOSE_ONLY`, `CLOSED+LONG_ONLY`, … `getMarkets` is a 12 h cache; `getMarket`
  answers with the venue's current state.
  On a retail account most crypto CFDs are `LONG_ONLY` (364 of 545 on 2026-12-25); the
  venue rejects a short there asynchronously — the deal is accepted, then rejected with
  `rejectReason: LONG_ONLY`.
- A market whose lot is not one unit declares `quantityDenomination: contracts` with
  `contractSize` = the lot.

## Order model

**Entries**

| Normalized type | Venue |
|-----------------|-------|
| `market` | `POST /positions` |
| `limit`, `take_profit`, `take_profit_market` | a `LIMIT` working order |
| `stop`, `stop_market` | a `STOP` working order (fills at market when the level trades) |
| `gtd` (with `expireTime`) | `goodTillDate` on a pending order |

**Protection legs.** Orders sharing a `GroupID` form a bracket: the entry (its
non-reduce-only order) carries the group's reduce-only stop/take legs as the
`stopLevel`/`profitLevel` of the same venue call. One call means a refused level refuses
the entry too — no position is ever left unprotected — and the levels belong to the
position: they close it and disappear with it. There is no reduce-only on the venue and
no OCO, so this is the only shape in which a protective leg cannot outlive its position.

An attached level is listed by `getOrders` as a reduce-only order under a synthetic id:
`psl-<deal>` / `ptp-<deal>` for a position's stop / take level, `wsl-<deal>` / `wtp-<deal>`
for a pending entry's. `cancelOrders` and `modifyOrders` resolve those ids back to the
deal: clearing a level is the `PUT` that leaves it out (the venue resets every level a
`PUT` does not name, so the other one is re-sent). A leg whose deal is already gone — its
sibling fired — cancels as success.

A standalone reduce-only stop/take order attaches to the open position it protects (the
one opposite to the leg's side; `positionSide` narrows it); with none, or with several, it
fails.

**Closing.** A reduce-only `market` order closes the position running opposite to the
order's side. For the position's full size it deletes the deal. A smaller size needs a
netting account (an opposite deal reduces the position there); on a hedging account —
`hedgingMode: true`, where opposite deals open new positions — it is refused.

**Not supported by the venue** (undeclared: the host rejects such orders): `stop_limit`,
`take_profit_limit`, trailing stops, post-only, IOC/FOK, a trigger price source, quote
quantities, client order ids, close-position, hedge-mode position sides. A reduce-only
`limit` order (GLF's scale-out legs) is refused by the plugin: it could only be an
independent working order, which the venue would let open a reverse position once the
position it was meant to close is gone.

## Session and limits

- `POST /session` with the account email and the API key's password; the `CST` and
  `X-SECURITY-TOKEN` headers ride on every call. The session dies 10 minutes after the
  last REST call or streaming ping; the plugin logs in lazily on the first request and
  renews once on a 401.
- Declared as manifest limits: 10 requests/s per endpoint (requests carry their endpoint
  as the rate key), 1/s and 20 per 5 min for the login, 1,000/h for order placement; 30%
  of the budget is reserved for trading.
- The stream socket takes no headers: the session travels in every message. The host's
  application-level heartbeat is deliberately not used — the venue answers a `ping` with
  `destination: "ping"`, which the host's auto-reply would answer forever; a transport
  ping keeps the socket alive, and the plugin sends the authenticated session ping itself,
  riding on the quote traffic when the session has been quiet for four minutes.

## Measured venue behaviour (2026-12-25)

- `/prices`: oldest first; `to` is inclusive; with `from` + `to` + `max` the venue serves
  the **oldest** `max` candles of the window (forward fill); a window of exactly 1000
  candles is refused (`error.invalid.max.daterange`) — wider windows drop their end here.
- `ohlc.event` arrives once per bar, when it closes, once per price type (`bid`, `ask`);
  quote ticks arrive several times a second.
- Every write answers with a `dealReference`; `GET /confirms/{reference}` carries the
  verdict — usually on the first read. An entry's confirmation says `OPENED` with
  `level: 0` first; the plugin reads the fill price from the position.
- A `PUT` resets every level it does not name, and a pending order's expiry.
