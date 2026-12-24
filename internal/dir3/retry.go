package dir3

import (
	"net/http"
	"strconv"
	"time"

	"github.com/AbrahamCete/dir3-cli/internal/safe"
)

const (
	maxRetryAfterSecs    = 5
	maxRetryAfterDelay   = time.Duration(maxRetryAfterSecs) * time.Second
	maxRetryAfterHintLen = 64
)

func trimHTTPOWS(s string) string {
	start := 0
	for start < len(s) && (s[start] == ' ' || s[start] == '\t') {
		start++
	}
	end := len(s)
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t') {
		end--
	}
	return s[start:end]
}

func isPrintableASCIIOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseRetryAfterHeaders inspects all Retry-After values per RFC 9110 §10.2.3.
// Absent header retries with the default delay. Present blank, conflicting, malformed,
// int64-overflowing, negative, or >5s values fail closed with zero retries.
func parseRetryAfterHeaders(values []string, now time.Time) (hint string, wait time.Duration, ok bool, present bool) {
	if len(values) == 0 {
		return "", 0, true, false
	}
	normalized := make([]string, 0, len(values))
	var first string
	for i, raw := range values {
		v := trimHTTPOWS(raw)
		if v == "" {
			return "", -1, false, true
		}
		if i == 0 {
			first = v
		} else if v != first {
			return "", -1, false, true
		}
		normalized = append(normalized, v)
	}
	val := normalized[0]
	if len(val) > maxRetryAfterHintLen || !isPrintableASCIIOnly(val) || safe.HasInvalidInput(val) {
		return "", -1, false, true
	}
	if isAllASCIIDigits(val) {
		secs, err := strconv.ParseInt(val, 10, 64)
		if err != nil {
			// Overflow or invalid int64: fail closed before any time.Duration conversion.
			return val, -1, false, true
		}
		if secs < 0 || secs > maxRetryAfterSecs {
			return val, -1, false, true
		}
		return val, time.Duration(secs) * time.Second, true, true
	}
	if t, err := http.ParseTime(val); err == nil {
		d := t.Sub(now)
		if d < 0 {
			return val, 0, true, true
		}
		if d > maxRetryAfterDelay {
			return val, -1, false, true
		}
		return val, d, true, true
	}
	return "", -1, false, true
}
