package capitalcom

import (
	"strings"
	"testing"
)

// The charts picker renders exactly what GetTimeframes vouches, so every
// entry must resolve to a resolution both /prices and the OHLC stream accept.
func TestEveryVouchedTimeframeResolves(t *testing.T) {
	for _, tf := range (&Client{}).GetTimeframes() {
		resolution, seconds, err := ResolutionForTimeframe(tf.String())
		if err != nil {
			t.Fatalf("vouched timeframe %s does not resolve: %v", tf.String(), err)
		}

		if resolution == "" || seconds == 0 {
			t.Fatalf("vouched timeframe %s resolved to %q / %ds", tf.String(), resolution, seconds)
		}
	}
}

func TestResolutionForTimeframe(t *testing.T) {
	cases := map[string]string{
		"1m": "MINUTE", "2m": "MINUTE_2", "5m": "MINUTE_5", "15m": "MINUTE_15", "30m": "MINUTE_30",
		"1h": "HOUR", "2h": "HOUR_2", "4h": "HOUR_4", "1D": "DAY", "1W": "WEEK",
	}

	for in, want := range cases {
		got, seconds, err := ResolutionForTimeframe(in)
		if err != nil || got != want {
			t.Fatalf("%s → %q, %d, %v; want %q", in, got, seconds, err, want)
		}
	}

	// the venue refuses these (error.invalid.resolution, measured 2026-12-25)
	for _, in := range []string{"3m", "10m", "6h", "12h", "1M", "nonsense"} {
		if _, _, err := ResolutionForTimeframe(in); err == nil {
			t.Fatalf("%s resolved; the venue has no such resolution", in)
		}
	}

	if _, _, err := ResolutionForTimeframe("6h"); err == nil || !strings.Contains(err.Error(), "6h") || !strings.Contains(err.Error(), "4h") {
		t.Fatalf("the error must name the timeframe and the supported list: %v", err)
	}
}

func TestDecimalsOf(t *testing.T) {
	cases := map[string]int{"0.001": 3, "5": 0, "1E-8": 8, "0.00000001": 8, "": 0, "0.10": 1, "1.5": 1}
	for in, want := range cases {
		if got := decimalsOf(in); got != want {
			t.Fatalf("decimalsOf(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestNum(t *testing.T) {
	cases := map[float64]string{0.0001: "0.0001", 1e-8: "0.00000001", 49847: "49847", 0.130087: "0.130087"}
	for in, want := range cases {
		if got := num(in); got != want {
			t.Fatalf("num(%v) = %q, want %q", in, got, want)
		}
	}
}
