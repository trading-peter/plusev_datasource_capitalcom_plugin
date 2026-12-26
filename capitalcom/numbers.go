package capitalcom

import (
	"math"
	"strconv"
	"strings"
)

// The venue speaks JSON numbers; the contract speaks strings. num renders the
// shortest decimal that reads back as the same float — never exponent
// notation, which the venue itself uses for small steps (tickSize 1E-8).
func num(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// numPtr is num for an optional venue number; absent is the empty string.
func numPtr(f *float64) string {
	if f == nil {
		return ""
	}

	return num(*f)
}

// money renders a derived amount — a difference of venue numbers — without
// float noise: 9.2 − 7.2 must read "2", not "1.9999999999999991".
func money(f float64) string {
	return num(math.Round(f*1e8) / 1e8)
}

// maxDecimals caps the derived precision of absurdly fine steps.
const maxDecimals = 12

// decimalsOf counts the fractional digits of a step ("0.001" → 3, "5" → 0).
// A step in exponent notation is normalized first.
func decimalsOf(step string) int {
	step = strings.TrimSpace(step)
	if step == "" {
		return 0
	}

	if strings.ContainsAny(step, "eE") {
		if f, err := strconv.ParseFloat(step, 64); err == nil {
			step = num(f)
		}
	}

	dot := strings.IndexByte(step, '.')
	if dot < 0 {
		return 0
	}

	frac := strings.TrimRight(step[dot+1:], "0")
	if len(frac) > maxDecimals {
		return maxDecimals
	}

	return len(frac)
}

// parseDealID splits a synthetic protection-leg id into the deal id of the
// position (or pending order) it belongs to and which level it names. ok is
// false for a plain venue deal id.
func parseDealID(id string) (dealID, level string, pending, ok bool) {
	switch {
	case strings.HasPrefix(id, stopLegPrefix):
		return strings.TrimPrefix(id, stopLegPrefix), "stop", false, true
	case strings.HasPrefix(id, takeLegPrefix):
		return strings.TrimPrefix(id, takeLegPrefix), "take", false, true
	case strings.HasPrefix(id, orderStopPrefix):
		return strings.TrimPrefix(id, orderStopPrefix), "stop", true, true
	case strings.HasPrefix(id, orderTakePrefix):
		return strings.TrimPrefix(id, orderTakePrefix), "take", true, true
	}

	return id, "", false, false
}

// protectionLegID builds the synthetic id of an attached stop or take level.
func protectionLegID(level, dealID string, pending bool) string {
	switch {
	case level == "stop" && pending:
		return orderStopPrefix + dealID
	case level == "stop":
		return stopLegPrefix + dealID
	case pending:
		return orderTakePrefix + dealID
	}

	return takeLegPrefix + dealID
}
