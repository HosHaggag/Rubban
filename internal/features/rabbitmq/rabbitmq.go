// Package rabbitmq finds RabbitMQ management services in a cluster, reads their credentials and
// opens their consoles through a port forward: GET /api/rabbitmq, POST /api/rabbitmq/credentials
// and /api/rabbitmq/open.
package rabbitmq

import (
	"context"
	"fmt"
	"regexp"
	"sort"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/features/consolelogin"
	"github.com/HosHaggag/rubban/internal/features/forwards"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/validate"
)

// backend is what this package needs from the server.
type backend interface {
	server.Cluster
	server.Secrets
}

// RabbitMQ management consoles in the cluster: find them, resolve the initial (default) login the
// deployment was created with, and open the console through a port forward plus an embed proxy.
//
// Instances are Services that expose the management port (15672, or a port named management /
// http-stats). The login is looked up, in order, from:
//   - the RabbitMQ Cluster Operator's "<cluster>-default-user" Secret (username / password keys);
//   - RABBITMQ_DEFAULT_USER / RABBITMQ_DEFAULT_PASS (official image) or RABBITMQ_USERNAME /
//     RABBITMQ_PASSWORD (Bitnami) on the RabbitMQ container: literal values, secretKeyRef,
//     envFrom Secrets, or *_FILE variables pointing into a mounted Secret;
//   - RabbitMQ's built-in guest / guest, which RabbitMQ accepts only from localhost - a port
//     forward arrives on the pod's loopback interface, so it works here.
//
// Lists never carry credential values; /api/rabbitmq/credentials returns them on request.

var (
	rabbitMgmtPortNames = map[string]bool{"management": true, "http-stats": true, "http-management": true, "mgmt": true, "rabbitmq-management": true}
	rabbitTLSPortNames  = map[string]bool{"management-tls": true, "https-stats": true, "management-https": true}
	rabbitUserEnv       = []string{"RABBITMQ_DEFAULT_USER", "RABBITMQ_USERNAME"}
	rabbitPassEnv       = []string{"RABBITMQ_DEFAULT_PASS", "RABBITMQ_PASSWORD"}

	rabbitImageRE    = regexp.MustCompile(`(?i)rabbitmq`)
	rabbitExporterRE = regexp.MustCompile(`(?i)exporter`)
	rabbitBitnamiRE  = regexp.MustCompile(`(?i)bitnami`)
	rabbitTagRE      = regexp.MustCompile(`:([^:@/]+)(?:@.*)?$`)
)

// rabbitLogin is the console's sign-in page. The page's own script handles the form: a native submit
// would put the password into the address.
var rabbitLogin = forwards.LoginForm{
	User: `input[name="username"]`, Password: `input[name="password"]`,
	SignedIn: `#logout, a[href="#/logout"]`,
	Failed:   `#login-status`, FailedText: `[Ff]ailed|[Nn]ot authorized|[Ii]nvalid`,
	Script: true,
}

// rabbitMgmtPort is a Service port that serves the management console.
type rabbitMgmtPort struct {
	Port   int
	Name   string
	Scheme string
}

func rabbitManagementPort(service kobj.Obj) *rabbitMgmtPort {
	ports := kobj.ListOf(kobj.ObjOf(service["spec"])["ports"])
	find := func(match func(p kobj.Obj) bool) kobj.Obj {
		for _, item := range ports {
			if p := kobj.ObjOf(item); p != nil && match(p) {
				return p
			}
		}
		return nil
	}
	portOf := func(p kobj.Obj, scheme string) *rabbitMgmtPort {
		n, _ := consolelogin.Int(p["port"])
		return &rabbitMgmtPort{Port: n, Name: kobj.StrOf(p["name"]), Scheme: scheme}
	}
	if p := find(func(p kobj.Obj) bool {
		return consolelogin.IsInt(p["port"], 15672) || consolelogin.IsInt(p["targetPort"], 15672) || rabbitMgmtPortNames[kobj.StrOf(p["name"])] || p["targetPort"] == "management"
	}); p != nil {
		return portOf(p, "http")
	}
	if p := find(func(p kobj.Obj) bool {
		return consolelogin.IsInt(p["port"], 15671) || consolelogin.IsInt(p["targetPort"], 15671) || rabbitTLSPortNames[kobj.StrOf(p["name"])]
	}); p != nil {
		return portOf(p, "https")
	}
	return nil
}

func rabbitImageOf(container kobj.Obj) string { return kobj.StrOf(container["image"]) }

func rabbitVersionOf(image string) string {
	if m := rabbitTagRE.FindStringSubmatch(image); m != nil {
		return m[1]
	}
	return ""
}

func rabbitContainerOf(pod kobj.Obj) kobj.Obj {
	containers := kobj.ListOf(kobj.ObjOf(pod["spec"])["containers"])
	var all []kobj.Obj
	for _, c := range containers {
		if m := kobj.ObjOf(c); m != nil {
			all = append(all, m)
		}
	}
	for _, c := range all {
		if image := rabbitImageOf(c); rabbitImageRE.MatchString(image) && !rabbitExporterRE.MatchString(image) {
			return c
		}
	}
	for _, c := range all {
		for _, p := range kobj.ListOf(c["ports"]) {
			if consolelogin.IsInt(kobj.ObjOf(p)["containerPort"], 15672) {
				return c
			}
		}
	}
	for _, c := range all {
		if rabbitImageRE.MatchString(kobj.StrOf(c["name"])) {
			return c
		}
	}
	return nil
}

// rabbitSource says where a credential comes from, without its value.
type rabbitSource = consolelogin.Source

// rabbitPlan is how to obtain the login of one pod.
type rabbitPlan struct {
	Kind     string
	Username *rabbitSource
	Password *rabbitSource
}

// rabbitCredentialPlan accepts a nil pod (a Service with no pods behind it).
func rabbitCredentialPlan(pod kobj.Obj) rabbitPlan {
	labels := kobj.ObjOf(kobj.ObjOf(pod["metadata"])["labels"])
	if kobj.StrOf(labels["app.kubernetes.io/part-of"]) == "rabbitmq" && kobj.StrOf(labels["app.kubernetes.io/name"]) != "" {
		secret := kobj.StrOf(labels["app.kubernetes.io/name"]) + "-default-user"
		return rabbitPlan{
			Kind:     "Cluster Operator",
			Username: &rabbitSource{Type: "secret", Secret: secret, Key: "username"},
			Password: &rabbitSource{Type: "secret", Secret: secret, Key: "password"},
		}
	}
	container := rabbitContainerOf(pod)
	bitnami := rabbitBitnamiRE.MatchString(rabbitImageOf(container))
	withFallback := func(source *rabbitSource, value string) *rabbitSource {
		if source != nil && source.Type == "secret-envfrom" {
			source.Fallback = value
		}
		return source
	}
	userDefault, kind := "guest", "RabbitMQ image"
	if bitnami {
		userDefault, kind = "user", "Bitnami"
	}
	plan := rabbitPlan{Kind: kind}
	if plan.Username = withFallback(consolelogin.FromEnv(pod, container, rabbitUserEnv), userDefault); plan.Username == nil {
		plan.Username = &rabbitSource{Type: "default", Value: userDefault}
	}
	if plan.Password = withFallback(consolelogin.FromEnv(pod, container, rabbitPassEnv), "guest"); plan.Password == nil {
		plan.Password = &rabbitSource{Type: "default", Value: "guest"}
	}
	return plan
}

func rabbitDescribeSource(source *rabbitSource) string {
	switch {
	case source == nil || source.Type != "default":
		return source.Describe()
	case source.Value == "guest":
		return "RabbitMQ default (guest)"
	}
	return "chart default (" + source.Value + ")"
}

type rabbitInstance struct {
	ID       string `json:"id"`
	NS       string `json:"namespace"`
	Service  string `json:"service"`
	Port     int    `json:"port"`
	PortName string `json:"portName"`
	Scheme   string `json:"scheme"`
	Headless bool   `json:"headless"`
	Kind     string `json:"kind"`
	Image    string `json:"image"`
	Version  string `json:"version"`
	Pods     struct {
		Ready int `json:"ready"`
		Total int `json:"total"`
	} `json:"pods"`
	Pod      string `json:"pod"`
	AMQPPort *int   `json:"amqpPort"`
	Login    struct {
		Username string `json:"username"`
		Password string `json:"password"`
	} `json:"login"`
}

func rabbitDiscover(b backend, ctx context.Context, kubeContext, namespace string) ([]rabbitInstance, error) {
	list, err := b.ListObjects(ctx, kubeContext, "services", namespace, server.ListOptions{})
	if err != nil {
		return nil, err
	}
	var found []consolelogin.Endpoint
	for _, item := range kobj.ListOf(list["items"]) {
		service := kobj.ObjOf(item)
		if management := rabbitManagementPort(service); service != nil && management != nil {
			found = append(found, consolelogin.Endpoint{Service: service, Port: management.Port, PortName: management.Name, Scheme: management.Scheme})
		}
	}
	instances := []rabbitInstance{}
	for _, c := range consolelogin.OnePerSelector(found) {
		meta := kobj.ObjOf(c.Service["metadata"])
		ns, name := kobj.StrOf(meta["namespace"]), kobj.StrOf(meta["name"])
		pods := consolelogin.PodsBehind(ctx, b, kubeContext, c)
		pod := pods.Pod
		container := rabbitContainerOf(pod)
		if pod != nil && container == nil {
			continue // a Service on 15672 in front of something that is not RabbitMQ
		}
		plan := rabbitCredentialPlan(pod)
		instance := rabbitInstance{
			ID: ns + "/" + name, NS: ns, Service: name, Port: c.Port, PortName: c.PortName, Scheme: c.Scheme, Headless: c.Headless(),
			Kind: "Service", Image: rabbitImageOf(container), Version: rabbitVersionOf(rabbitImageOf(container)), Pod: kobj.StrOf(kobj.ObjOf(pod["metadata"])["name"]),
		}
		if pod != nil {
			instance.Kind = plan.Kind
		}
		instance.Pods.Ready, instance.Pods.Total = pods.Ready, pods.Total
		for _, p := range kobj.ListOf(kobj.ObjOf(c.Service["spec"])["ports"]) {
			if pm := kobj.ObjOf(p); consolelogin.IsInt(pm["port"], 5672) || kobj.StrOf(pm["name"]) == "amqp" {
				if n, ok := consolelogin.Int(pm["port"]); ok && n != 0 {
					instance.AMQPPort = &n
				}
				break
			}
		}
		instance.Login.Username = rabbitDescribeSource(plan.Username)
		instance.Login.Password = rabbitDescribeSource(plan.Password)
		instances = append(instances, instance)
	}
	sort.SliceStable(instances, func(i, j int) bool { return consolelogin.Less(instances[i].ID, instances[j].ID) })
	return instances, nil
}

func rabbitInstanceFor(b backend, ctx context.Context, kubeContext, namespace, service string) (rabbitInstance, error) {
	instances, err := rabbitDiscover(b, ctx, kubeContext, namespace)
	if err != nil {
		return rabbitInstance{}, err
	}
	for _, instance := range instances {
		if instance.Service == service {
			return instance, nil
		}
	}
	return rabbitInstance{}, apierr.New(fmt.Sprintf("No RabbitMQ management Service named %s in %s", service, namespace), 404)
}

type rabbitCredentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Source   struct {
		Username string `json:"username"`
		Password string `json:"password"`
	} `json:"source"`
}

func rabbitCredentialsOf(b backend, ctx context.Context, kubeContext, namespace, service string) (rabbitCredentials, error) {
	var out rabbitCredentials
	instance, err := rabbitInstanceFor(b, ctx, kubeContext, namespace, service)
	if err != nil {
		return out, err
	}
	var pod kobj.Obj
	if instance.Pod != "" {
		list, err := b.ListObjects(ctx, kubeContext, "pods", namespace, server.ListOptions{FieldSelector: "metadata.name=" + instance.Pod})
		if err != nil {
			return out, err
		}
		if items := kobj.ListOf(list["items"]); len(items) > 0 {
			pod = kobj.ObjOf(items[0])
		}
	}
	plan := rabbitCredentialPlan(pod)
	container := rabbitContainerOf(pod)
	// Literal env values are read from the pod spec at reveal time only.
	plan.Username.ReadLiteral(container)
	plan.Password.ReadLiteral(container)
	if out.Username, err = consolelogin.Resolve(ctx, b, kubeContext, namespace, plan.Username); err != nil {
		return out, err
	}
	if out.Password, err = consolelogin.Resolve(ctx, b, kubeContext, namespace, plan.Password); err != nil {
		return out, err
	}
	out.Source.Username = rabbitDescribeSource(plan.Username)
	out.Source.Password = rabbitDescribeSource(plan.Password)
	return out, nil
}

func init() {
	server.RegisterRoutes(func(b *server.Backend, q *server.Request) (any, int, bool, error) {
		switch {
		case q.Method == "GET" && q.Route == "/api/rabbitmq":
			kubeContext, err := validate.Text(q.Q("context"), "context")
			if err != nil {
				return nil, 0, true, err
			}
			namespace, err := validate.Namespace(q.Q("namespace"), true)
			if err != nil {
				return nil, 0, true, err
			}
			if namespace == "" {
				namespace = "*"
			}
			items, err := rabbitDiscover(b, q.Ctx, kubeContext, namespace)
			if err != nil {
				return nil, 0, true, err
			}
			return kobj.Obj{"items": items}, 200, true, nil
		case q.Method == "POST" && q.Route == "/api/rabbitmq/credentials":
			kubeContext, namespace, service, err := rabbitTarget(q)
			if err != nil {
				return nil, 0, true, err
			}
			creds, err := rabbitCredentialsOf(b, q.Ctx, kubeContext, namespace, service)
			if err != nil {
				return nil, 0, true, err
			}
			return creds, 200, true, nil
		case q.Method == "POST" && q.Route == "/api/rabbitmq/open":
			kubeContext, namespace, service, err := rabbitTarget(q)
			if err != nil {
				return nil, 0, true, err
			}
			instance, err := rabbitInstanceFor(b, q.Ctx, kubeContext, namespace, service)
			if err != nil {
				return nil, 0, true, err
			}
			opened, err := forwards.OpenEmbedded(b, q.Ctx, forwards.ConsoleSpec{
				Spec:       forwards.Spec{Context: kubeContext, Namespace: namespace, Resource: "services", Name: instance.Service, RemotePort: instance.Port},
				Scheme:     instance.Scheme,
				Login:      &rabbitLogin,
				PageScript: "rabbitmq",
				Credentials: func(ctx context.Context) (any, error) {
					return rabbitCredentialsOf(b, ctx, kubeContext, namespace, instance.Service)
				},
			})
			if err != nil {
				return nil, 0, true, err
			}
			return opened, 200, true, nil
		}
		return nil, 0, false, nil
	})
}

func rabbitTarget(q *server.Request) (kubeContext, namespace, service string, err error) {
	if kubeContext, err = validate.Text(q.Body["context"], "context"); err != nil {
		return
	}
	if namespace, err = validate.Namespace(q.Body["namespace"], false); err != nil {
		return
	}
	service, err = validate.Name(q.Body["service"], "service")
	return
}
