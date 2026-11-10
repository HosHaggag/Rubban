package server

import (
	"bytes"
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/live"
)

// stdEncode is what encodeMessage did before: encoding/json without HTML escaping.
func stdEncode(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

func decodeAny(t *testing.T, data []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("invalid JSON %q: %v", data, err)
	}
	return v
}

func TestEncodeMessageMatchesEncodingJSONForWatchMessages(t *testing.T) {
	items := benchPodItems(60)
	messages := []any{
		kobj.Obj{"type": "status", "state": "live", "message": "Receiving live updates", "attempt": 3},
		kobj.Obj{"type": "reset"},
		kobj.Obj{"type": "items", "items": items[:watchChunk/10]},
		kobj.Obj{"type": "synced", "resourceVersion": "12345", "count": len(items)},
		kobj.Obj{"type": "changes", "upserts": items[:7], "deletes": []string{"a", "b/c"}},
		kobj.Obj{"type": "changes", "upserts": []live.Object{}, "deletes": []string{}},
		kobj.Obj{"type": "error", "error": "boom <script>&", "status": 502, "code": "credentials", "plugin": "gke-gcloud-auth-plugin"},
	}
	for _, m := range messages {
		got, err := encodeMessage(m)
		if err != nil {
			t.Fatal(err)
		}
		want := stdEncode(t, m)
		if !reflect.DeepEqual(decodeAny(t, got), decodeAny(t, want)) {
			t.Fatalf("encodings differ\n got: %s\nwant: %s", got, want)
		}
	}
}

func TestEncodeMessageStringsByteForByte(t *testing.T) {
	cases := []string{
		"", "plain", `quote " and backslash \`, "tab\t newline\n return\r backspace\b formfeed\f",
		"control \x00 \x1f \x7f", "html <b>&amp;</b> 'q'", "unicode é ✓ 日本 😀", "line sep \u2028 para \u2029",
		"invalid \xff\xfe utf8", "trailing\\", strings.Repeat("x", 5000),
	}
	for _, s := range cases {
		got, err := encodeMessage(s)
		if err != nil {
			t.Fatal(err)
		}
		if want := stdEncode(t, s); !bytes.Equal(got, want) {
			t.Errorf("string %q:\n got %s\nwant %s", s, got, want)
		}
	}
}

func TestEncodeMessageScalars(t *testing.T) {
	cases := []any{nil, true, false, 0, 42, -7, int64(1) << 40, 1.5, 0.0, -2.25, 1e21, 1e-7, 123456789.0, 1e20, 5e-324, math.MaxFloat64,
		json.Number("12"), json.Number("-0.5e+3"), json.Number("1E5"), []string{}, []any{1, "a", nil, true}, map[string]any(nil), map[string]any{}}
	for _, v := range cases {
		got, err := encodeMessage(v)
		if err != nil {
			t.Fatal(err)
		}
		if want := stdEncode(t, v); !bytes.Equal(got, want) {
			t.Errorf("%T %v:\n got %s\nwant %s", v, v, got, want)
		}
	}
}

func TestEncodeMessageFallsBackForOtherTypes(t *testing.T) {
	type custom struct {
		Name string `json:"name"`
		N    int    `json:"n"`
	}
	v := kobj.Obj{"type": "custom", "value": custom{"x", 2}, "list": []custom{{"y", 3}}, "num": json.Number("not-a-number"), "f32": float32(1.5)}
	got, err := encodeMessage(v)
	if err == nil {
		// json.Number("not-a-number") is rejected by encoding/json too; drop it and compare the rest.
		t.Fatalf("expected an error for an invalid json.Number, got %s", got)
	}
	delete(v, "num")
	got, err = encodeMessage(v)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decodeAny(t, got), decodeAny(t, stdEncode(t, v))) {
		t.Fatalf("fallback encoding differs: %s", got)
	}
	for _, bad := range []any{math.NaN(), math.Inf(1), kobj.Obj{"x": math.Inf(-1)}} {
		if _, err := encodeMessage(bad); err == nil {
			t.Errorf("%v: expected an error", bad)
		}
	}
}
