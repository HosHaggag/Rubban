package server

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"unicode/utf8"
)

// The watch socket sends decoded API objects (maps, slices, strings and json.Number) by the
// thousand. encoding/json walks them through reflection and sorts every map's keys, which costs
// about 30 µs and 360 allocations per pod. appendJSON writes the same value types directly into
// one buffer, in map iteration order (JSON objects are unordered and the UI never depends on key
// order), and leaves anything else to encoding/json. Output is identical to encoding/json with
// HTML escaping off, up to key order.

// encodeMessage serialises one socket message without HTML escaping.
func encodeMessage(v any) ([]byte, error) {
	return appendMessage(make([]byte, 0, 4096), v)
}

// appendMessage serialises v into buf (reusing its capacity) and returns the encoded message. The
// socket writer passes the same buffer for every message, so a 2,000-pod snapshot does not
// allocate a fresh megabyte per chunk.
func appendMessage(buf []byte, v any) ([]byte, error) {
	buf = buf[:0]
	out, ok := appendJSON(buf, v)
	if ok {
		return out, nil
	}
	var std bytes.Buffer
	enc := json.NewEncoder(&std)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return append(buf, bytes.TrimRight(std.Bytes(), "\n")...), nil
}

// appendJSON appends v as JSON. It returns false (and the buffer as it was) when v holds a type it
// does not handle, so the caller can fall back to encoding/json for the whole value.
func appendJSON(buf []byte, v any) ([]byte, bool) {
	switch t := v.(type) {
	case nil:
		return append(buf, "null"...), true
	case bool:
		if t {
			return append(buf, "true"...), true
		}
		return append(buf, "false"...), true
	case string:
		return appendString(buf, t), true
	case json.Number:
		// A Number produced by the decoder is a valid literal; anything else goes through encoding/json.
		if t == "" || !validNumber(string(t)) {
			return buf, false
		}
		return append(buf, t...), true
	case int:
		return strconv.AppendInt(buf, int64(t), 10), true
	case int64:
		return strconv.AppendInt(buf, t, 10), true
	case float64:
		return appendFloat(buf, t)
	case map[string]any:
		return appendObject(buf, t)
	case []any:
		buf = append(buf, '[')
		for i, item := range t {
			if i > 0 {
				buf = append(buf, ',')
			}
			var ok bool
			if buf, ok = appendJSON(buf, item); !ok {
				return buf, false
			}
		}
		return append(buf, ']'), true
	case []map[string]any:
		buf = append(buf, '[')
		for i, item := range t {
			if i > 0 {
				buf = append(buf, ',')
			}
			var ok bool
			if buf, ok = appendObject(buf, item); !ok {
				return buf, false
			}
		}
		return append(buf, ']'), true
	case []string:
		buf = append(buf, '[')
		for i, item := range t {
			if i > 0 {
				buf = append(buf, ',')
			}
			buf = appendString(buf, item)
		}
		return append(buf, ']'), true
	}
	return buf, false
}

func appendObject(buf []byte, m map[string]any) ([]byte, bool) {
	if m == nil {
		return append(buf, "null"...), true
	}
	buf = append(buf, '{')
	first := true
	for k, v := range m {
		if !first {
			buf = append(buf, ',')
		}
		first = false
		buf = appendString(buf, k)
		buf = append(buf, ':')
		var ok bool
		if buf, ok = appendJSON(buf, v); !ok {
			return buf, false
		}
	}
	return append(buf, '}'), true
}

// appendFloat formats like encoding/json: plain decimal unless very small or very large, no "+" in
// exponents and no leading zero in two-digit exponents. NaN and Inf are not valid JSON.
func appendFloat(buf []byte, f float64) ([]byte, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return buf, false
	}
	abs := math.Abs(f)
	format := byte('f')
	if abs != 0 && (abs < 1e-6 || abs >= 1e21) {
		format = 'e'
	}
	start := len(buf)
	buf = strconv.AppendFloat(buf, f, format, -1, 64)
	if format == 'e' {
		// "1e-07" -> "1e-7"
		n := len(buf)
		if n-start >= 4 && buf[n-4] == 'e' && buf[n-3] == '-' && buf[n-2] == '0' {
			buf[n-2] = buf[n-1]
			buf = buf[:n-1]
		}
	}
	return buf, true
}

const hexDigits = "0123456789abcdef"

// plainASCII marks the bytes a JSON string carries unescaped: printable ASCII except the quote
// and the backslash (DEL, 0x7f, is not escaped by encoding/json either).
var plainASCII = func() (t [256]bool) {
	for b := 0x20; b < utf8.RuneSelf; b++ {
		t[b] = b != '"' && b != '\\'
	}
	return t
}()

// appendString writes s as a JSON string the way encoding/json does with HTML escaping off:
// quotes, backslashes and control characters escaped, invalid UTF-8 replaced by U+FFFD, and
// U+2028 / U+2029 escaped for scripts that embed JSON.
func appendString(buf []byte, s string) []byte {
	buf = append(buf, '"')
	start := 0
	for i := 0; i < len(s); {
		// Runs of plain ASCII, the common case, are skipped in one tight loop.
		for i < len(s) && plainASCII[s[i]] {
			i++
		}
		if i == len(s) {
			break
		}
		b := s[i]
		if b < utf8.RuneSelf {
			buf = append(buf, s[start:i]...)
			switch b {
			case '"', '\\':
				buf = append(buf, '\\', b)
			case '\b':
				buf = append(buf, '\\', 'b')
			case '\f':
				buf = append(buf, '\\', 'f')
			case '\n':
				buf = append(buf, '\\', 'n')
			case '\r':
				buf = append(buf, '\\', 'r')
			case '\t':
				buf = append(buf, '\\', 't')
			default:
				buf = append(buf, '\\', 'u', '0', '0', hexDigits[b>>4], hexDigits[b&0xF])
			}
			i++
			start = i
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			buf = append(buf, s[start:i]...)
			buf = append(buf, '\\', 'u', 'f', 'f', 'f', 'd')
			i += size
			start = i
			continue
		}
		if r == 0x2028 || r == 0x2029 {
			buf = append(buf, s[start:i]...)
			buf = append(buf, '\\', 'u', '2', '0', '2', hexDigits[r&0xF])
			i += size
			start = i
			continue
		}
		i += size
	}
	buf = append(buf, s[start:]...)
	return append(buf, '"')
}

// validNumber reports whether s is a JSON number literal (the check encoding/json applies to json.Number).
func validNumber(s string) bool {
	i := 0
	if s[i] == '-' {
		i++
		if i == len(s) {
			return false
		}
	}
	switch {
	case s[i] == '0':
		i++
	case '1' <= s[i] && s[i] <= '9':
		for i < len(s) && '0' <= s[i] && s[i] <= '9' {
			i++
		}
	default:
		return false
	}
	if i < len(s) && s[i] == '.' {
		i++
		if i == len(s) || s[i] < '0' || s[i] > '9' {
			return false
		}
		for i < len(s) && '0' <= s[i] && s[i] <= '9' {
			i++
		}
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		if i == len(s) || s[i] < '0' || s[i] > '9' {
			return false
		}
		for i < len(s) && '0' <= s[i] && s[i] <= '9' {
			i++
		}
	}
	return i == len(s)
}
