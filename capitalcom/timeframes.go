package capitalcom

import (
	"fmt"
	"strconv"

	tt "github.com/plusev-terminal/go-plugin-common/v2/trading"
)

// Candle window limits of GET /prices: max is capped at 1000 candles and
// defaults (when omitted) to 10 on the venue's side — the plugin always
// sends it.
const (
	MaxLimit     = 1000
	DefaultLimit = 200
)

// candleResolutions are the timeframes this plugin vouches, each mapped onto
// the venue's resolution name. GetTimeframes offers exactly this list, and
// both getOHLCV and ohlcvStream must serve every entry of it.
//
// Measured against the live API (2026-12-25): MINUTE, MINUTE_2, MINUTE_5,
// MINUTE_15, MINUTE_30, HOUR, HOUR_2, HOUR_4, DAY and WEEK are accepted by
// /prices and by OHLCMarketData.subscribe; MINUTE_3, MINUTE_10, HOUR_3,
// HOUR_6, HOUR_12 and MONTH answer error.invalid.resolution.
var candleResolutions = []struct {
	tf         tt.Timeframe
	resolution string
}{
	{tt.Timeframe{Value: 1, Unit: tt.Minutes}, "MINUTE"},
	{tt.Timeframe{Value: 2, Unit: tt.Minutes}, "MINUTE_2"},
	{tt.Timeframe{Value: 5, Unit: tt.Minutes}, "MINUTE_5"},
	{tt.Timeframe{Value: 15, Unit: tt.Minutes}, "MINUTE_15"},
	{tt.Timeframe{Value: 30, Unit: tt.Minutes}, "MINUTE_30"},
	{tt.Timeframe{Value: 1, Unit: tt.Hours}, "HOUR"},
	{tt.Timeframe{Value: 2, Unit: tt.Hours}, "HOUR_2"},
	{tt.Timeframe{Value: 4, Unit: tt.Hours}, "HOUR_4"},
	{tt.Timeframe{Value: 1, Unit: tt.Days}, "DAY"},
	{tt.Timeframe{Value: 1, Unit: tt.Weeks}, "WEEK"},
}

// GetTimeframes returns the supported candle resolutions.
func (c *Client) GetTimeframes() []tt.Timeframe {
	out := make([]tt.Timeframe, 0, len(candleResolutions))
	for _, r := range candleResolutions {
		out = append(out, r.tf)
	}

	return out
}

// ResolutionForTimeframe maps a contract timeframe ("1m" … "1W") onto the
// venue's resolution name and the bar duration in seconds.
func ResolutionForTimeframe(timeframe string) (string, int64, error) {
	tf, err := tt.TimeframeFromString(timeframe)
	if err != nil {
		return "", 0, fmt.Errorf("invalid timeframe %q: %w", timeframe, err)
	}

	key := tf.String()
	for _, r := range candleResolutions {
		if r.tf.String() == key {
			return r.resolution, int64(tf.ToMinutes()) * 60, nil
		}
	}

	return "", 0, fmt.Errorf("timeframe %s is not offered by Capital.com (supported: %s)", key, SupportedTimeframes())
}

// SupportedTimeframes lists the vouched timeframes, for error messages.
func SupportedTimeframes() string {
	out := ""
	for i, r := range candleResolutions {
		if i > 0 {
			out += ", "
		}

		out += r.tf.String()
	}

	return out
}

// parseFloat is the contract's string-number parser.
func parseFloat(s string) (float64, error) {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", s)
	}

	return f, nil
}
