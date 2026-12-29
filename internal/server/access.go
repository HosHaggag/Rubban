package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/live"
	"github.com/HosHaggag/rubban/internal/validate"
)

// Cluster access used by route handlers. Every helper prefers the live layer (internal/live: a
// kubectl-proxy transport with shared watches) and falls back to one-shot kubectl only when the proxy
// process could not be spawned (503) or did not start in time (504), never when the cluster answered
// with an error, including a failed proxy handshake (502).

// ListOptions filters a list request.
type ListOptions struct {
	LabelSelector, FieldSelector string
	MetadataOnly                 bool // names, labels and the rest of the metadata; the kubectl fallback reads the objects
}

// MetadataOnlyAccept asks the API server for a PartialObjectMetadataList: names and metadata only.
const MetadataOnlyAccept = live.MetadataOnlyAccept

// RawOptions tunes a raw API request.
type RawOptions struct {
	Accept    string // Accept header for the live transport; ignored by the kubectl fallback
	TimeoutMs int    // 0 = default
}

func (o ListOptions) args() []string {
	var args []string
	if o.LabelSelector != "" {
		args = append(args, "--selector="+o.LabelSelector)
	}
	if o.FieldSelector != "" {
		args = append(args, "--field-selector="+o.FieldSelector)
	}
	return args
}

// LiveProblem turns a live-layer error into the Problem the API answers with.
func LiveProblem(err error) error {
	var le *live.Error
	if errors.As(err, &le) {
		status := le.Status
		if status == 0 {
			status = 502
		}
		p := apierr.New(le.Message, status)
		if failure, ok := classifyAuthFailure(le.Message); ok || le.KubeStatus == 401 {
			if !ok {
				failure = authFailure{Kind: "unauthorized"}
			}
			p.Code, p.Plugin = "credentials", failure.Plugin
		}
		return p
	}
	return err
}

// viaLive runs read on the live layer and falls back to kubectl only when the proxy is unavailable.
// Without a live layer it just runs the fallback.
func viaLive[T any](b *Backend, read func(l *live.Live) (T, error), fallback func() (T, error)) (T, error) {
	if b.live == nil {
		return fallback()
	}
	v, err := read(b.live)
	if err == nil {
		return v, nil
	}
	var le *live.Error
	if errors.As(err, &le) && le.ProxyUnavailable && le.Status != 502 {
		return fallback()
	}
	var zero T
	return zero, LiveProblem(err)
}

// ListObjects lists a resource (namespace "" or "*" = all namespaces). The context is already validated.
func (b *Backend) ListObjects(ctx context.Context, kubeContext, resource, namespace string, o ListOptions) (kobj.Obj, error) {
	namespace, err := validate.Namespace(namespace, true)
	if err != nil {
		return nil, err
	}
	return viaLive(b, func(l *live.Live) (kobj.Obj, error) {
		return l.List(ctx, kubeContext, resource, namespace, live.ListOptions{LabelSelector: o.LabelSelector, FieldSelector: o.FieldSelector, MetadataOnly: o.MetadataOnly})
	}, func() (kobj.Obj, error) { return b.listObjectsKubectl(ctx, kubeContext, resource, namespace, o) })
}

// Watched is a resource in every namespace as a watch some view keeps open already holds it, without
// asking the cluster; ok is false when there is none, and the resource has to be listed.
func (b *Backend) Watched(ctx context.Context, kubeContext, resource string) (list kobj.Obj, ok bool) {
	if b.live == nil {
		return nil, false
	}
	return b.live.Watched(ctx, kubeContext, resource)
}

func (b *Backend) listObjectsKubectl(ctx context.Context, kubeContext, resource, namespace string, o ListOptions) (kobj.Obj, error) {
	nsArgs, err := validate.NamespaceArgs(namespace, true)
	if err != nil {
		return nil, err
	}
	// --all-namespaces belongs to get, not kubectl's root/plugin parser.
	args := append(append([]string{"get", resource, "--context=" + kubeContext}, nsArgs...), o.args()...)
	res, err := b.Kube(ctx, append(args, "--output=json"), RunOptions{MaxBytes: listOutputLimit})
	if err != nil {
		return nil, err
	}
	return parseObject(res, "kubectl")
}

// GetObject reads one object. For namespaced resources namespace must be set; "" means cluster scoped.
func (b *Backend) GetObject(ctx context.Context, kubeContext, resource, namespace, name string) (kobj.Obj, error) {
	namespace, err := validate.Namespace(namespace, false)
	if err != nil {
		return nil, err
	}
	return viaLive(b, func(l *live.Live) (kobj.Obj, error) {
		return l.Get(ctx, kubeContext, resource, namespace, name)
	}, func() (kobj.Obj, error) { return b.getObjectKubectl(ctx, kubeContext, resource, namespace, name) })
}

func (b *Backend) getObjectKubectl(ctx context.Context, kubeContext, resource, namespace, name string) (kobj.Obj, error) {
	nsArgs, err := validate.NamespaceArgs(namespace, false)
	if err != nil {
		return nil, err
	}
	args := append(append([]string{"--context=" + kubeContext}, nsArgs...), "get", resource, name, "--output=json")
	res, err := b.Kube(ctx, args, RunOptions{})
	if err != nil {
		return nil, err
	}
	return parseObject(res, "kubectl")
}

// RawGet reads an API path (for example /apis/metrics.k8s.io/v1beta1/nodes) and decodes the JSON body.
func (b *Backend) RawGet(ctx context.Context, kubeContext, apiPath string, o RawOptions) (any, error) {
	if !strings.HasPrefix(apiPath, "/") || strings.ContainsRune(apiPath, 0) {
		return nil, apierr.Bad("Invalid Kubernetes API path")
	}
	return viaLive(b, func(l *live.Live) (any, error) {
		return l.Raw(ctx, kubeContext, apiPath, o.live())
	}, func() (any, error) {
		res, err := b.Kube(ctx, o.kubectl(kubeContext, apiPath), RunOptions{})
		if err != nil {
			return nil, err
		}
		return parseJSON(res, "Kubernetes API")
	})
}

// RawText reads an API path whose answer is not JSON, such as the metrics page of a pod
// (/api/v1/namespaces/<ns>/pods/<pod>:<port>/proxy/metrics), and returns it as it is, at most 4 MiB.
func (b *Backend) RawText(ctx context.Context, kubeContext, apiPath string, o RawOptions) (string, error) {
	if !strings.HasPrefix(apiPath, "/") || strings.ContainsRune(apiPath, 0) {
		return "", apierr.Bad("Invalid Kubernetes API path")
	}
	return viaLive(b, func(l *live.Live) (string, error) {
		return l.RawText(ctx, kubeContext, apiPath, o.live())
	}, func() (string, error) {
		res, err := b.Kube(ctx, o.kubectl(kubeContext, apiPath), RunOptions{MaxBytes: 4 * 1024 * 1024})
		return res.Stdout, err
	})
}

func (o RawOptions) live() live.RawOptions {
	return live.RawOptions{Accept: o.Accept, Timeout: time.Duration(o.TimeoutMs) * time.Millisecond}
}

// kubectl is the command line that reads an API path without the live layer.
func (o RawOptions) kubectl(kubeContext, apiPath string) []string {
	args := []string{"--context=" + kubeContext, "get", "--raw=" + apiPath}
	if o.TimeoutMs > 0 {
		args = append(args, "--request-timeout="+itoa(o.TimeoutMs/1000)+"s")
	}
	return args
}

// ReadSecretData returns the (base64) data map of a Secret.
func (b *Backend) ReadSecretData(ctx context.Context, kubeContext, namespace, name string) (map[string]any, error) {
	namespace, err := validate.Namespace(namespace, false)
	if err != nil {
		return nil, err
	}
	secret, err := viaLive(b, func(l *live.Live) (any, error) {
		return l.Raw(ctx, kubeContext, "/api/v1/namespaces/"+pathEscape(namespace)+"/secrets/"+pathEscape(name), live.RawOptions{})
	}, func() (any, error) {
		return b.getObjectKubectl(ctx, kubeContext, "secret", namespace, name)
	})
	if err != nil {
		return nil, err
	}
	data := kobj.ObjOf(kobj.ObjOf(secret)["data"])
	if data == nil {
		data = kobj.Obj{}
	}
	return data, nil
}

// liveRequest sends a request through the live layer and returns the JSON answer and its HTTP status.
// Kubernetes errors (for example a 429 from a PodDisruptionBudget) come back as Problems carrying that
// status. Without the live layer there is no safe equivalent, so the caller gets a 503 and the UI
// explains the feature needs the live connection.
func (b *Backend) liveRequest(ctx context.Context, kubeContext, method, apiPath string, body any, o RawOptions) (json.RawMessage, int, error) {
	if b.live == nil {
		return nil, 0, apierr.New("This action needs the live cluster connection, which is not available.", 503)
	}
	if !strings.HasPrefix(apiPath, "/") || strings.ContainsRune(apiPath, 0) {
		return nil, 0, apierr.Bad("Invalid Kubernetes API path")
	}
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return nil, 0, apierr.Bad("Invalid request body")
		}
	}
	raw, status, err := b.live.Do(ctx, kubeContext, method, apiPath, payload, o.live())
	if err != nil {
		return nil, 0, LiveProblem(err)
	}
	return raw, status, nil
}

// liveAvailable reports whether liveRequest can work.
func (b *Backend) liveAvailable() bool { return b.live != nil }

func itoa(n int) string { return strconv.Itoa(n) }

// pathEscape escapes one URL path segment like encodeURIComponent.
func pathEscape(s string) string { return strings.ReplaceAll(url.PathEscape(s), "+", "%2B") }

// servedKind is one kind from a cluster's discovery.
type servedKind struct {
	id         string // plural.group, or the bare plural in the core group
	namespaced bool
}

// servedKinds lists what the cluster serves: the live layer's discovery, which it keeps for a few
// minutes, or kubectl's.
func (b *Backend) servedKinds(ctx context.Context, kubeContext string) ([]servedKind, error) {
	kind := func(name, group string, namespaced bool) servedKind {
		if group != "" {
			name += "." + group
		}
		return servedKind{name, namespaced}
	}
	return viaLive(b, func(l *live.Live) ([]servedKind, error) {
		d, err := l.Discover(ctx, kubeContext, false)
		if err != nil {
			return nil, err
		}
		out := make([]servedKind, 0, len(d.Resources))
		for _, r := range d.Resources {
			out = append(out, kind(r.Name, r.Group, r.Namespaced))
		}
		return out, nil
	}, func() ([]servedKind, error) {
		v, _, err := b.DiscoverViaKubectl(ctx, []string{"--context=" + kubeContext})
		if err != nil {
			return nil, err
		}
		if ctx.Err() != nil { // half a discovery is not an answer
			return nil, apierr.New("Kubernetes discovery was not finished in time", 504)
		}
		var out []servedKind
		for _, r := range kobj.ObjOf(v)["resources"].([]discoveredResource) {
			out = append(out, kind(r.Name, r.Group, r.Namespaced))
		}
		return out, nil
	})
}

// ServedResources is the set of kinds the cluster serves, in any version, each as plural.group
// ("certificates.cert-manager.io"; the bare plural in the core group).
func (b *Backend) ServedResources(ctx context.Context, kubeContext string) (map[string]bool, error) {
	kinds, err := b.servedKinds(ctx, kubeContext)
	if err != nil {
		return nil, err
	}
	served := make(map[string]bool, len(kinds))
	for _, k := range kinds {
		served[k.id] = true
	}
	return served, nil
}

// ServedNamespaced reports whether objects of a served kind (plural.group) live in namespaces. A kind
// the cluster does not serve is a 404.
func (b *Backend) ServedNamespaced(ctx context.Context, kubeContext, resource string) (bool, error) {
	kinds, err := b.servedKinds(ctx, kubeContext)
	if err != nil {
		return false, err
	}
	for _, k := range kinds {
		if k.id == resource {
			return k.namespaced, nil
		}
	}
	return false, apierr.New(`This cluster does not serve the resource type "`+resource+`"`, 404)
}

// ForgetServed drops the discovery kept for a context, so the next read asks the cluster what it
// serves now. Watches and the connection stay.
func (b *Backend) ForgetServed(kubeContext string) { b.live.ForgetDiscovery(kubeContext) }

// HasArgoCD reports whether discovery knows applications.argoproj.io. A discovery failure counts as no.
func (b *Backend) HasArgoCD(ctx context.Context, kubeContext string) bool {
	served, err := b.ServedResources(ctx, kubeContext)
	return err == nil && served["applications.argoproj.io"]
}
