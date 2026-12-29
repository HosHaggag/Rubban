// Package accesscheck answers "can I?" per cluster: POST /api/access/check asks the API server
// (SelfSubjectAccessReview, or `kubectl auth can-i` when the live layer is off) which of the
// permissions Rubban's features need the current identity has.
package accesscheck

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/HosHaggag/rubban/internal/server"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/features/addons"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/validate"
)

// "Can I?" per cluster: README §6 as a live check. Every feature Rubban offers needs a few Kubernetes
// permissions; this asks the API server (SelfSubjectAccessReview, or `kubectl auth can-i` when the live
// layer is off) which of them the current identity has, so an empty Helm page or a 403 becomes
// "you lack get secrets in monitoring".

// accessCheck is one permission a feature needs.
type accessCheck struct {
	ID          string
	Feature     string
	Verb        string
	Resource    string
	Subresource string
	Group       string
	Scope       string // namespace or cluster
	Namespace   string // overrides the requested namespace for namespace-scoped checks
	Prometheus  bool   // the namespace is the configured Prometheus namespace
	Argo        bool   // only checked when the cluster has Argo CD
	Addon       string // only checked when the scan of the cluster found this add-on
	AddonHome   bool   // the namespace is the first one that add-on was found in
}

var accessChecks = []accessCheck{
	{ID: "browse-list-pods", Feature: "Browse views", Verb: "list", Resource: "pods", Scope: "namespace"},
	{ID: "browse-watch-pods", Feature: "Browse views", Verb: "watch", Resource: "pods", Scope: "namespace"},
	{ID: "browse-list-deployments", Feature: "Browse views", Verb: "list", Resource: "deployments", Group: "apps", Scope: "namespace"},
	{ID: "browse-watch-deployments", Feature: "Browse views", Verb: "watch", Resource: "deployments", Group: "apps", Scope: "namespace"},
	{ID: "browse-list-services", Feature: "Browse views", Verb: "list", Resource: "services", Scope: "namespace"},
	{ID: "browse-watch-services", Feature: "Browse views", Verb: "watch", Resource: "services", Scope: "namespace"},
	{ID: "browse-list-events", Feature: "Browse views", Verb: "list", Resource: "events", Scope: "namespace"},
	{ID: "browse-watch-events", Feature: "Browse views", Verb: "watch", Resource: "events", Scope: "namespace"},
	{ID: "browse-list-nodes", Feature: "Browse views", Verb: "list", Resource: "nodes", Scope: "cluster"},
	{ID: "browse-watch-nodes", Feature: "Browse views", Verb: "watch", Resource: "nodes", Scope: "cluster"},
	{ID: "details", Feature: "Resource details", Verb: "get", Resource: "pods", Scope: "namespace"},
	{ID: "logs", Feature: "Logs", Verb: "get", Resource: "pods", Subresource: "log", Scope: "namespace"},
	{ID: "exec", Feature: "Terminal (exec)", Verb: "create", Resource: "pods", Subresource: "exec", Scope: "namespace"},
	{ID: "attach", Feature: "Terminal (attach)", Verb: "create", Resource: "pods", Subresource: "attach", Scope: "namespace"},
	{ID: "port-forward", Feature: "Port forwarding and consoles", Verb: "create", Resource: "pods", Subresource: "portforward", Scope: "namespace"},
	{ID: "secrets", Feature: "Reveal a Secret, console sign-in", Verb: "get", Resource: "secrets", Scope: "namespace"},
	{ID: "metrics-pods", Feature: "Live CPU and memory", Verb: "list", Resource: "pods", Group: "metrics.k8s.io", Scope: "namespace"},
	{ID: "metrics-nodes", Feature: "Live CPU and memory", Verb: "list", Resource: "nodes", Group: "metrics.k8s.io", Scope: "cluster"},
	{ID: "kubelet-summary", Feature: "Usage for nodes metrics-server misses", Verb: "get", Resource: "nodes", Subresource: "proxy", Scope: "cluster"},
	{ID: "prometheus", Feature: "Usage history and Metrics tabs", Verb: "get", Resource: "services", Subresource: "proxy", Scope: "namespace", Prometheus: true},
	{ID: "edit", Feature: "Edit", Verb: "patch", Resource: "deployments", Group: "apps", Scope: "namespace"},
	{ID: "scale", Feature: "Scale", Verb: "patch", Resource: "deployments", Subresource: "scale", Group: "apps", Scope: "namespace"},
	{ID: "delete", Feature: "Delete", Verb: "delete", Resource: "pods", Scope: "namespace"},
	{ID: "node-shell", Feature: "Node shell", Verb: "create", Resource: "pods", Scope: "namespace", Namespace: "kube-system"},
	{ID: "helm", Feature: "Helm releases", Verb: "list", Resource: "secrets", Scope: "namespace"},
	{ID: "argo-get", Feature: "Argo CD", Verb: "get", Resource: "applications", Group: "argoproj.io", Scope: "namespace", Namespace: "argocd", Argo: true},
	{ID: "argo-patch", Feature: "Argo CD", Verb: "patch", Resource: "applications", Group: "argoproj.io", Scope: "namespace", Namespace: "argocd", Argo: true},
	{ID: "argo-delete", Feature: "Argo CD", Verb: "delete", Resource: "applications", Group: "argoproj.io", Scope: "namespace", Namespace: "argocd", Argo: true},
	{ID: "crds", Feature: "Custom resource definitions", Verb: "list", Resource: "customresourcedefinitions", Group: "apiextensions.k8s.io", Scope: "cluster"},
	{ID: "addons-find-workloads", Feature: "Finding add-ons", Verb: "list", Resource: "deployments", Group: "apps", Scope: "cluster"},
	{ID: "addons-find-services", Feature: "Finding add-ons", Verb: "list", Resource: "services", Scope: "cluster"},
	{ID: "seaweedfs-health", Feature: "SeaweedFS health", Verb: "get", Resource: "pods", Subresource: "proxy", Scope: "namespace", Addon: "seaweedfs", AddonHome: true},
}

// The actions of an add-on work on objects in the user's own namespaces, so they are checked in the
// one asked about, as Edit is.
func init() {
	for _, p := range addons.ActionPermissions() {
		accessChecks = append(accessChecks, accessCheck{ID: "addon-action-" + p.Addon, Feature: p.Feature, Verb: p.Verb, Resource: p.Resource, Subresource: p.Subresource, Group: p.Group, Scope: "namespace", Addon: p.Addon})
	}
}

const (
	accessCacheTTL    = 5 * time.Minute
	accessTimeout     = 10 * time.Second
	accessParallelism = 8
)

// accessResult is one answered check.
type accessResult struct {
	ID          string `json:"id"`
	Feature     string `json:"feature"`
	Verb        string `json:"verb"`
	Resource    string `json:"resource"`
	Subresource string `json:"subresource,omitempty"`
	Group       string `json:"group,omitempty"`
	Namespace   string `json:"namespace,omitempty"`
	Allowed     bool   `json:"allowed"`
	Reason      string `json:"reason,omitempty"`
	Error       string `json:"error,omitempty"`
}

type accessAnswer struct {
	User      string         `json:"user"`
	Groups    []string       `json:"groups"`
	Namespace string         `json:"namespace"`
	Checks    []accessResult `json:"checks"`
	CheckedAt string         `json:"checkedAt"`

	unscanned bool // the scan for add-ons did not come through, so their rows are missing
}

type accessMemo struct {
	at     time.Time
	answer accessAnswer
}

type accessCache struct {
	mu sync.Mutex
	m  map[string]accessMemo
}

// deps is what the check needs from the Backend: kubectl for the fallback, the preferences for
// the Prometheus namespace, Argo CD presence, the scan for the add-ons, and the live layer for the
// reviews.
type deps interface {
	server.Kubectl
	server.Preferences
	server.ArgoCDPresence
	server.LiveAPI
	addons.Scanner
}

var memos sync.Map // deps (the *server.Backend) -> *accessCache

// memoFor returns the answer cache of one Backend, created on first use. It lives for the
// Backend's lifetime, as the field on the Backend struct did before the check moved out.
func memoFor(b deps) *accessCache {
	if v, ok := memos.Load(b); ok {
		return v.(*accessCache)
	}
	v, _ := memos.LoadOrStore(b, &accessCache{})
	return v.(*accessCache)
}

// resolved is a check with its namespace decided. found are the add-ons with their namespaces.
func (c accessCheck) resolved(requested, prometheusNS string, found map[string][]string) accessCheck {
	switch {
	case c.Scope == "cluster":
		c.Namespace = ""
	case c.Prometheus:
		c.Namespace = prometheusNS
	case c.AddonHome && len(found[c.Addon]) > 0:
		c.Namespace = found[c.Addon][0]
	case c.Namespace == "":
		c.Namespace = requested
	}
	return c
}

// canIArgs is the `kubectl auth can-i` command line of a check.
func (c accessCheck) canIArgs(kubeContext string, allNamespaces bool) []string {
	// kubectl wants resource.group (pods.metrics.k8s.io); a subresource is a flag, because pods/log
	// would mean the pod named "log".
	target := c.Resource
	if c.Group != "" {
		target += "." + c.Group
	}
	args := []string{"--context=" + kubeContext, "auth", "can-i", c.Verb, target}
	if c.Subresource != "" {
		args = append(args, "--subresource="+c.Subresource)
	}
	switch {
	case c.Namespace != "":
		args = append(args, "--namespace="+c.Namespace)
	case c.Scope == "namespace" && allNamespaces:
		args = append(args, "--all-namespaces")
	}
	return args
}

func (c accessCheck) review() kobj.Obj {
	attrs := kobj.Obj{"verb": c.Verb, "resource": c.Resource, "group": c.Group}
	if c.Subresource != "" {
		attrs["subresource"] = c.Subresource
	}
	if c.Namespace != "" {
		attrs["namespace"] = c.Namespace
	}
	return kobj.Obj{"apiVersion": "authorization.k8s.io/v1", "kind": "SelfSubjectAccessReview", "spec": kobj.Obj{"resourceAttributes": attrs}}
}

// ask answers one check through the API server, or kubectl when the live layer is off.
func askAccess(b deps, ctx context.Context, kubeContext string, c accessCheck, allNamespaces bool) (allowed bool, reason string, err error) {
	if b.LiveReady() {
		raw, _, err := b.LiveSend(ctx, kubeContext, "POST", "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews", c.review(), server.RawOptions{TimeoutMs: int(accessTimeout / time.Millisecond)})
		if err != nil {
			return false, "", err
		}
		var doc struct {
			Status struct {
				Allowed         bool   `json:"allowed"`
				Reason          string `json:"reason"`
				EvaluationError string `json:"evaluationError"`
			} `json:"status"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return false, "", apierr.New("Kubernetes returned an invalid access review", 502)
		}
		reason := doc.Status.Reason
		if reason == "" {
			reason = doc.Status.EvaluationError
		}
		return doc.Status.Allowed, reason, nil
	}
	res, err := b.Kube(ctx, c.canIArgs(kubeContext, allNamespaces), server.RunOptions{AllowExit: []int{0, 1}, Timeout: accessTimeout})
	if err != nil {
		return false, "", err
	}
	answer := strings.TrimSpace(res.Stdout)
	return res.Code == 0 && strings.HasPrefix(answer, "yes"), strings.TrimSpace(res.Stderr), nil
}

// whoAmI reads the identity; it is optional (older clusters have no SelfSubjectReview).
func whoAmI(b deps, ctx context.Context, kubeContext string) (string, []string) {
	var doc struct {
		Status struct {
			UserInfo struct {
				Username string   `json:"username"`
				Groups   []string `json:"groups"`
			} `json:"userInfo"`
		} `json:"status"`
	}
	if b.LiveReady() {
		raw, _, err := b.LiveSend(ctx, kubeContext, "POST", "/apis/authentication.k8s.io/v1/selfsubjectreviews", kobj.Obj{"apiVersion": "authentication.k8s.io/v1", "kind": "SelfSubjectReview"}, server.RawOptions{TimeoutMs: int(accessTimeout / time.Millisecond)})
		if err != nil || json.Unmarshal(raw, &doc) != nil {
			return "", nil
		}
	} else {
		res, err := b.Kube(ctx, []string{"--context=" + kubeContext, "auth", "whoami", "--output=json"}, server.RunOptions{Timeout: accessTimeout})
		if err != nil || json.Unmarshal([]byte(res.Stdout), &doc) != nil {
			return "", nil
		}
	}
	return doc.Status.UserInfo.Username, doc.Status.UserInfo.Groups
}

// prometheusNamespace is where the Prometheus service lives: the namespace chosen in Settings, else
// the usual one auto-detection looks in first.
func prometheusNamespace(b deps, kubeContext string) string {
	prefs, err := b.ReadPreferences()
	if err != nil {
		return "monitoring"
	}
	configured := kobj.ObjOf(kobj.ObjOf(prefs["prometheusByContext"])[kubeContext])
	if configured != nil && configured["mode"] == "service" {
		if ns, err := validate.Namespace(configured["namespace"], false); err == nil && ns != "" {
			return ns
		}
	}
	return "monitoring"
}

// foundAddons asks the scan, which a cluster that was opened has usually had. One that takes longer than
// the reviews may is left to finish on its own, and the add-ons' rows are left out this time.
func foundAddons(b deps, ctx context.Context, kubeContext, namespace string) map[string][]string {
	ctx, cancel := context.WithTimeout(ctx, accessTimeout)
	defer cancel()
	if namespace == "*" {
		namespace = ""
	}
	return addons.Found(ctx, b, kubeContext, namespace)
}

func accessCheckAll(b deps, ctx context.Context, kubeContext, namespace string) (accessAnswer, error) {
	found := foundAddons(b, ctx, kubeContext, namespace)
	ctx, cancel := context.WithTimeout(ctx, accessTimeout)
	defer cancel()
	requested := namespace
	if requested == "*" {
		requested = ""
	}
	promNS := prometheusNamespace(b, kubeContext)
	argo := b.HasArgoCD(ctx, kubeContext)
	var checks []accessCheck
	for _, c := range accessChecks {
		if _, runs := found[c.Addon]; (c.Argo && !argo) || (c.Addon != "" && !runs) {
			continue
		}
		checks = append(checks, c.resolved(requested, promNS, found))
	}
	results := make([]accessResult, len(checks))
	errs := make([]error, len(checks))
	sem := make(chan struct{}, accessParallelism)
	var wg sync.WaitGroup
	for i, c := range checks {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			allowed, reason, err := askAccess(b, ctx, kubeContext, c, requested == "")
			results[i] = accessResult{ID: c.ID, Feature: c.Feature, Verb: c.Verb, Resource: c.Resource, Subresource: c.Subresource, Group: c.Group, Namespace: c.Namespace, Allowed: allowed, Reason: reason}
			if err != nil {
				errs[i] = err
				results[i].Error = apierr.ShortError(err)
			}
		}()
	}
	wg.Wait()
	failed := 0
	var first error
	for _, err := range errs {
		if err != nil {
			failed++
			if first == nil {
				first = err
			}
		}
	}
	if failed == len(checks) && first != nil {
		return accessAnswer{}, first
	}
	user, groups := whoAmI(b, ctx, kubeContext)
	if groups == nil {
		groups = []string{}
	}
	return accessAnswer{User: user, Groups: groups, Namespace: namespace, Checks: results, CheckedAt: time.Now().UTC().Format(time.RFC3339), unscanned: found == nil}, nil
}

func routeAccessCheck(b deps, q *server.Request) (any, int, error) {
	kubeContext, err := validate.Text(q.Body["context"], "context")
	if err != nil {
		return nil, 0, err
	}
	namespace, err := validate.Namespace(q.Body["namespace"], true)
	if err != nil {
		return nil, 0, err
	}
	key := kubeContext + "\x00" + namespace
	refresh, _ := q.Body["refresh"].(bool)
	memoFor(b).mu.Lock()
	memo, ok := memoFor(b).m[key]
	memoFor(b).mu.Unlock()
	if ok && !refresh && time.Since(memo.at) < accessCacheTTL {
		return memo.answer, 200, nil
	}
	answer, err := accessCheckAll(b, q.Ctx, kubeContext, namespace)
	if err != nil {
		return nil, 0, err
	}
	// A partial answer (some checks timed out, or the scan did) is shown but not remembered.
	if answer.unscanned || slices.ContainsFunc(answer.Checks, func(c accessResult) bool { return c.Error != "" }) {
		return answer, 200, nil
	}
	memoFor(b).mu.Lock()
	if memoFor(b).m == nil {
		memoFor(b).m = map[string]accessMemo{}
	}
	now := time.Now()
	// Expired answers would only ever be replaced, never read: drop them while storing this one.
	for k, old := range memoFor(b).m {
		if now.Sub(old.at) >= accessCacheTTL {
			delete(memoFor(b).m, k)
		}
	}
	memoFor(b).m[key] = accessMemo{at: now, answer: answer}
	memoFor(b).mu.Unlock()
	return answer, 200, nil
}

func init() {
	// The kubeconfig behind a context name changed: its answers were about the old credentials.
	server.RegisterHooks(server.Hooks{Forget: func(b *server.Backend, kubeContext string) {
		c := memoFor(b)
		c.mu.Lock()
		server.ForgetKeys(c.m, kubeContext)
		c.mu.Unlock()
	}})
	server.RegisterRoutes(func(b *server.Backend, q *server.Request) (any, int, bool, error) {
		if q.Method != "POST" || q.Route != "/api/access/check" {
			return nil, 0, false, nil
		}
		v, status, err := routeAccessCheck(b, q)
		return v, status, true, err
	})
}
