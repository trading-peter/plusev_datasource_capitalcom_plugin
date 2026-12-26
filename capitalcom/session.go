package capitalcom

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	rt "github.com/plusev-terminal/go-plugin-common/v2/requester/types"
)

// session is one login. It stays valid for 10 minutes after the last REST
// call or streaming ping; call renews it reactively, on the first 401.
type session struct {
	cst           string
	token         string
	lastActivity  time.Time
	accountID     string
	currency      string
	timezone      float64
	trailingStops bool
}

// ensureSession logs in when there is no session yet.
func (c *Client) ensureSession() error {
	if c.session != nil {
		return nil
	}

	return c.login()
}

// login creates a session: POST /session with the account email as
// identifier and the API key's custom password as password. The tokens come
// back in the CST and X-SECURITY-TOKEN response headers.
//
// Budget: the venue allows one login per second and 20 per 5 minutes per
// API key (declared as manifest limits), so a login is never retried in a
// loop — a failed one is reported.
func (c *Client) login() error {
	if c.identifier == "" || c.apiKey == "" || c.apiPassword == "" {
		return errors.New("capital.com: login email, API key and API key password are required")
	}

	body, err := json.Marshal(sessionRequest{Identifier: c.identifier, Password: c.apiPassword})
	if err != nil {
		return fmt.Errorf("capital.com: failed to encode the session request: %w", err)
	}

	// No session headers on the login itself.
	req := &rt.Request{
		Method:  "POST",
		URL:     c.baseURL + "/api/v1/session",
		Headers: map[string]string{"X-CAP-API-KEY": c.apiKey, "Content-Type": "application/json"},
		Body:    body,
		RateKey: "/api/v1/session",
	}

	res, err := c.requester.Send(req, nil)
	if err != nil {
		return fmt.Errorf("capital.com: session request failed: %w", err)
	}

	if res.Status < 200 || res.Status >= 300 {
		return fmt.Errorf("capital.com: login failed (%s)", describe(res))
	}

	cst, token := res.Headers.Get("CST"), res.Headers.Get("X-Security-Token")
	if cst == "" || token == "" {
		return errors.New("capital.com: the login response carried no CST / X-SECURITY-TOKEN headers")
	}

	var sr sessionResponse
	_ = json.Unmarshal(res.Body, &sr)

	if host := strings.TrimSuffix(strings.TrimSpace(sr.StreamingHost), "/"); host != "" {
		c.streamingHost = host
	}

	c.session = &session{
		cst:           cst,
		token:         token,
		lastActivity:  now(),
		accountID:     sr.CurrentAccountID,
		currency:      sr.CurrencyIsoCode,
		timezone:      sr.TimezoneOffset,
		trailingStops: sr.TrailingStopsEnabled,
	}

	c.hedging = nil // the preference belongs to the session's account

	c.log.InfoWithData("capital.com session established", map[string]any{
		"environment": string(c.env),
		"accountId":   sr.CurrentAccountID,
		"currency":    sr.CurrencyIsoCode,
	})

	return nil
}

// logout ends the session (best effort; a session also dies on its own).
func (c *Client) logout() {
	s := c.session
	c.session = nil

	if s == nil {
		return
	}

	req := &rt.Request{
		Method:  "DELETE",
		URL:     c.baseURL + "/api/v1/session",
		Headers: map[string]string{"X-CAP-API-KEY": c.apiKey, "CST": s.cst, "X-SECURITY-TOKEN": s.token},
		RateKey: "/api/v1/session",
	}

	if _, err := c.requester.Send(req, nil); err != nil {
		c.log.WarnWithData("capital.com logout failed", map[string]any{"error": err.Error()})
	}
}

// call performs an authenticated JSON request. The session is created on
// demand and renewed once when the venue reports it expired — every other
// failure is returned as is, so a caller never sees a retry it did not ask
// for on a request that may have gone through.
func (c *Client) call(method, path string, query url.Values, body, out any) (*rt.Response, error) {
	if err := c.ensureSession(); err != nil {
		return nil, err
	}

	res, err := c.request(method, path, query, body, out)
	if err == nil {
		c.session.lastActivity = now()
		return res, nil
	}

	if !SessionExpired(err) {
		return res, err
	}

	c.log.InfoWithData("capital.com session expired, logging in again", map[string]any{"path": path})

	c.session = nil

	if loginErr := c.login(); loginErr != nil {
		return nil, loginErr
	}

	res, err = c.request(method, path, query, body, out)
	if err == nil {
		c.session.lastActivity = now()
	}

	return res, err
}

// request is one HTTP exchange: API key + session headers, rate bucket key,
// JSON decoding of 2xx bodies and APIError for everything else.
func (c *Client) request(method, path string, query url.Values, body, out any) (*rt.Response, error) {
	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}

	var payload []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("capital.com: failed to encode the %s %s request: %w", method, path, err)
		}

		payload = encoded
	}

	req := &rt.Request{
		Method:  method,
		URL:     target,
		Headers: map[string]string{"X-CAP-API-KEY": c.apiKey, "CST": c.session.cst, "X-SECURITY-TOKEN": c.session.token, "Content-Type": "application/json"},
		Body:    payload,
		RateKey: endpointKey(path),
	}

	res, err := c.requester.Send(req, nil)
	if err != nil {
		return nil, fmt.Errorf("capital.com: %s %s failed: %w", method, path, err)
	}

	if res.Status < 200 || res.Status >= 300 {
		return res, &APIError{Status: res.Status, Code: errorCode(res.Body)}
	}

	if out != nil && len(res.Body) > 0 {
		if err := json.Unmarshal(res.Body, out); err != nil {
			return res, fmt.Errorf("capital.com: failed to decode the %s %s response: %w", method, path, err)
		}
	}

	return res, nil
}

// errorCode pulls the errorCode out of an error body.
func errorCode(body []byte) string {
	var e struct {
		ErrorCode string `json:"errorCode"`
	}

	if err := json.Unmarshal(body, &e); err != nil {
		return ""
	}

	return strings.TrimSpace(e.ErrorCode)
}

// describe renders a failed response for an error message.
func describe(res *rt.Response) string {
	if code := errorCode(res.Body); code != "" {
		return code
	}

	return "HTTP " + strconv.Itoa(res.Status)
}

// endpointKey is the rate-limit bucket of a path: the venue budgets 10
// requests per second per ENDPOINT, so every /prices/{epic} shares one
// bucket and so does every /positions/{dealId}.
func endpointKey(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) >= 3 {
		return "/" + strings.Join(parts[:3], "/")
	}

	return path
}

// ── Confirmations ────────────────────────────────────────────────────────────

// Every write (place, amend, close, delete) answers with a dealReference and
// settles asynchronously; GET /confirms/{reference} carries the verdict. It
// was settled on the first read in every live measurement (2026-12-25,
// entries, closes, amends and deletes), so the first read comes immediately
// and a few spaced retries cover a slow one.
const (
	confirmAttempts    = 6
	confirmPollPause   = 300 * time.Millisecond
	confirmNotFoundErr = "error.not-found.dealReference"
)

// confirm reads a deal reference until the venue accepts or rejects it.
func (c *Client) confirm(dealReference string) (*confirm, error) {
	if strings.TrimSpace(dealReference) == "" {
		return nil, errors.New("capital.com: the venue returned no deal reference")
	}

	var last confirm

	for attempt := 1; ; attempt++ {
		_, err := c.call("GET", "/api/v1/confirms/"+url.PathEscape(dealReference), nil, nil, &last)
		if err == nil {
			switch last.DealStatus {
			case "ACCEPTED", "REJECTED":
				return &last, nil
			}

			c.log.DebugWithData("capital.com deal not settled yet", map[string]any{
				"dealReference": dealReference,
				"status":        last.Status,
				"dealStatus":    last.DealStatus,
			})
		} else {
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Code != confirmNotFoundErr {
				return nil, err
			}
		}

		if attempt >= confirmAttempts {
			return nil, fmt.Errorf("capital.com: deal %s did not settle after %d reads (last status %q)", dealReference, attempt, last.Status)
		}

		sleepFn(confirmPollPause)
	}
}

// accepted returns the confirm when the venue took the deal, and an error
// naming the venue's reason when it rejected it. A rejected deal still
// answers HTTP 200 — the verdict only exists in the confirmation.
func accepted(cf *confirm, err error) (*confirm, error) {
	if err != nil {
		return nil, err
	}

	if cf.DealStatus == "REJECTED" {
		reason := strings.TrimSpace(cf.RejectReason)
		if reason == "" {
			reason = "no reason given"
		}

		return nil, fmt.Errorf("capital.com rejected the deal: %s", reason)
	}

	return cf, nil
}

// ── Account preferences ──────────────────────────────────────────────────────

// HedgingMode reports whether the account hedges (several positions per
// market, opposite deals open new ones) instead of netting. Read once per
// session.
func (c *Client) HedgingMode() (bool, error) {
	if c.hedging != nil {
		return *c.hedging, nil
	}

	var prefs preferencesResponse
	if _, err := c.call("GET", "/api/v1/accounts/preferences", nil, nil, &prefs); err != nil {
		return false, err
	}

	c.hedging = &prefs.HedgingMode

	return prefs.HedgingMode, nil
}
