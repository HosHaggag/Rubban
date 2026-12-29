package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/live"
	"github.com/HosHaggag/rubban/internal/validate"
	"github.com/HosHaggag/rubban/internal/yamlutil"
)

var (
	secretResourceRE = regexp.MustCompile(`^(?:secrets?)(?:\..*)?$`)
	restartRE        = regexp.MustCompile(`^(?:deployments?|daemonsets?|statefulsets?)(?:\.apps)?$`)
	groupVersionRE   = regexp.MustCompile(`^[a-z0-9.-]+/v[a-z0-9]+$`)
)

func nodePlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// parseJSON decodes CLI output the way JSON.parse(stdout || '{}') did, keeping numbers exact.
func parseJSON(res Result, label string) (any, error) { return kobj.ParseJSON(res.Stdout, label) }

func parseObject(res Result, label string) (kobj.Obj, error) {
	return kobj.ParseObject(res.Stdout, label)
}

func (b *Backend) dispatch(q *Request) (any, int, error) {
	method, route := q.Method, q.Route
	switch {
	case method == "GET" && route == "/api/health":
		return kobj.Obj{"version": b.version, "tools": b.tools, "platform": nodePlatform(), "live": b.live != nil, "migratedFrom": b.opts.MigratedFrom}, 200, nil
	case method == "GET" && route == "/api/contexts":
		return b.routeContexts(q)
	case method == "GET" && route == "/api/kubeconfigs":
		return kobj.Obj{"kubeconfigs": b.kubecfgs.list()}, 200, nil
	case method == "POST" && route == "/api/kubeconfigs":
		return b.routeKubeconfigAdd(q)
	case method == "DELETE" && strings.HasPrefix(route, "/api/kubeconfigs/"):
		if err := b.removeImport(strings.TrimPrefix(route, "/api/kubeconfigs/")); err != nil {
			return nil, 0, err
		}
		b.checkIdentities(context.WithoutCancel(q.Ctx), true)
		return kobj.Obj{"removed": true}, 200, nil
	case method == "GET" && route == "/api/namespaces":
		return b.routeNamespaces(q)
	case method == "GET" && (route == "/api/resources" || route == "/api/events"):
		return b.routeResources(q)
	case method == "GET" && route == "/api/discovery":
		return b.routeDiscovery(q)
	case method == "GET" && (route == "/api/resource" || route == "/api/yaml"):
		return b.routeResource(q)
	case method == "POST" && route == "/api/apply/preview":
		return b.routeApplyPreview(q)
	case method == "POST" && (route == "/api/diff" || route == "/api/apply"):
		return b.routeDiffApply(q)
	case method == "POST" && (route == "/api/delete" || route == "/api/scale" || route == "/api/restart"):
		return b.routeMutate(q)
	case method == "GET" && route == "/api/preferences":
		v, err := b.ReadPreferences()
		return v, 200, err
	case method == "PUT" && route == "/api/preferences":
		return b.routePreferencesPut(q)
	case method == "POST" && route == "/api/preferences/merge":
		return b.routePreferencesMerge(q)
	case method == "GET" && route == "/api/ui-state":
		return b.routeUIStateGet()
	case method == "PUT" && route == "/api/ui-state":
		return b.routeUIStatePut(q)
	}
	return b.dispatchMore(q)
}

func (b *Backend) routeContexts(q *Request) (any, int, error) {
	// The reading that checks the contexts' identities is the list too: one kubectl run, not two.
	_, doc := b.readIdentities(q.Ctx, true)
	if doc == nil {
		res, err := b.Kube(q.Ctx, []string{"config", "view", "--output=json"}, RunOptions{})
		if err != nil {
			return nil, 0, err
		}
		if doc, err = parseObject(res, "kubectl"); err != nil {
			return nil, 0, err
		}
	}
	current := kobj.StrOf(doc["current-context"])
	remedies := remediesOf(doc)
	contexts := []any{}
	for _, it := range kobj.ListOf(doc["contexts"]) {
		item := kobj.ObjOf(it)
		c := kobj.ObjOf(item["context"])
		name := kobj.StrOf(item["name"])
		ns := kobj.StrOf(c["namespace"])
		if ns == "" {
			ns = "default"
		}
		contexts = append(contexts, kobj.Obj{"source": b.kubecfgs.sourceOf(name), "name": name, "cluster": kobj.StrOf(c["cluster"]), "user": kobj.StrOf(c["user"]), "namespace": ns, "current": name == current, "auth": b.authView(name, remedies[name])})
	}
	return kobj.Obj{"current": current, "contexts": contexts}, 200, nil
}

func (b *Backend) routeKubeconfigAdd(q *Request) (any, int, error) {
	// Names already defined: the imported files, plus what kubectl sees (a failure is not fatal,
	// so a kubeconfig can be imported before kubectl is installed).
	existing := b.kubecfgs.importedNames()
	if res, err := b.Kube(q.Ctx, []string{"config", "view", "--output=json"}, RunOptions{}); err == nil {
		if doc, err := parseObject(res, "kubectl"); err == nil {
			existing.Contexts = append(existing.Contexts, kobj.Names(doc, "contexts")...)
			existing.Clusters = append(existing.Clusters, kobj.Names(doc, "clusters")...)
			existing.Users = append(existing.Users, kobj.Names(doc, "users")...)
		}
	} else if q.Ctx.Err() != nil {
		return nil, 0, err
	}
	content, _ := q.Body["content"].(string)
	name, _ := q.Body["name"].(string)
	source, _ := q.Body["source"].(string)
	fileName, _ := q.Body["fileName"].(string)
	entry, err := b.kubecfgs.add(name, content, source, fileName, existing)
	if err != nil {
		return nil, 0, err
	}
	b.checkIdentities(context.WithoutCancel(q.Ctx), true)
	return entry, 201, nil
}

func (b *Backend) routeNamespaces(q *Request) (any, int, error) {
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, 0, err
	}
	doc, err := viaLive(b, func(l *live.Live) (any, error) {
		return l.List(q.Ctx, kubeContext, "namespaces", "", live.ListOptions{})
	}, func() (any, error) {
		res, err := b.Kube(q.Ctx, []string{"--context=" + kubeContext, "get", "namespaces", "--output=json"}, RunOptions{})
		if err != nil {
			return nil, err
		}
		return parseJSON(res, "kubectl")
	})
	return doc, 200, err
}

// selectorValues validates the optional label and field selectors of a list request.
func selectorValues(q *Request) (ListOptions, error) {
	var o ListOptions
	var err error
	if s := q.Query["labelSelector"]; s != "" {
		if o.LabelSelector, err = validate.Selector(s, "label selector"); err != nil {
			return o, err
		}
	}
	if s := q.Query["fieldSelector"]; s != "" {
		if o.FieldSelector, err = validate.Selector(s, "field selector"); err != nil {
			return o, err
		}
	}
	return o, nil
}

// listed is a list answer: parsed, and for kubectl also the exact text (so it can be passed through).
type listed struct {
	doc kobj.Obj
	raw string
}

func (b *Backend) routeResources(q *Request) (any, int, error) {
	resource := "events"
	if q.Route != "/api/events" {
		var err error
		if resource, err = validate.Resource(q.Q("resource")); err != nil {
			return nil, 0, err
		}
	}
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, 0, err
	}
	namespace, err := validate.Namespace(q.Q("namespace"), true)
	if err != nil {
		return nil, 0, err
	}
	sel, err := selectorValues(q)
	if err != nil {
		return nil, 0, err
	}
	result, err := viaLive(b, func(l *live.Live) (listed, error) {
		doc, err := l.List(q.Ctx, kubeContext, resource, namespace, live.ListOptions{LabelSelector: sel.LabelSelector, FieldSelector: sel.FieldSelector})
		return listed{doc: doc}, err
	}, func() (listed, error) {
		nsArgs, err := validate.NamespaceArgs(namespace, true)
		if err != nil {
			return listed{}, err
		}
		// --all-namespaces belongs to get, not kubectl's root/plugin parser.
		args := append(append(append([]string{"get", resource, "--context=" + kubeContext}, nsArgs...), sel.args()...), "--output=json")
		res, err := b.Kube(q.Ctx, args, RunOptions{MaxBytes: listOutputLimit})
		if err != nil {
			return listed{}, err
		}
		doc, err := parseObject(res, "kubectl")
		return listed{doc: doc, raw: res.Stdout}, err
	})
	if err != nil {
		return nil, 0, err
	}
	if secretResourceRE.MatchString(resource) || result.doc["kind"] == "SecretList" {
		return kobj.RedactSecretList(result.doc), 200, nil
	}
	if result.raw != "" || result.doc == nil {
		return json.RawMessage(rawOrEmpty(result.raw)), 200, nil
	}
	return result.doc, 200, nil
}

func rawOrEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "{}"
	}
	return s
}

func (b *Backend) routeResource(q *Request) (any, int, error) {
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, 0, err
	}
	namespace, err := validate.Namespace(q.Q("namespace"), false)
	if err != nil {
		return nil, 0, err
	}
	resource, err := validate.Resource(q.Q("resource"))
	if err != nil {
		return nil, 0, err
	}
	name, err := validate.Name(q.Q("name"), "name")
	if err != nil {
		return nil, 0, err
	}
	nsArgs, err := validate.NamespaceArgs(namespace, false)
	if err != nil {
		return nil, 0, err
	}
	args := append(append([]string{"--context=" + kubeContext}, nsArgs...), "get", resource, name)
	if q.Route == "/api/yaml" {
		text, err := viaLive(b, func(l *live.Live) (string, error) {
			raw, err := l.GetRaw(q.Ctx, kubeContext, resource, namespace, name)
			if err != nil {
				return "", err
			}
			return yamlutil.ObjectYAML(raw)
		}, func() (string, error) {
			res, err := b.Kube(q.Ctx, append(args, "--output=yaml"), RunOptions{})
			return res.Stdout, err
		})
		if err != nil {
			return nil, 0, err
		}
		return kobj.Obj{"yaml": text}, 200, nil
	}
	result, err := viaLive(b, func(l *live.Live) (listed, error) {
		doc, err := l.Get(q.Ctx, kubeContext, resource, namespace, name)
		return listed{doc: doc}, err
	}, func() (listed, error) {
		res, err := b.Kube(q.Ctx, append(args, "--output=json"), RunOptions{})
		if err != nil {
			return listed{}, err
		}
		doc, err := parseObject(res, "kubectl")
		return listed{doc: doc, raw: res.Stdout}, err
	})
	if err != nil {
		return nil, 0, err
	}
	// Secret values are only returned by the explicit /api/secret-data and YAML reveal requests.
	if result.doc["kind"] == "Secret" {
		return kobj.RedactSecret(result.doc), 200, nil
	}
	if result.raw != "" || result.doc == nil {
		return json.RawMessage(rawOrEmpty(result.raw)), 200, nil
	}
	return result.doc, 200, nil
}

func (b *Backend) routeDiffApply(q *Request) (any, int, error) {
	input, err := validate.YAML(q.Body["yaml"])
	if err != nil {
		return nil, 0, err
	}
	ctxArgs, err := validate.ContextArgs(q.Body["context"])
	if err != nil {
		return nil, 0, err
	}
	nsArgs, err := validate.NamespaceArgs(q.Body["namespace"], false)
	if err != nil {
		return nil, 0, err
	}
	isDiff := q.Route == "/api/diff"
	verb, allow := "apply", []int{0}
	if isDiff {
		verb, allow = "diff", []int{0, 1}
	} else {
		// Only the manifest the user reviewed is applied.
		hash, _ := q.Body["previewHash"].(string)
		if hash == "" {
			return nil, 0, apierr.Bad("Review the changes before applying")
		}
		if hash != manifestHash(q.Body["context"].(string), nsOf(q), input) {
			return nil, 0, apierr.New("The manifest changed since the preview", 409)
		}
	}
	args := append(append(append([]string{}, ctxArgs...), nsArgs...), verb, fieldManager, "--filename=-")
	res, err := b.Kube(q.Ctx, args, RunOptions{Input: input, AllowExit: allow})
	if err != nil {
		return nil, 0, err
	}
	if isDiff {
		return kobj.Obj{"diff": res.Stdout + res.Stderr, "changed": res.Code == 1}, 200, nil
	}
	return kobj.Obj{"output": res.Stdout + res.Stderr}, 200, nil
}

func (b *Backend) routeMutate(q *Request) (any, int, error) {
	resource, err := validate.Resource(q.Body["resource"])
	if err != nil {
		return nil, 0, err
	}
	name, err := validate.Name(q.Body["name"], "name")
	if err != nil {
		return nil, 0, err
	}
	ctxArgs, err := validate.ContextArgs(q.Body["context"])
	if err != nil {
		return nil, 0, err
	}
	nsArgs, err := validate.NamespaceArgs(q.Body["namespace"], false)
	if err != nil {
		return nil, 0, err
	}
	args := append(append([]string{}, ctxArgs...), nsArgs...)
	switch q.Route {
	case "/api/delete":
		args = append(args, "delete", resource, name, "--wait=false")
	case "/api/scale":
		n, err := validate.Integer(q.Body["replicas"], "replicas", 0, 1000000, nil)
		if err != nil {
			return nil, 0, err
		}
		args = append(args, "scale", resource, name, fmt.Sprintf("--replicas=%d", n))
	default:
		if !restartRE.MatchString(resource) {
			return nil, 0, apierr.Bad("Restart supports Deployments, DaemonSets and StatefulSets")
		}
		args = append(args, "rollout", "restart", resource+"/"+name)
	}
	res, err := b.Kube(q.Ctx, args, RunOptions{})
	if err != nil {
		return nil, 0, err
	}
	return kobj.Obj{"output": res.Stdout + res.Stderr}, 200, nil
}

type discoveredResource struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Namespaced bool     `json:"namespaced"`
	Group      string   `json:"group"`
	Version    string   `json:"version"`
	Verbs      []string `json:"verbs"`
	ShortNames []string `json:"shortNames"`
	Singular   string   `json:"singular"`
	Priority   int      `json:"priority"`
}

func (b *Backend) routeDiscovery(q *Request) (any, int, error) {
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, 0, err
	}
	result, err := viaLive(b, func(l *live.Live) (any, error) {
		d, err := l.Discover(q.Ctx, kubeContext, q.Query["refresh"] == "1")
		if err != nil {
			return nil, err
		}
		return kobj.Obj{"resources": d.Resources, "warnings": d.Warnings}, nil
	}, func() (any, error) {
		v, _, err := b.DiscoverViaKubectl(q.Ctx, []string{"--context=" + kubeContext})
		return v, err
	})
	return result, 200, err
}

func stringsOf(v any) []string {
	out := []string{}
	for _, s := range kobj.ListOf(v) {
		if t, ok := s.(string); ok {
			out = append(out, t)
		}
	}
	return out
}

// DiscoverViaKubectl runs api-resources through kubectl (base is the context arguments) for a
// cluster the live layer cannot reach. Like the live layer it lists a kind once, in the version its
// group prefers of those that have it. It returns the discovery list, the HTTP status, or an error.
func (b *Backend) DiscoverViaKubectl(ctx context.Context, base []string) (any, int, error) {
	type outcome struct {
		res Result
		err error
	}
	var wg sync.WaitGroup
	results := make([]outcome, 2)
	for i, raw := range []string{"--raw=/api/v1", "--raw=/apis"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := b.Kube(ctx, append(append([]string{}, base...), "get", raw), RunOptions{})
			results[i] = outcome{res, err}
		}()
	}
	wg.Wait()
	resources := []discoveredResource{}
	warnings := []string{}
	had := map[string]bool{} // "group/plural" added already, from an earlier version
	add := func(doc kobj.Obj, group, version string) {
		for _, it := range kobj.ListOf(doc["resources"]) {
			r := kobj.ObjOf(it)
			name := kobj.StrOf(r["name"])
			if name == "" || strings.Contains(name, "/") || had[group+"/"+name] {
				continue
			}
			had[group+"/"+name] = true
			verbs := stringsOf(r["verbs"])
			short := stringsOf(r["shortNames"])
			ns, _ := r["namespaced"].(bool)
			resources = append(resources, discoveredResource{Name: name, Kind: kobj.StrOf(r["kind"]), Namespaced: ns, Group: group, Version: version, Verbs: verbs, ShortNames: short, Singular: kobj.StrOf(r["singularName"])})
		}
	}
	if results[0].err == nil {
		doc, err := parseObject(results[0].res, "Kubernetes discovery")
		if err != nil {
			return nil, 0, err
		}
		add(doc, "", "v1")
	} else {
		warnings = append(warnings, "Core discovery: "+apierr.ShortError(results[0].err))
	}
	var versions []string // every group's versions, the preferred one first
	if results[1].err == nil {
		doc, err := parseObject(results[1].res, "Kubernetes discovery")
		if err != nil {
			return nil, 0, err
		}
		for _, g := range kobj.ListOf(doc["groups"]) {
			for _, gv := range live.GroupVersions(kobj.ObjOf(g)) {
				if !groupVersionRE.MatchString(gv) {
					warnings = append(warnings, "Skipped malformed API group version")
					continue
				}
				versions = append(versions, gv)
			}
		}
	} else {
		warnings = append(warnings, "API group discovery: "+apierr.ShortError(results[1].err))
	}
	groups := make([]outcome, len(versions))
	sem := make(chan struct{}, 6)
	for i, gv := range versions {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if ctx.Err() != nil {
				groups[i].err = ctx.Err()
				return
			}
			res, err := b.Kube(ctx, append(append([]string{}, base...), "get", "--raw=/apis/"+gv), RunOptions{})
			groups[i] = outcome{res, err}
		}()
	}
	wg.Wait()
	// Read in the order listed, so a kind keeps its preferred version whichever answer came first.
	for i, gv := range versions {
		doc, err := kobj.Obj(nil), groups[i].err
		if err == nil {
			doc, err = parseObject(groups[i].res, "Kubernetes discovery")
		}
		if err != nil {
			warnings = append(warnings, gv+": "+apierr.ShortError(err))
			continue
		}
		group, version, _ := strings.Cut(gv, "/")
		add(doc, group, version)
	}
	if len(resources) == 0 && len(warnings) > 0 {
		return nil, 0, apierr.New("Kubernetes discovery unavailable: "+strings.Join(warnings, "; "), 502)
	}
	sort.SliceStable(resources, func(i, j int) bool {
		return resources[i].Group+"/"+resources[i].Name < resources[j].Group+"/"+resources[j].Name
	})
	return kobj.Obj{"resources": resources, "warnings": warnings}, 200, nil
}

var _ = errors.New
var _ = bytes.NewReader
