package capitalcom

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	rt "github.com/plusev-terminal/go-plugin-common/v2/requester/types"
)

const loginOK = `{"accountType":"CFD","currencyIsoCode":"EUR","currentAccountId":"acc1","streamingHost":"wss://api-streaming-capital.backend-capital.com/","timezoneOffset":1}`

func loginResponse() *rt.Response {
	return jsonResponse(200, loginOK, "CST", "cst-abc", "X-Security-Token", "tok-xyz")
}

// A fresh client has no session: the first call logs in, then sends the
// request with the tokens.
func TestCallLogsInLazily(t *testing.T) {
	withClock(t, time.Date(2026, 12, 25, 23, 0, 0, 0, time.UTC))

	c, transport := testClient(t, func(req capturedRequest) *rt.Response {
		switch {
		case req.Method == "POST" && strings.HasSuffix(req.URL, "/api/v1/session"):
			return loginResponse()
		case req.Method == "GET" && strings.HasSuffix(req.URL, "/api/v1/accounts"):
			return jsonResponse(200, `{"accounts":[{"accountId":"acc1","status":"ENABLED","accountType":"CFD","preferred":true,"balance":{"balance":9.2,"deposit":9.2,"profitLoss":0,"available":9.2},"currency":"EUR","symbol":"€"}]}`)
		}

		t.Fatalf("unexpected request %s %s", req.Method, req.URL)
		return nil
	})
	c.session = nil

	a, err := c.CurrentAccount()
	if err != nil {
		t.Fatal(err)
	}

	if a == nil || a.AccountID != "acc1" || a.Balance.Balance != 9.2 {
		t.Fatalf("account: %+v", a)
	}

	if len(transport.calls) != 2 || transport.calls[0].Method != "POST" {
		t.Fatalf("login must precede the request: %+v", transport.calls)
	}

	login := transport.calls[0]
	if login.Headers["X-CAP-API-KEY"] != "key" || login.Headers["CST"] != "" {
		t.Fatalf("the login carries the API key and no session: %v", login.Headers)
	}

	if !strings.Contains(login.Body, `"identifier":"user@example.com"`) || !strings.Contains(login.Body, `"password":"secret"`) {
		t.Fatalf("login body: %s", login.Body)
	}

	data := transport.calls[1]
	if data.Headers["CST"] != "cst-abc" || data.Headers["X-SECURITY-TOKEN"] != "tok-xyz" || data.Headers["X-CAP-API-KEY"] != "key" {
		t.Fatalf("data request headers: %v", data.Headers)
	}

	if c.streamingHost != "wss://api-streaming-capital.backend-capital.com" || c.session.accountID != "acc1" {
		t.Fatalf("session: %+v host %s", c.session, c.streamingHost)
	}
}

// The session dies after 10 idle minutes: one 401, one fresh login, one
// retry — and never a loop.
func TestCallRenewsExpiredSessionOnce(t *testing.T) {
	withClock(t, time.Date(2026, 12, 25, 23, 0, 0, 0, time.UTC))

	logins, reads := 0, 0
	c, _ := testClient(t, func(req capturedRequest) *rt.Response {
		switch {
		case req.Method == "POST" && strings.HasSuffix(req.URL, "/api/v1/session"):
			logins++
			return loginResponse()
		case req.Method == "GET" && strings.HasSuffix(req.URL, "/api/v1/accounts"):
			reads++
			if reads == 1 {
				return jsonResponse(401, `{"errorCode":"error.invalid.session.token"}`)
			}

			return jsonResponse(200, `{"accounts":[]}`)
		}

		return jsonResponse(500, `{}`)
	})

	if _, err := c.CurrentAccount(); err != nil {
		t.Fatal(err)
	}

	if logins != 1 || reads != 2 {
		t.Fatalf("one re-login and one retry expected: logins=%d reads=%d", logins, reads)
	}

	if c.session.cst != "cst-abc" {
		t.Fatalf("the renewed session must be in use: %+v", c.session)
	}
}

func TestCallStopsWhenTheRenewedSessionIsRefusedToo(t *testing.T) {
	c, transport := testClient(t, func(req capturedRequest) *rt.Response {
		if req.Method == "POST" {
			return loginResponse()
		}

		return jsonResponse(401, `{"errorCode":"error.security.session-expired"}`)
	})

	_, err := c.CurrentAccount()
	if err == nil || !SessionExpired(err) {
		t.Fatalf("the second refusal must surface: %v", err)
	}

	if transport.count("POST", "/api/v1/session") != 1 || transport.count("GET", "/api/v1/accounts") != 2 {
		t.Fatalf("no retry loop: %+v", transport.calls)
	}
}

func TestCallDoesNotRetryOtherErrors(t *testing.T) {
	c, transport := testClient(t, func(req capturedRequest) *rt.Response {
		return jsonResponse(400, `{"errorCode":"error.not-found.dealId"}`)
	})

	_, err := c.Position("nope")
	if !NotFound(err) || transport.count("GET", "/api/v1/positions/nope") != 1 {
		t.Fatalf("a plain refusal is returned as is: %v (%+v)", err, transport.calls)
	}
}

func TestLoginFailureIsReported(t *testing.T) {
	c, _ := testClient(t, func(req capturedRequest) *rt.Response {
		return jsonResponse(401, `{"errorCode":"error.invalid.details"}`)
	})
	c.session = nil

	_, err := c.CurrentAccount()
	if err == nil || !strings.Contains(err.Error(), "error.invalid.details") {
		t.Fatalf("the venue's reason must reach the caller: %v", err)
	}

	if c.session != nil {
		t.Fatal("a failed login must not leave a session behind")
	}
}

func TestLoginNeedsEveryCredential(t *testing.T) {
	c, transport := testClient(t, func(req capturedRequest) *rt.Response { return loginResponse() })
	c.SetCredentials(Credentials{Identifier: "user@example.com"}) // API key and password gone
	c.session = nil

	if _, err := c.CurrentAccount(); err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("incomplete credentials must fail clearly: %v", err)
	}

	if len(transport.calls) != 0 {
		t.Fatal("no request without credentials")
	}
}

// The confirmation is usually settled on the first read; a not-found or an
// unsettled one is re-read a few times; a rejection names the venue's reason.
func TestConfirm(t *testing.T) {
	clock := withClock(t, time.Date(2026, 12, 25, 23, 0, 0, 0, time.UTC))

	t.Run("settled on the first read", func(t *testing.T) {
		c, transport := testClient(t, func(req capturedRequest) *rt.Response {
			return jsonResponse(200, `{"status":"OPEN","dealStatus":"ACCEPTED","dealId":"d1","affectedDeals":[{"dealId":"d2","status":"OPENED"}],"level":0,"size":0.0001,"direction":"BUY"}`)
		})

		cf, err := c.confirm("o_1")
		if err != nil || cf.DealStatus != "ACCEPTED" || openedDealID(cf) != "d2" {
			t.Fatalf("confirm: %+v %v", cf, err)
		}

		if transport.count("GET", "/api/v1/confirms/o_1") != 1 {
			t.Fatal("one read expected")
		}
	})

	t.Run("not found, then settled", func(t *testing.T) {
		*clock = time.Date(2026, 12, 25, 23, 0, 0, 0, time.UTC)
		reads := 0
		c, _ := testClient(t, func(req capturedRequest) *rt.Response {
			reads++
			if reads == 1 {
				return jsonResponse(404, `{"errorCode":"error.not-found.dealReference"}`)
			}

			return jsonResponse(200, `{"status":"OPEN","dealStatus":"ACCEPTED"}`)
		})

		if _, err := c.confirm("o_2"); err != nil {
			t.Fatal(err)
		}

		if !clock.After(time.Date(2026, 12, 25, 23, 0, 0, 0, time.UTC)) {
			t.Fatal("reads must be spaced")
		}
	})

	t.Run("rejected names the reason", func(t *testing.T) {
		c, _ := testClient(t, func(req capturedRequest) *rt.Response {
			return jsonResponse(200, `{"status":"DELETED","dealStatus":"REJECTED","rejectReason":"LONG_ONLY","affectedDeals":[]}`)
		})

		_, err := accepted(c.confirm("o_3"))
		if err == nil || !strings.Contains(err.Error(), "LONG_ONLY") {
			t.Fatalf("rejection: %v", err)
		}
	})

	t.Run("gives up after the last read", func(t *testing.T) {
		*clock = time.Date(2026, 12, 25, 23, 0, 0, 0, time.UTC)
		c, transport := testClient(t, func(req capturedRequest) *rt.Response {
			return jsonResponse(200, `{"status":"PENDING","dealStatus":"PENDING"}`)
		})

		_, err := c.confirm("o_4")
		if err == nil || !strings.Contains(err.Error(), "did not settle") {
			t.Fatalf("unsettled: %v", err)
		}

		if transport.count("GET", "/api/v1/confirms/o_4") != confirmAttempts {
			t.Fatalf("exactly %d reads expected, got %d", confirmAttempts, transport.count("GET", "/api/v1/confirms/o_4"))
		}
	})
}

// The user can switch hedging on at the venue between two closes: the mode
// is read on every call, never kept for the session.
func TestHedgingModeIsReadEveryTime(t *testing.T) {
	hedging := false
	c, transport := testClient(t, func(req capturedRequest) *rt.Response {
		return jsonResponse(200, fmt.Sprintf(`{"hedgingMode":%v,"leverages":{}}`, hedging))
	})

	for i := range 3 {
		hedging = i%2 == 1

		if got, err := c.HedgingMode(); err != nil || got != hedging {
			t.Fatalf("read %d: hedging %v, want %v (%v)", i, got, hedging, err)
		}
	}

	if transport.count("GET", "/api/v1/accounts/preferences") != 3 {
		t.Fatal("the preference must be read on every call")
	}
}

func TestEndpointKey(t *testing.T) {
	cases := map[string]string{
		"/api/v1/prices/BTCUSD":        "/api/v1/prices",
		"/api/v1/prices/ETHUSD":        "/api/v1/prices",
		"/api/v1/positions/deal-1":     "/api/v1/positions",
		"/api/v1/workingorders":        "/api/v1/workingorders",
		"/api/v1/confirms/o_abc":       "/api/v1/confirms",
		"/api/v1/accounts/preferences": "/api/v1/accounts",
		"/api/v1/session":              "/api/v1/session",
	}

	for path, want := range cases {
		if got := endpointKey(path); got != want {
			t.Fatalf("endpointKey(%s) = %s, want %s", path, got, want)
		}
	}
}

func TestSessionExpiredAndNotFound(t *testing.T) {
	if !SessionExpired(&APIError{Status: 401, Code: "error.security.unauthorized"}) || SessionExpired(errors.New("x")) {
		t.Fatal("session-expired classification")
	}

	if !NotFound(&APIError{Status: 404, Code: "error.not-found.dealId"}) || NotFound(&APIError{Code: "error.not-found.dealReference"}) {
		t.Fatal("not-found classification")
	}
}

func TestParseEnvironment(t *testing.T) {
	if ParseEnvironment("") != EnvLive || ParseEnvironment("DEMO") != EnvDemo || ParseEnvironment("demo") != EnvDemo || ParseEnvironment("LIVE") != EnvLive {
		t.Fatal("environment parsing")
	}

	if EnvDemo.BaseURL() != "https://demo-api-capital.backend-capital.com" || EnvLive.BaseURL() != "https://api-capital.backend-capital.com" {
		t.Fatal("base URLs")
	}
}
