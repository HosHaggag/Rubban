package prometheus

// Package prometheus serves usage metrics and history: GET /api/metrics (metrics-server, with the
// kubelet for nodes it misses), GET /api/prometheus/provider and POST /api/prometheus/range
// (queries through the cluster's Prometheus or Thanos), and POST /api/rightsizing/history.

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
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

func init() {
	server.RegisterRoutes(func(b *server.Backend, q *server.Request) (any, int, bool, error) {
		switch {
		case q.Method == "GET" && q.Route == "/api/prometheus/provider":
			v, err := routePrometheusProvider(b, q)
			return v, 200, true, err
		case q.Method == "POST" && q.Route == "/api/prometheus/range":
			v, err := routePrometheusRange(b, q)
			return v, 200, true, err
		}
		return nil, 0, false, nil
	})
}

const prometheusCacheTTL = 5 * time.Minute

type prometheusCandidate struct {
	pattern *regexp.Regexp
	score   int
}

var prometheusCandidates = []prometheusCandidate{
	{regexp.MustCompile(`(?i)thanos.*(query|querier)(-frontend)?$`), 100},
	{regexp.MustCompile(`(?i)^prometheus-operated$`), 90},
	{regexp.MustCompile(`(?i)prometheus(-kube)?-prometheus$`), 85},
	{regexp.MustCompile(`(?i)^(kube-)?prometheus(-stack)?-prometheus$`), 84},
	{regexp.MustCompile(`(?i)^prometheus-server$`), 80},
	{regexp.MustCompile(`(?i)^prometheus(-k8s)?$`), 78},
	{regexp.MustCompile(`(?i)vmselect|victoria-metrics-single|vmsingle`), 60},
	{regexp.MustCompile(`(?i)prometheus`), 40},
}

var (
	prometheusPorts       = []int{9090, 10902, 9091, 8481, 8428, 80, 443}
	prometheusPortNameRE  = regexp.MustCompile(`(?i)http|web|query|^$`)
	monitoringNamespaceRE = regexp.MustCompile(`monitoring|observability|prometheus|thanos`)
	prometheusKeyRE       = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
)

// prometheusProvider is the service queries go through (the API server's service proxy).
type prometheusProvider struct {
	Namespace string `json:"namespace"`
	Service   string `json:"service"`
	Port      int    `json:"port"`
	Prefix    string `json:"prefix"`
	Scheme    string `json:"scheme"`
	Source    string `json:"source"`
}

type promCacheEntry struct {
	at       time.Time
	provider *prometheusProvider
	err      error
}

func (p *prometheusProvider) proxyBase() string {
	return "/api/v1/namespaces/" + textutil.EncodeURIComponent(p.Namespace) + "/services/" + p.Scheme + ":" + textutil.EncodeURIComponent(p.Service) + ":" + strconv.Itoa(p.Port) + "/proxy" + p.Prefix
}

func inPrometheusPorts(port int) bool {
	for _, p := range prometheusPorts {
		if p == port {
			return true
		}
	}
	return false
}

// servicePort picks the port to query: a well-known port with a web-like name, any well-known port,
// else the first one.
func servicePort(ports []any) (name string, number int, ok bool) {
	portNumber := func(p any) int { return int(textutil.NumOf(kobj.ObjOf(p)["port"])) }
	for _, p := range ports {
		if inPrometheusPorts(portNumber(p)) && prometheusPortNameRE.MatchString(kobj.StrOf(kobj.ObjOf(p)["name"])) {
			return kobj.StrOf(kobj.ObjOf(p)["name"]), portNumber(p), true
		}
	}
	for _, p := range ports {
		if inPrometheusPorts(portNumber(p)) {
			return kobj.StrOf(kobj.ObjOf(p)["name"]), portNumber(p), true
		}
	}
	if len(ports) > 0 {
		return kobj.StrOf(kobj.ObjOf(ports[0])["name"]), portNumber(ports[0]), true
	}
	return "", 0, false
}

// prometheusProviderFor resolves the provider for a context: Settings first, else auto-detection
// (cached for five minutes, errors included).
func prometheusProviderFor(b deps, ctx context.Context, kubeContext string, prefs map[string]any, refresh bool) (*prometheusProvider, error) {
	configured := kobj.ObjOf(kobj.ObjOf(prefs["prometheusByContext"])[kubeContext])
	if configured != nil && configured["mode"] == "off" {
		return nil, apierr.New("Prometheus is turned off for this cluster in Settings", 404)
	}
	if configured != nil && configured["mode"] == "service" {
		namespace, err := validate.Namespace(configured["namespace"], false)
		if err != nil {
			return nil, apierr.Bad("The Prometheus service namespace in Settings › Metrics is not a namespace name; correct it there")
		}
		service, err := validate.Name(configured["service"], "Prometheus service")
		if err != nil {
			return nil, err
		}
		port, err := validate.Integer(configured["port"], "Prometheus port", 1, 65535, nil)
		if err != nil {
			return nil, err
		}
		prefix := ""
		if textutil.Truthy(configured["prefix"]) {
			prefix = strings.TrimRight(textutil.JSString(configured["prefix"]), "/")
		}
		if prefix != "" && !validate.IsPathPrefix(prefix) {
			return nil, apierr.Bad("Invalid Prometheus path prefix")
		}
		scheme := "http"
		if configured["scheme"] == "https" {
			scheme = "https"
		}
		return &prometheusProvider{Namespace: namespace, Service: service, Port: int(port), Prefix: prefix, Scheme: scheme, Source: "settings"}, nil
	}
	st := stateOf(b)
	st.mu.Lock()
	cached, hit := st.prom[kubeContext]
	st.mu.Unlock()
	if !refresh && hit && st.now().Sub(cached.at) < prometheusCacheTTL {
		if cached.err != nil {
			return nil, cached.err
		}
		return cached.provider, nil
	}
	provider, err := detectPrometheus(b, ctx, kubeContext)
	if ctx.Err() == nil {
		st.mu.Lock()
		st.prom[kubeContext] = promCacheEntry{at: st.now(), provider: provider, err: err}
		st.mu.Unlock()
	}
	return provider, err
}

func detectPrometheus(b deps, ctx context.Context, kubeContext string) (*prometheusProvider, error) {
	services, err := b.ListObjects(ctx, kubeContext, "services", "*", server.ListOptions{})
	if err != nil {
		return nil, err
	}
	type candidate struct {
		score    int
		provider prometheusProvider
	}
	var candidates []candidate
	for _, it := range kobj.ListOf(services["items"]) {
		service := kobj.ObjOf(it)
		meta := kobj.ObjOf(service["metadata"])
		name := kobj.StrOf(meta["name"])
		var match *prometheusCandidate
		for i := range prometheusCandidates {
			if prometheusCandidates[i].pattern.MatchString(name) {
				match = &prometheusCandidates[i]
				break
			}
		}
		if match == nil {
			continue
		}
		_, port, ok := servicePort(kobj.ListOf(kobj.ObjOf(service["spec"])["ports"]))
		if !ok {
			continue
		}
		namespace := kobj.StrOf(meta["namespace"])
		score := match.score
		if monitoringNamespaceRE.MatchString(namespace) {
			score += 5
		}
		scheme := "http"
		if port == 443 {
			scheme = "https"
		}
		candidates = append(candidates, candidate{score, prometheusProvider{Namespace: namespace, Service: name, Port: port, Scheme: scheme, Source: "auto-detected"}})
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })
	if len(candidates) > 4 {
		candidates = candidates[:4]
	}
	for _, c := range candidates {
		provider := c.provider
		probe, err := b.RawGet(ctx, kubeContext, provider.proxyBase()+"/api/v1/query?query="+textutil.EncodeURIComponent("vector(1)"), server.RawOptions{})
		if err == nil && kobj.ObjOf(probe)["status"] == "success" {
			return &provider, nil
		}
	}
	return nil, apierr.New("No Prometheus or Thanos query service was found in this cluster. Set one in Settings › Metrics.", 404)
}

func routePrometheusProvider(b deps, q *server.Request) (any, error) {
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, err
	}
	if !b.LiveReady() {
		return kobj.Obj{"provider": nil, "error": "Prometheus history needs the live cluster connection, which is not available in this session"}, nil
	}
	prefs, err := b.ReadPreferences()
	if err != nil {
		return kobj.Obj{"provider": nil, "error": apierr.ShortError(err)}, nil
	}
	provider, err := prometheusProviderFor(b, q.Ctx, kubeContext, prefs, q.Query["refresh"] == "1")
	if err != nil {
		return kobj.Obj{"provider": nil, "error": apierr.ShortError(err)}, nil
	}
	return kobj.Obj{"provider": provider}, nil
}

func routePrometheusRange(b deps, q *server.Request) (any, error) {
	body := q.Body
	kubeContext, err := validate.Text(body["context"], "context")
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
	queries, ok := body["queries"].(map[string]any)
	if !ok || len(queries) == 0 || len(queries) > 16 {
		return nil, apierr.Bad("Provide between 1 and 16 named queries")
	}
	end := time.Now().Unix()
	if _, present := body["end"]; present {
		if end, err = validate.Integer(body["end"], "end", 0, 4e9, nil); err != nil {
			return nil, err
		}
	}
	start := end - 3600
	if _, present := body["start"]; present {
		if start, err = validate.Integer(body["start"], "start", 0, 4e9, nil); err != nil {
			return nil, err
		}
	}
	step, err := validate.Integer(body["step"], "step", 5, 86400, validate.Fallback(60))
	if err != nil {
		return nil, err
	}
	if end <= start || float64(end-start)/float64(step) > 11000 {
		return nil, apierr.Bad("Invalid time range")
	}
	provider, err := prometheusProviderFor(b, q.Ctx, kubeContext, prefs, body["refresh"] == true)
	if err != nil {
		return nil, err
	}
	series := kobj.Obj{}
	errs := kobj.Obj{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for key, value := range queries {
		wg.Add(1)
		go func() {
			defer wg.Done()
			query, isString := value.(string)
			problem := ""
			switch {
			case !prometheusKeyRE.MatchString(key) || !isString || textutil.JSTrim(query) == "":
				problem = "Invalid query"
			case textutil.JSLength(query) > 4000:
				problem = "The query is longer than 4,000 characters"
			}
			if problem != "" {
				mu.Lock()
				errs[key] = problem
				mu.Unlock()
				return
			}
			result, err := prometheusRangeQuery(b, q.Ctx, kubeContext, provider, query, start, end, step)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[key] = apierr.ShortError(err)
				return
			}
			series[key] = result
		}()
	}
	wg.Wait()
	return kobj.Obj{"provider": provider, "start": start, "end": end, "step": step, "series": series, "errors": errs}, nil
}

func prometheusRangeQuery(b deps, ctx context.Context, kubeContext string, provider *prometheusProvider, query string, start, end, step int64) ([]any, error) {
	search := "query=" + textutil.FormEncode(query) + "&start=" + strconv.FormatInt(start, 10) + "&end=" + strconv.FormatInt(end, 10) + "&step=" + strconv.FormatInt(step, 10)
	raw, err := b.RawGet(ctx, kubeContext, provider.proxyBase()+"/api/v1/query_range?"+search, server.RawOptions{})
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
	out := []any{}
	for i, r := range kobj.ListOf(kobj.ObjOf(response["data"])["result"]) {
		if i >= 50 {
			break
		}
		result := kobj.ObjOf(r)
		metric := kobj.ObjOf(result["metric"])
		if metric == nil {
			metric = kobj.Obj{}
		}
		values := []any{}
		for _, pair := range kobj.ListOf(result["values"]) {
			p := kobj.ListOf(pair)
			if len(p) < 2 {
				values = append(values, []any{textutil.JSONUnit(math.NaN()), textutil.JSONUnit(math.NaN())})
				continue
			}
			values = append(values, []any{textutil.JSONUnit(textutil.NumOf(p[0])), textutil.JSONUnit(textutil.NumOf(p[1]))})
		}
		out = append(out, kobj.Obj{"metric": metric, "values": values})
	}
	return out, nil
}
