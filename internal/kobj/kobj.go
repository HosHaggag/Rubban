// Package kobj works with Kubernetes objects decoded from JSON into plain maps: field access that
// never panics, secret redaction, copies and parsing with exact numbers.
package kobj

import (
	"encoding/json"
	"github.com/HosHaggag/rubban/internal/tlsinfo"
	"sort"
	"strings"

	"github.com/HosHaggag/rubban/internal/apierr"
)

// LastApplied is the annotation kubectl apply stores the previous manifest in.
const LastApplied = "kubectl.kubernetes.io/last-applied-configuration"

// Obj is a decoded JSON object.
type Obj = map[string]any

// StrOf is v as a string, or "" when it is not one.
func StrOf(v any) string { s, _ := v.(string); return s }

// ObjOf is v as an object, or nil when it is not one.
func ObjOf(v any) Obj { m, _ := v.(Obj); return m }

// ListOf is v as a list, or nil when it is not one.
func ListOf(v any) []any { l, _ := v.([]any); return l }

// ParseJSON decodes text the way JSON.parse(stdout || '{}') did, keeping numbers exact. label names
// the producer in the 502 reported for invalid output.
func ParseJSON(text, label string) (any, error) {
	if strings.TrimSpace(text) == "" {
		text = "{}"
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, apierr.New(label+" returned invalid JSON", 502)
	}
	return v, nil
}

// ParseObject is ParseJSON for output that must be an object.
func ParseObject(text, label string) (Obj, error) {
	v, err := ParseJSON(text, label)
	if err != nil {
		return nil, err
	}
	m, ok := v.(Obj)
	if !ok {
		return nil, apierr.New(label+" returned invalid JSON", 502)
	}
	return m, nil
}

// RedactSecret drops the values of a Secret and records only its key names.
func RedactSecret(item Obj) Obj {
	safe := Obj{}
	for k, v := range item {
		if k != "data" && k != "stringData" {
			safe[k] = v
		}
	}
	seen := map[string]bool{}
	var keys []any
	for _, field := range []string{"data", "stringData"} {
		m := ObjOf(item[field])
		names := make([]string, 0, len(m))
		for k := range m {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	if len(keys) > 0 {
		safe["dataKeys"] = keys
	}
	// A TLS Secret carries what its certificate says (validity, names, issuer), derived here; the
	// certificate bytes and the key stay behind.
	if StrOf(item["type"]) == tlsinfo.SecretType {
		if info := tlsinfo.FromSecretData(ObjOf(item["data"])); info != nil {
			safe["tlsCertificate"] = info
		}
	}
	if meta := ObjOf(safe["metadata"]); meta != nil {
		if ann := ObjOf(meta["annotations"]); ann != nil && ann[LastApplied] != nil && ann[LastApplied] != "" {
			na := Obj{}
			for k, v := range ann {
				if k != LastApplied {
					na[k] = v
				}
			}
			nm := Obj{}
			for k, v := range meta {
				nm[k] = v
			}
			nm["annotations"] = na
			safe["metadata"] = nm
		}
	}
	return safe
}

// RedactSecretList is RedactSecret over every item of a list.
func RedactSecretList(doc Obj) Obj {
	out := Obj{}
	for k, v := range doc {
		out[k] = v
	}
	items := []any{}
	for _, it := range ListOf(doc["items"]) {
		if m, ok := it.(Obj); ok {
			items = append(items, RedactSecret(m))
		}
	}
	out["items"] = items
	return out
}

// Names is the "name" of every object in the list under key.
func Names(doc Obj, key string) []string {
	var out []string
	for _, it := range ListOf(doc[key]) {
		if n := StrOf(ObjOf(it)["name"]); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// DeepCopy copies objects and lists recursively; scalars are shared.
func DeepCopy(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = DeepCopy(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = DeepCopy(val)
		}
		return out
	}
	return v
}
