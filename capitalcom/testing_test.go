package capitalcom

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	rt "github.com/plusev-terminal/go-plugin-common/v2/requester/types"
)

// ── test doubles ─────────────────────────────────────────────────────────────

// capturedRequest is one request the client handed to the transport.
type capturedRequest struct {
	Method  string
	URL     string
	Body    string
	Headers map[string]string
	RateKey string
}

// fakeTransport answers every request through one closure and remembers
// what was asked.
type fakeTransport struct {
	calls  []capturedRequest
	handle func(req capturedRequest) *rt.Response
}

func (f *fakeTransport) Send(req *rt.Request, _ any) (*rt.Response, error) {
	captured := capturedRequest{Method: req.Method, URL: req.URL, Body: string(req.Body), Headers: req.Headers, RateKey: req.RateKey}
	f.calls = append(f.calls, captured)

	return f.handle(captured), nil
}

func (f *fakeTransport) count(method, path string) int {
	n := 0
	for _, c := range f.calls {
		if c.Method == method && strings.HasPrefix(c.URL, "https://api-capital.backend-capital.com"+path) {
			n++
		}
	}

	return n
}

func (f *fakeTransport) last(method, path string) *capturedRequest {
	for i := len(f.calls) - 1; i >= 0; i-- {
		c := f.calls[i]
		if c.Method == method && strings.HasPrefix(c.URL, "https://api-capital.backend-capital.com"+path) {
			return &f.calls[i]
		}
	}

	return nil
}

func jsonResponse(status int, body string, headers ...string) *rt.Response {
	h := http.Header{}
	for i := 0; i+1 < len(headers); i += 2 {
		h.Set(headers[i], headers[i+1])
	}

	return &rt.Response{Status: status, Headers: h, Body: []byte(body)}
}

// withClock pins the client's clock and makes sleeps advance it.
func withClock(t *testing.T, start time.Time) *time.Time {
	t.Helper()

	current := start
	oldNow, oldSleep := nowFn, sleepFn
	nowFn = func() time.Time { return current }
	sleepFn = func(d time.Duration) { current = current.Add(d) }
	t.Cleanup(func() { nowFn, sleepFn = oldNow, oldSleep })

	return &current
}

// testClient is a logged-in client on the fake transport: session "s1".
func testClient(t *testing.T, handle func(req capturedRequest) *rt.Response) (*Client, *fakeTransport) {
	t.Helper()

	transport := &fakeTransport{handle: handle}
	c := NewClient(transport, Options{})
	c.SetCredentials(Credentials{Identifier: "user@example.com", APIKey: "key", APIPassword: "secret"})
	c.session = &session{cst: "s1", token: "t1", accountID: "acc1", currency: "EUR", lastActivity: now()}

	return c, transport
}

func body(t *testing.T, raw string) map[string]any {
	t.Helper()

	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("request body is not JSON: %v (%s)", err, raw)
	}

	return m
}
