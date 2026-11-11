package textutil

import (
	"encoding/json"
	"math"
	"testing"
)

func TestTruthyAndJSString(t *testing.T) {
	for _, v := range []any{nil, false, "", 0.0, math.NaN(), json.Number("0")} {
		if Truthy(v) {
			t.Fatalf("%v truthy", v)
		}
	}
	for _, v := range []any{true, "x", 1.0, json.Number("2"), map[string]any{}, []any{}} {
		if !Truthy(v) {
			t.Fatalf("%v falsy", v)
		}
	}
	cases := map[string]any{"null": nil, "s": "s", "true": true, "1.5": 1.5, "7": json.Number("7"), `{"a":1}`: map[string]any{"a": 1}}
	for want, v := range cases {
		if got := JSString(v); got != want {
			t.Fatalf("JSString(%v) = %q, want %q", v, got, want)
		}
	}
}

func TestNumOf(t *testing.T) {
	if NumOf(nil) != 0 || NumOf(true) != 1 || NumOf(false) != 0 || NumOf(2.5) != 2.5 || NumOf(" 3 ") != 3 || NumOf("") != 0 || NumOf(json.Number("4")) != 4 {
		t.Fatal("NumOf values")
	}
	for _, v := range []any{"x", json.Number("x"), []any{}} {
		if !math.IsNaN(NumOf(v)) {
			t.Fatalf("NumOf(%v) not NaN", v)
		}
	}
	if JSONUnit(math.NaN()) != nil || JSONUnit(math.Inf(1)) != nil || JSONUnit(2) != 2.0 {
		t.Fatal("JSONUnit")
	}
}

func TestEncoding(t *testing.T) {
	if CompactJSON(map[string]any{"a": "<b>"}) != `{"a":"<b>"}` {
		t.Fatalf("CompactJSON = %q", CompactJSON(map[string]any{"a": "<b>"}))
	}
	if CompactJSON(func() {}) != "" {
		t.Fatal("unencodable value")
	}
	if EncodeURIComponent("a b/é!*") != "a%20b%2F%C3%A9!*" {
		t.Fatalf("EncodeURIComponent = %q", EncodeURIComponent("a b/é!*"))
	}
	if FormEncode("a b/é!*") != "a+b%2F%C3%A9%21*" {
		t.Fatalf("FormEncode = %q", FormEncode("a b/é!*"))
	}
}

func TestStrings(t *testing.T) {
	if JSLength("aé😀") != 4 {
		t.Fatalf("JSLength = %d", JSLength("aé😀"))
	}
	if JSTrim("\uFEFF x \n") != "x" {
		t.Fatalf("JSTrim = %q", JSTrim("\uFEFF x \n"))
	}
	if FirstChars("héllo", 2) != "hé" || FirstChars("hi", 5) != "hi" {
		t.Fatal("FirstChars")
	}
}
