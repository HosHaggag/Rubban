package addons

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/features/consolelogin"
	"github.com/HosHaggag/rubban/internal/features/forwards"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/validate"
)

// consoleReader is what listing consoles and reading their logins needs from the server.
type consoleReader interface {
	server.Cluster
	server.Secrets
}

// instance is one console of a cluster as the list answers it. Login says where the login comes from,
// never what it is.
type instance struct {
	ID        string `json:"id"`
	Namespace string `json:"namespace"`
	Service   string `json:"service"`
	Port      int    `json:"port"`
	PortName  string `json:"portName"`
	Scheme    string `json:"scheme"`
	Headless  bool   `json:"headless"`
	Kind      string `json:"kind"` // what runs its pods: StatefulSet, Deployment …; "Service" without pods
	Pods      struct {
		Ready int `json:"ready"`
		Total int `json:"total"`
	} `json:"pods"`
	Pod     string              `json:"pod"`
	Image   string              `json:"image"`
	Version string              `json:"version"`
	Path    string              `json:"path"`
	Note    string              `json:"note"`
	Login   *consolelogin.Where `json:"login"`

	prefix string // the path the product was told to live under, "" for none
}

// instances lists the consoles of one kind in a namespace, or in all of them ("*").
func (c *Console) instances(ctx context.Context, b consoleReader, kubeContext, namespace string) ([]instance, error) {
	var services []kobj.Obj
	seen := map[string]bool{} // a Service can have the labels of two selectors
	for _, selector := range c.selectors() {
		list, err := b.ListObjects(ctx, kubeContext, "services", namespace, server.ListOptions{LabelSelector: selector})
		if err != nil {
			return nil, err
		}
		for _, item := range kobj.ListOf(list["items"]) {
			s := kobj.ObjOf(item)
			meta := kobj.ObjOf(s["metadata"])
			if id := kobj.StrOf(meta["namespace"]) + "/" + kobj.StrOf(meta["name"]); s != nil && !seen[id] {
				seen[id], services = true, append(services, s)
			}
		}
	}
	endpoints := c.endpoints(services)
	out := make([]instance, len(endpoints))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i, e := range endpoints {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			out[i] = c.instance(e, consolelogin.PodsBehind(ctx, b, kubeContext, e))
		}()
	}
	wg.Wait()
	slices.SortFunc(out, func(a, b instance) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (c *Console) instance(e consolelogin.Endpoint, pods consolelogin.Pods) instance {
	meta := kobj.ObjOf(e.Service["metadata"])
	_, targetPort, _ := c.endpoint(e.Service)
	container := c.Login.ContainerBehind(pods.Pod, targetPort)
	podMeta := kobj.ObjOf(pods.Pod["metadata"])
	out := instance{
		Namespace: kobj.StrOf(meta["namespace"]), Service: kobj.StrOf(meta["name"]),
		Port: e.Port, PortName: e.PortName, Scheme: e.Scheme, Headless: e.Headless(), Kind: controllerOf(pods.Pod),
		Pod: kobj.StrOf(podMeta["name"]), Image: kobj.StrOf(container["image"]), Note: c.Note, prefix: servedUnder(container),
	}
	out.Path = out.prefix + c.path()
	out.ID = out.Namespace + "/" + out.Service
	out.Pods.Ready, out.Pods.Total = pods.Ready, pods.Total
	if c.Scheme == "" && out.Scheme == "http" && probedByHTTPS(container, targetPort) {
		out.Scheme = "https"
	}
	if out.Version = kobj.StrOf(kobj.ObjOf(podMeta["labels"])["app.kubernetes.io/version"]); out.Version == "" {
		out.Version = tagOf(out.Image)
	}
	if c.Login != nil {
		out.Login = c.Login.Where(consolelogin.Target{Service: e.Service, Pod: pods.Pod, Container: container})
	}
	return out
}

// controllerOf is the kind of workload a pod belongs to; the ReplicaSet of a Deployment counts as the
// Deployment.
func controllerOf(pod kobj.Obj) string {
	if pod == nil {
		return "Service"
	}
	for _, item := range kobj.ListOf(kobj.ObjOf(pod["metadata"])["ownerReferences"]) {
		if owner := kobj.ObjOf(item); owner["controller"] == true {
			if kind := kobj.StrOf(owner["kind"]); kind != "ReplicaSet" {
				return kind
			}
			return "Deployment"
		}
	}
	return "Pod"
}

// The operator puts spec.routePrefix in front of the pod's health checks: /prometheus/-/ready. What
// stands there goes into an address, so nothing but plain path segments counts.
var healthCheckRE = regexp.MustCompile(`^((?:/[A-Za-z0-9_][A-Za-z0-9._~-]*)+)/-/(?:ready|healthy)$`)

// servedUnder is the path a Prometheus or an Alertmanager was told to live under, "" for none.
func servedUnder(container kobj.Obj) string {
	for _, probe := range []string{"readinessProbe", "livenessProbe"} {
		get := kobj.ObjOf(kobj.ObjOf(container[probe])["httpGet"])
		if m := healthCheckRE.FindStringSubmatch(kobj.StrOf(get["path"])); m != nil {
			return m[1]
		}
	}
	return ""
}

// probedByHTTPS reports whether the container's own health checks use https on the console's port: the
// kubelet knows what the port speaks when neither its number nor its name says it (Argo Workflows).
func probedByHTTPS(container kobj.Obj, targetPort any) bool {
	names := []any{targetPort}
	for _, item := range kobj.ListOf(container["ports"]) {
		p := kobj.ObjOf(item)
		if number, ok := consolelogin.Int(targetPort); p["name"] == targetPort || (ok && consolelogin.IsInt(p["containerPort"], number)) {
			names = append(names, p["name"], p["containerPort"])
		}
	}
	for _, probe := range []string{"readinessProbe", "livenessProbe"} {
		get := kobj.ObjOf(kobj.ObjOf(container[probe])["httpGet"])
		if !strings.EqualFold(kobj.StrOf(get["scheme"]), "https") {
			continue
		}
		for _, name := range names {
			if name != nil && fmt.Sprint(name) == fmt.Sprint(get["port"]) {
				return true
			}
		}
	}
	return false
}

var tagRE = regexp.MustCompile(`:([^:@/]+)(?:@.*)?$`)

func tagOf(image string) string {
	if m := tagRE.FindStringSubmatch(image); m != nil {
		return m[1]
	}
	return ""
}

// pathsUnder is Paths for a product that lives under a path of its own.
func (c *Console) pathsUnder(prefix string) []string {
	if prefix == "" || len(c.Paths) == 0 {
		return c.Paths
	}
	out := []string{prefix + "$"} // where the product leads to its start page
	for _, p := range c.Paths {
		out = append(out, prefix+p)
	}
	return out
}

// consoleTarget is one Service named by a request, checked against the catalog.
type consoleTarget struct {
	console    *Console
	context    string
	endpoint   consolelogin.Endpoint
	targetPort any
}

// target reads the named Service and refuses one that is not this console: these routes open tunnels
// and read logins, so they take nothing the catalog does not describe.
func (c *Console) target(ctx context.Context, b server.Cluster, kubeContext, namespace, service string) (consoleTarget, error) {
	object, err := b.GetObject(ctx, kubeContext, "services", namespace, service)
	if err != nil {
		return consoleTarget{}, err
	}
	e, targetPort, ok := c.endpoint(object)
	if !ok {
		return consoleTarget{}, apierr.New(fmt.Sprintf("Service %s in %s is not %s.", service, namespace, c.Title), 404)
	}
	return consoleTarget{console: c, context: kubeContext, endpoint: e, targetPort: targetPort}, nil
}

// credentials reads the console's login now.
func (t consoleTarget) credentials(ctx context.Context, b consoleReader) (consolelogin.Credentials, error) {
	login := t.console.Login
	if login == nil {
		return consolelogin.Credentials{}, consolelogin.ErrNone
	}
	pods := consolelogin.PodsBehind(ctx, b, t.context, t.endpoint)
	return login.Read(ctx, b, t.context, consolelogin.Target{Service: t.endpoint.Service, Pod: pods.Pod, Container: login.ContainerBehind(pods.Pod, t.targetPort)})
}

// opener is what opening a console inside Rubban needs from the server.
type opener interface {
	forwards.Backend
	consoleReader
}

// opened is what the page needs to show the console: the proxy in front of the tunnel, and where to start.
type opened struct {
	forwards.Opened
	Path string `json:"path"`
}

// open starts the tunnel and the proxy in front of it, or finds the ones that run. The pods are read
// for what the list reads them for: what the port speaks, and the path the product lives under.
func (t consoleTarget) open(ctx context.Context, b opener) (opened, error) {
	c := t.console
	i := c.instance(t.endpoint, consolelogin.PodsBehind(ctx, b, t.context, t.endpoint))
	spec := forwards.ConsoleSpec{
		Spec:   forwards.Spec{Context: t.context, Namespace: i.Namespace, Resource: "services", Name: i.Service, RemotePort: i.Port},
		Scheme: i.Scheme, Path: i.Path, ReadOnly: c.ReadOnly, Paths: c.pathsUnder(i.prefix),
	}
	if c.Login != nil {
		spec.Login = &c.Login.Form
		spec.Credentials = func(ctx context.Context) (any, error) { return t.credentials(ctx, b) }
	}
	out, err := forwards.OpenEmbedded(b, ctx, spec)
	return opened{out, i.Path}, err
}

// --- the routes ------------------------------------------------------------------------------

// consoleOf finds the console a request names.
func consoleOf(addon, console any) (*Console, error) {
	a := addonByID(kobj.StrOf(addon))
	if a == nil {
		return nil, apierr.New("Rubban has no add-on of this name.", 404)
	}
	c := a.console(kobj.StrOf(console))
	if c == nil {
		return nil, apierr.New(a.Name+" has no console of this name.", 404)
	}
	return c, nil
}

func routeConsoles(b consoleReader, q *server.Request) (any, error) {
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, err
	}
	namespace, err := validate.Namespace(q.Q("namespace"), true)
	if err != nil {
		return nil, err
	}
	c, err := consoleOf(q.Q("addon"), q.Q("console"))
	if err != nil {
		return nil, err
	}
	if namespace == "" {
		namespace = "*"
	}
	items, err := c.instances(q.Ctx, b, kubeContext, namespace)
	if err != nil {
		return nil, err
	}
	return kobj.Obj{"items": items}, nil
}

// consoleTargetOf checks the body of the console routes and reads the Service it names.
func consoleTargetOf(b server.Cluster, q *server.Request, wanted func(c *Console) error) (consoleTarget, error) {
	kubeContext, err := validate.Text(q.Body["context"], "context")
	if err != nil {
		return consoleTarget{}, err
	}
	namespace, err := oneNamespace(q.Body["namespace"])
	if err != nil {
		return consoleTarget{}, err
	}
	service, err := validate.Name(q.Body["service"], "service")
	if err != nil {
		return consoleTarget{}, err
	}
	c, err := consoleOf(q.Body["addon"], q.Body["console"])
	if err != nil {
		return consoleTarget{}, err
	}
	if wanted != nil {
		if err := wanted(c); err != nil {
			return consoleTarget{}, err
		}
	}
	return c.target(q.Ctx, b, kubeContext, namespace, service)
}

func oneNamespace(v any) (string, error) {
	namespace, err := validate.Namespace(v, false)
	if err == nil && namespace == "" {
		err = apierr.Bad("namespace is required")
	}
	return namespace, err
}

func routeCredentials(b consoleReader, q *server.Request) (any, error) {
	t, err := consoleTargetOf(b, q, nil)
	if err != nil {
		return nil, err
	}
	return t.credentials(q.Ctx, b)
}

func routeOpen(b opener, q *server.Request) (any, error) {
	t, err := consoleTargetOf(b, q, func(c *Console) error {
		if c.Opens != opensInside {
			return apierr.Bad(c.Title + " opens in the browser, through a port forward.")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return t.open(q.Ctx, b)
}
