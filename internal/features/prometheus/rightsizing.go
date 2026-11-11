package prometheus

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HosHaggag/rubban/internal/server"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/textutil"
	"github.com/HosHaggag/rubban/internal/validate"
)

// Rightsizing history: per container, the 95th percentile of CPU and the peak working-set memory
// over the last days, from the cluster's Prometheus. POST /api/rightsizing/history runs instant
// queries (not ranges: the answer is one number per container, and a range answer is capped at 50
// series) through the API server's service proxy, like the other Prometheus routes.

func init() {
	server.RegisterRoutes(func(b *server.Backend, q *server.Request) (any, int, bool, error) {
		if q.Method == "POST" && q.Route == "/api/rightsizing/history" {
			v, err := routeRightsizingHistory(b, q)
			return v, 200, true, err
		}
		return nil, 0, false, nil
	})
}

const (
	rightsizingMaxSeries = 20000
	rightsizingTimeoutMs = 60000
)

// rightsizingQueries are the PromQL expressions for a window of days, scoped to one namespace or all.
// Pause containers and the pod-level cgroup (container="" or "POD") are left out.
func rightsizingQueries(namespace string, days int64) map[string]string {
	selector := `container!="",container!="POD"`
	if namespace != "" && namespace != "*" {
		selector += `,namespace="` + namespace + `"`
	}
	window := strconv.FormatInt(days, 10) + "d"
	return map[string]string{
		"cpu":      `max by (namespace, pod, container) (quantile_over_time(0.95, rate(container_cpu_usage_seconds_total{` + selector + `}[5m])[` + window + `:5m]))`,
		"memory":   `max by (namespace, pod, container) (max_over_time(container_memory_working_set_bytes{` + selector + `}[` + window + `]))`,
		"coverage": `time() - min_over_time(timestamp(count(container_memory_working_set_bytes{` + selector + `}))[` + window + `:1h])`,
	}
}

type rightsizingRow struct {
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
	CPU       any    `json:"cpu"`
	Memory    any    `json:"memory"`
}

func routeRightsizingHistory(b deps, q *server.Request) (any, error) {
	body := q.Body
	kubeContext, err := validate.Text(body["context"], "context")
	if err != nil {
		return nil, err
	}
	namespace, err := validate.Namespace(body["namespace"], true)
	if err != nil {
		return nil, err
	}
	days, err := validate.Integer(body["days"], "days", 1, 30, validate.Fallback(7))
	if err != nil {
		return nil, err
	}
	if !b.LiveReady() {
		return nil, apierr.New("Prometheus queries need the live cluster connection", 503)
	}
	prefs, err := b.ReadPreferences()
	if err != nil {
		return nil, err
	}
	provider, err := prometheusProviderFor(b, q.Ctx, kubeContext, prefs, false)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	results := map[string][]any{}
	errs := kobj.Obj{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for key, query := range rightsizingQueries(namespace, days) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := prometheusInstant(b, q, kubeContext, provider, query, now)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[key] = apierr.ShortError(err)
				return
			}
			results[key] = result
		}()
	}
	wg.Wait()

	rows := map[string]*rightsizingRow{}
	order := []string{}
	truncated := false
	for _, key := range []string{"cpu", "memory"} {
		for i, r := range results[key] {
			if i >= rightsizingMaxSeries {
				truncated = true
				break
			}
			sample := kobj.ObjOf(r)
			metric := kobj.ObjOf(sample["metric"])
			ns, pod, container := kobj.StrOf(metric["namespace"]), kobj.StrOf(metric["pod"]), kobj.StrOf(metric["container"])
			if ns == "" || pod == "" || container == "" {
				continue
			}
			id := ns + "/" + pod + "/" + container
			row := rows[id]
			if row == nil {
				row = &rightsizingRow{Namespace: ns, Pod: pod, Container: container}
				rows[id] = row
				order = append(order, id)
			}
			value := textutil.JSONUnit(sampleValue(sample))
			if key == "cpu" {
				row.CPU = value
			} else {
				row.Memory = value
			}
		}
	}
	containers := make([]*rightsizingRow, 0, len(order))
	for _, id := range order {
		containers = append(containers, rows[id])
	}
	var coverage any
	if list := results["coverage"]; len(list) > 0 {
		coverage = textutil.JSONUnit(sampleValue(kobj.ObjOf(list[0])))
	}
	return kobj.Obj{"provider": provider, "days": days, "time": now, "coverageSeconds": coverage, "containers": containers, "errors": errs, "truncated": truncated}, nil
}

// sampleValue is the number of an instant-vector sample ({"value": [time, "number"]}).
func sampleValue(sample kobj.Obj) float64 {
	pair := kobj.ListOf(sample["value"])
	if len(pair) < 2 {
		return math.NaN()
	}
	return textutil.NumOf(pair[1])
}

// prometheusInstant runs one instant query and returns its vector (or a scalar as a one-sample vector).
func prometheusInstant(b deps, q *server.Request, kubeContext string, provider *prometheusProvider, query string, at int64) ([]any, error) {
	search := "query=" + textutil.FormEncode(query) + "&time=" + strconv.FormatInt(at, 10)
	raw, err := b.RawGet(q.Ctx, kubeContext, provider.proxyBase()+"/api/v1/query?"+search, server.RawOptions{TimeoutMs: rightsizingTimeoutMs})
	if err != nil {
		return nil, err
	}
	response := kobj.ObjOf(raw)
	if response["status"] != "success" {
		if msg := kobj.StrOf(response["error"]); msg != "" {
			return nil, fmt.Errorf("%s", msg)
		}
		return nil, fmt.Errorf("Prometheus query failed")
	}
	data := kobj.ObjOf(response["data"])
	switch strings.ToLower(kobj.StrOf(data["resultType"])) {
	case "scalar":
		return []any{kobj.Obj{"metric": kobj.Obj{}, "value": data["result"]}}, nil
	case "vector", "":
		return kobj.ListOf(data["result"]), nil
	}
	return nil, fmt.Errorf("Unexpected Prometheus result type %s", kobj.StrOf(data["resultType"]))
}
