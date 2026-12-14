package livetest

import (
	"fmt"
	"net/http"
	"strings"
)

// selectorsOf returns the fieldSelector and labelSelector of a list or watch request as filters.
// Supported: key=value, key==value and key!=value terms separated by commas; field keys are dotted
// paths (involvedObject.uid, spec.nodeName, metadata.name, status.phase); label terms may also be a
// bare key (exists) or !key (does not exist). Before this the selectors were ignored, so a pod's
// event list held every event of the namespace.
func selectorsOf(r *http.Request) (fields, labels func(Object) bool) {
	q := r.URL.Query()
	return fieldFilter(q.Get("fieldSelector")), labelFilter(q.Get("labelSelector"))
}

type term struct {
	key, value string
	negate     bool
	exists     *bool
}

func parseTerms(selector string) []term {
	var out []term
	for _, part := range strings.Split(selector, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		switch {
		case strings.Contains(part, "!="):
			kv := strings.SplitN(part, "!=", 2)
			out = append(out, term{key: strings.TrimSpace(kv[0]), value: strings.TrimSpace(kv[1]), negate: true})
		case strings.Contains(part, "=="):
			kv := strings.SplitN(part, "==", 2)
			out = append(out, term{key: strings.TrimSpace(kv[0]), value: strings.TrimSpace(kv[1])})
		case strings.Contains(part, "="):
			kv := strings.SplitN(part, "=", 2)
			out = append(out, term{key: strings.TrimSpace(kv[0]), value: strings.TrimSpace(kv[1])})
		case strings.HasPrefix(part, "!"):
			no := false
			out = append(out, term{key: part[1:], exists: &no})
		default:
			yes := true
			out = append(out, term{key: part, exists: &yes})
		}
	}
	return out
}

func fieldFilter(selector string) func(Object) bool {
	terms := parseTerms(selector)
	return func(o Object) bool {
		for _, t := range terms {
			var cur any = o
			for _, step := range strings.Split(t.key, ".") {
				m, _ := cur.(Object)
				cur = m[step]
			}
			got := ""
			if cur != nil {
				got = fmt.Sprint(cur)
			}
			if (got == t.value) == t.negate {
				return false
			}
		}
		return true
	}
}

func labelFilter(selector string) func(Object) bool {
	terms := parseTerms(selector)
	return func(o Object) bool {
		meta, _ := o["metadata"].(Object)
		labels, _ := meta["labels"].(Object)
		for _, t := range terms {
			v, has := labels[t.key]
			if t.exists != nil {
				if has != *t.exists {
					return false
				}
				continue
			}
			if (has && fmt.Sprint(v) == t.value) == t.negate {
				return false
			}
		}
		return true
	}
}
