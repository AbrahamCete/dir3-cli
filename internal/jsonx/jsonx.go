// Package jsonx provides small strict JSON token helpers.
package jsonx

import (
	"errors"
	"strconv"
	"strings"
	"unicode"
)

// FoldKey folds a key the way encoding/json matches struct fields: every rune maps to the
// smallest member of its simple-folding orbit, so U+017F folds with "s" and U+212A with "k".
func FoldKey(key string) string {
	return strings.Map(func(r rune) rune {
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				return next
			}
			r = next
		}
	}, key)
}

func parseHex4(b []byte) (uint16, bool) {
	if len(b) != 4 {
		return 0, false
	}
	var v uint16
	for i := 0; i < 4; i++ {
		c := b[i]
		var d uint16
		switch {
		case c >= '0' && c <= '9':
			d = uint16(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint16(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = uint16(c-'A') + 10
		default:
			return 0, false
		}
		v = (v << 4) | d
	}
	return v, true
}

func isWS(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

// TrimWS trims RFC 8259 JSON whitespace.
func TrimWS(b []byte) []byte {
	start := 0
	for start < len(b) && isWS(b[start]) {
		start++
	}
	end := len(b)
	for end > start && isWS(b[end-1]) {
		end--
	}
	return b[start:end]
}

// HasUnpairedSurrogateEscape reports whether raw contains a \uD800-\uDFFF sequence
// that is not a valid high+low surrogate pair.
func HasUnpairedSurrogateEscape(raw []byte) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' || i+1 >= len(raw) {
			continue
		}
		if raw[i+1] != 'u' {
			i++
			continue
		}
		if i+6 > len(raw) {
			return true
		}
		u, ok := parseHex4(raw[i+2 : i+6])
		if !ok {
			return true
		}
		if u >= 0xD800 && u <= 0xDBFF {
			if i+12 > len(raw) || raw[i+6] != '\\' || raw[i+7] != 'u' {
				return true
			}
			u2, ok2 := parseHex4(raw[i+8 : i+12])
			if !ok2 || u2 < 0xDC00 || u2 > 0xDFFF {
				return true
			}
			i += 11
			continue
		}
		if u >= 0xDC00 && u <= 0xDFFF {
			return true
		}
		i += 5
	}
	return false
}

// ParseExactJSONInt64 accepts only an RFC 8259 integer token (no fraction/exponent,
// no leading zeros) that fits int64.
func ParseExactJSONInt64(raw []byte) (int64, error) {
	b := TrimWS(raw)
	if len(b) == 0 {
		return 0, errors.New("empty JSON integer")
	}
	i := 0
	if b[0] == '-' {
		i = 1
		if len(b) == 1 {
			return 0, errors.New("invalid JSON integer")
		}
	}
	if b[i] == '0' {
		if len(b) != i+1 {
			return 0, errors.New("invalid JSON integer")
		}
	} else if b[i] < '1' || b[i] > '9' {
		return 0, errors.New("invalid JSON integer")
	}
	for j := i + 1; j < len(b); j++ {
		if b[j] < '0' || b[j] > '9' {
			return 0, errors.New("invalid JSON integer")
		}
	}
	v, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil {
		return 0, errors.New("JSON integer out of range")
	}
	return v, nil
}
