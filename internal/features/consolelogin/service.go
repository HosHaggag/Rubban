package consolelogin

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
)

// Endpoint is the port of a Service that serves a console.
type Endpoint struct {
	Service  kobj.Obj
	Port     int
	PortName string
	Scheme   string // http or https
}

// Headless reports whether the Service has no address of its own.
func (e Endpoint) Headless() bool {
	return kobj.StrOf(kobj.ObjOf(e.Service["spec"])["clusterIP"]) == "None"
}

// Selector is the Service's selector as a label selector, "" when it has none.
func (e Endpoint) Selector() string {
	selector := kobj.ObjOf(kobj.ObjOf(e.Service["spec"])["selector"])
	keys := make([]string, 0, len(selector))
	for k := range selector {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return Less(keys[i], keys[j]) })
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + fmt.Sprint(selector[k])
	}
	return strings.Join(parts, ",")
}

// OnePerSelector keeps one Service for each set of pods: the regular one before its headless twin,
// http before https. The Services keep the order they came in.
func OnePerSelector(endpoints []Endpoint) []Endpoint {
	at := map[string]int{}
	var out []Endpoint
	for _, e := range endpoints {
		meta := kobj.ObjOf(e.Service["metadata"])
		selector := e.Selector()
		if selector == "" {
			selector = kobj.StrOf(meta["name"])
		}
		key := kobj.StrOf(meta["namespace"]) + "|" + selector
		i, taken := at[key]
		if !taken {
			at[key] = len(out)
			out = append(out, e)
			continue
		}
		current := out[i]
		if (current.Headless() && !e.Headless()) || (current.Headless() == e.Headless() && e.Scheme == "http" && current.Scheme != "http") {
			out[i] = e
		}
	}
	return out
}

// Pods are the pods behind a Service.
type Pods struct {
	Ready, Total int
	Pod          kobj.Obj // the first ready one, else the first; nil without pods
}

// PodsBehind lists the pods a Service selects. Pods that cannot be listed count as none: the console
// may work all the same.
func PodsBehind(ctx context.Context, b server.Cluster, kubeContext string, e Endpoint) Pods {
	var out Pods
	selector := e.Selector()
	if selector == "" {
		return out
	}
	namespace := kobj.StrOf(kobj.ObjOf(e.Service["metadata"])["namespace"])
	list, err := b.ListObjects(ctx, kubeContext, "pods", namespace, server.ListOptions{LabelSelector: selector})
	if err != nil {
		return out
	}
	var first kobj.Obj
	for _, item := range kobj.ListOf(list["items"]) {
		pod := kobj.ObjOf(item)
		if pod == nil {
			continue
		}
		out.Total++
		if first == nil {
			first = pod
		}
		if isReady(pod) {
			out.Ready++
			if out.Pod == nil {
				out.Pod = pod
			}
		}
	}
	if out.Pod == nil {
		out.Pod = first
	}
	return out
}

func isReady(pod kobj.Obj) bool {
	status := kobj.ObjOf(pod["status"])
	if kobj.StrOf(status["phase"]) != "Running" {
		return false
	}
	for _, c := range kobj.ListOf(status["conditions"]) {
		if m := kobj.ObjOf(c); kobj.StrOf(m["type"]) == "Ready" && kobj.StrOf(m["status"]) == "True" {
			return true
		}
	}
	return false
}

// Int reads a JSON or YAML number (json.Number, float64 or int) as an int.
func Int(v any) (int, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	case float64:
		return int(n), n == float64(int(n))
	case int:
		return n, true
	case int64:
		return int(n), true
	}
	return 0, false
}

// IsInt reports whether v is the number want.
func IsInt(v any, want int) bool {
	n, ok := Int(v)
	return ok && n == want
}

// Less orders strings the way localeCompare does for the ASCII names in play: case-insensitively,
// then lower case before upper case.
func Less(a, b string) bool {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	if la != lb {
		return la < lb
	}
	return a > b
}
