// Package rabbitmq finds RabbitMQ management services in a cluster, reads their credentials and
// opens their consoles through a port forward: GET /api/rabbitmq, POST /api/rabbitmq/credentials
// and /api/rabbitmq/open.
package rabbitmq

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/HosHaggag/rubban/internal/apierr"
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
	rabbitSubstRE    = regexp.MustCompile(`\$\(`)
)

// rabbitMgmtPort is a Service port that serves the management console.
type rabbitMgmtPort struct {
	Port   int
	Name   string
	Scheme string
}

// rmqInt reads a JSON or YAML number (json.Number, float64 or int) as an int.
func rmqInt(v any) (int, bool) {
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

func rmqIsInt(v any, want int) bool {
	n, ok := rmqInt(v)
	return ok && n == want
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
		n, _ := rmqInt(p["port"])
		return &rabbitMgmtPort{Port: n, Name: kobj.StrOf(p["name"]), Scheme: scheme}
	}
	if p := find(func(p kobj.Obj) bool {
		return rmqIsInt(p["port"], 15672) || rmqIsInt(p["targetPort"], 15672) || rabbitMgmtPortNames[kobj.StrOf(p["name"])] || p["targetPort"] == "management"
	}); p != nil {
		return portOf(p, "http")
	}
	if p := find(func(p kobj.Obj) bool {
		return rmqIsInt(p["port"], 15671) || rmqIsInt(p["targetPort"], 15671) || rabbitTLSPortNames[kobj.StrOf(p["name"])]
	}); p != nil {
		return portOf(p, "https")
	}
	return nil
}

// rmqLess orders strings the way localeCompare does for the ASCII names in play: case-insensitively,
// then lower case before upper case.
func rmqLess(a, b string) bool {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	if la != lb {
		return la < lb
	}
	return a > b
}

func rabbitSelectorText(selector kobj.Obj) string {
	keys := make([]string, 0, len(selector))
	for k := range selector {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return rmqLess(keys[i], keys[j]) })
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + fmt.Sprint(selector[k])
	}
	return strings.Join(parts, ",")
}

func rabbitIsReady(pod kobj.Obj) bool {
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
			if rmqIsInt(kobj.ObjOf(p)["containerPort"], 15672) {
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
type rabbitSource struct {
	Type         string // secret, secret-envfrom, literal, default
	Secret       string
	Key          string
	Via          string
	Value        string
	Alternatives []string
	Fallback     string
}

func rabbitEnvSource(pod, container kobj.Obj, names []string) *rabbitSource {
	var env []kobj.Obj
	for _, e := range kobj.ListOf(container["env"]) {
		if m := kobj.ObjOf(e); m != nil {
			env = append(env, m)
		}
	}
	findEnv := func(name string) kobj.Obj {
		for _, e := range env {
			if kobj.StrOf(e["name"]) == name {
				return e
			}
		}
		return nil
	}
	for _, name := range names {
		entry := findEnv(name)
		if ref := kobj.ObjOf(kobj.ObjOf(entry["valueFrom"])["secretKeyRef"]); ref != nil {
			return &rabbitSource{Type: "secret", Secret: kobj.StrOf(ref["name"]), Key: kobj.StrOf(ref["key"]), Via: name}
		}
		if value, ok := entry["value"].(string); entry != nil && ok && !rabbitSubstRE.MatchString(value) {
			return &rabbitSource{Type: "literal", Via: name}
		}
		file := ""
		if f := findEnv(name + "_FILE"); f != nil {
			file = kobj.StrOf(f["value"])
		}
		if file == "" {
			continue
		}
		var mount kobj.Obj
		mountDir := ""
		for _, m := range kobj.ListOf(container["volumeMounts"]) {
			mm := kobj.ObjOf(m)
			dir := strings.TrimSuffix(kobj.StrOf(mm["mountPath"]), "/")
			if mm != nil && strings.HasPrefix(file, dir+"/") && (mount == nil || len(kobj.StrOf(mm["mountPath"])) > len(kobj.StrOf(mount["mountPath"]))) {
				mount, mountDir = mm, dir
			}
		}
		if mount == nil {
			continue
		}
		for _, v := range kobj.ListOf(kobj.ObjOf(pod["spec"])["volumes"]) {
			volume := kobj.ObjOf(v)
			if kobj.StrOf(volume["name"]) != kobj.StrOf(mount["name"]) {
				continue
			}
			secret := kobj.ObjOf(volume["secret"])
			if kobj.StrOf(secret["secretName"]) == "" {
				break
			}
			fileName := file[len(mountDir)+1:]
			key := fileName
			for _, i := range kobj.ListOf(secret["items"]) {
				if item := kobj.ObjOf(i); kobj.StrOf(item["path"]) == fileName {
					key = kobj.StrOf(item["key"])
					break
				}
			}
			return &rabbitSource{Type: "secret", Secret: kobj.StrOf(secret["secretName"]), Key: key, Via: name + "_FILE"}
		}
	}
	for _, item := range kobj.ListOf(container["envFrom"]) {
		ref := kobj.ObjOf(kobj.ObjOf(item)["secretRef"])
		if kobj.StrOf(ref["name"]) == "" {
			continue
		}
		prefix := kobj.StrOf(kobj.ObjOf(item)["prefix"])
		alternatives := make([]string, len(names))
		for i, n := range names {
			alternatives[i] = prefix + n
		}
		return &rabbitSource{Type: "secret-envfrom", Secret: kobj.StrOf(ref["name"]), Key: prefix + names[0], Alternatives: alternatives, Via: "envFrom"}
	}
	return nil
}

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
	if plan.Username = withFallback(rabbitEnvSource(pod, container, rabbitUserEnv), userDefault); plan.Username == nil {
		plan.Username = &rabbitSource{Type: "default", Value: userDefault}
	}
	if plan.Password = withFallback(rabbitEnvSource(pod, container, rabbitPassEnv), "guest"); plan.Password == nil {
		plan.Password = &rabbitSource{Type: "default", Value: "guest"}
	}
	return plan
}

func rabbitDescribeSource(source *rabbitSource) string {
	switch {
	case source == nil:
		return "unknown"
	case source.Type == "secret" || source.Type == "secret-envfrom":
		return "Secret " + source.Secret + " › " + source.Key
	case source.Type == "literal":
		return source.Via + " on the container"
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

type rabbitCandidate struct {
	service    kobj.Obj
	management *rabbitMgmtPort
	headless   bool
}

func rabbitDiscover(b backend, ctx context.Context, kubeContext, namespace string) ([]rabbitInstance, error) {
	list, err := b.ListObjects(ctx, kubeContext, "services", namespace, server.ListOptions{})
	if err != nil {
		return nil, err
	}
	// One instance per selector: prefer the regular Service over a headless twin.
	groups := map[string]*rabbitCandidate{}
	var order []string
	for _, item := range kobj.ListOf(list["items"]) {
		service := kobj.ObjOf(item)
		management := rabbitManagementPort(service)
		if service == nil || management == nil {
			continue
		}
		meta := kobj.ObjOf(service["metadata"])
		selector := rabbitSelectorText(kobj.ObjOf(kobj.ObjOf(service["spec"])["selector"]))
		if selector == "" {
			selector = kobj.StrOf(meta["name"])
		}
		key := kobj.StrOf(meta["namespace"]) + "|" + selector
		headless := kobj.StrOf(kobj.ObjOf(service["spec"])["clusterIP"]) == "None"
		current := groups[key]
		if current == nil {
			order = append(order, key)
		}
		if current == nil || (current.headless && !headless) || (current.headless == headless && management.Scheme == "http" && current.management.Scheme != "http") {
			groups[key] = &rabbitCandidate{service: service, management: management, headless: headless}
		}
	}
	instances := []rabbitInstance{}
	for _, key := range order {
		c := groups[key]
		meta := kobj.ObjOf(c.service["metadata"])
		ns, name := kobj.StrOf(meta["namespace"]), kobj.StrOf(meta["name"])
		selector := rabbitSelectorText(kobj.ObjOf(kobj.ObjOf(c.service["spec"])["selector"]))
		var pods []kobj.Obj
		if selector != "" {
			if podList, err := b.ListObjects(ctx, kubeContext, "pods", ns, server.ListOptions{LabelSelector: selector}); err == nil {
				for _, p := range kobj.ListOf(podList["items"]) {
					if m := kobj.ObjOf(p); m != nil {
						pods = append(pods, m)
					}
				}
			}
		}
		var pod kobj.Obj
		ready := 0
		for _, p := range pods {
			if rabbitIsReady(p) {
				ready++
				if pod == nil {
					pod = p
				}
			}
		}
		if pod == nil && len(pods) > 0 {
			pod = pods[0]
		}
		container := rabbitContainerOf(pod)
		if pod != nil && container == nil {
			continue // a Service on 15672 in front of something that is not RabbitMQ
		}
		plan := rabbitCredentialPlan(pod)
		instance := rabbitInstance{
			ID: ns + "/" + name, NS: ns, Service: name, Port: c.management.Port, PortName: c.management.Name, Scheme: c.management.Scheme, Headless: c.headless,
			Kind: "Service", Image: rabbitImageOf(container), Version: rabbitVersionOf(rabbitImageOf(container)), Pod: kobj.StrOf(kobj.ObjOf(pod["metadata"])["name"]),
		}
		if pod != nil {
			instance.Kind = plan.Kind
		}
		instance.Pods.Ready, instance.Pods.Total = ready, len(pods)
		for _, p := range kobj.ListOf(kobj.ObjOf(c.service["spec"])["ports"]) {
			if pm := kobj.ObjOf(p); rmqIsInt(pm["port"], 5672) || kobj.StrOf(pm["name"]) == "amqp" {
				if n, ok := rmqInt(pm["port"]); ok && n != 0 {
					instance.AMQPPort = &n
				}
				break
			}
		}
		instance.Login.Username = rabbitDescribeSource(plan.Username)
		instance.Login.Password = rabbitDescribeSource(plan.Password)
		instances = append(instances, instance)
	}
	sort.SliceStable(instances, func(i, j int) bool { return rmqLess(instances[i].ID, instances[j].ID) })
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

// rmqBase64 decodes Secret data the way Buffer.from(value, 'base64') does: padding and line breaks are optional.
func rmqBase64(value any) string {
	text, _ := value.(string)
	text = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, text)
	text = strings.TrimRight(text, "=")
	text = strings.NewReplacer("-", "+", "_", "/").Replace(text)
	data, _ := base64.RawStdEncoding.DecodeString(text)
	return strings.ToValidUTF8(string(data), "�")
}

func rabbitResolveValue(b backend, ctx context.Context, kubeContext, namespace string, source *rabbitSource) (string, error) {
	if source == nil {
		return "", nil
	}
	if source.Type == "default" || source.Type == "literal" {
		return source.Value, nil
	}
	data, err := b.ReadSecretData(ctx, kubeContext, namespace, source.Secret)
	if err != nil {
		return "", err
	}
	keys := source.Alternatives
	if keys == nil {
		keys = []string{source.Key}
	}
	key := ""
	for _, k := range keys {
		if _, ok := data[k]; ok {
			key = k
			break
		}
	}
	// envFrom Secrets may simply not set the variable; RabbitMQ then uses its default.
	if key == "" && source.Type == "secret-envfrom" {
		return source.Fallback, nil
	}
	if key == "" {
		return "", apierr.New(fmt.Sprintf("Secret %s has no %s key", source.Secret, strings.Join(keys, " or ")), 404)
	}
	return rmqBase64(data[key]), nil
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
	for _, source := range []*rabbitSource{plan.Username, plan.Password} {
		if source.Type != "literal" {
			continue
		}
		for _, e := range kobj.ListOf(container["env"]) {
			if m := kobj.ObjOf(e); kobj.StrOf(m["name"]) == source.Via {
				source.Value = kobj.StrOf(m["value"])
				break
			}
		}
	}
	if out.Username, err = rabbitResolveValue(b, ctx, kubeContext, namespace, plan.Username); err != nil {
		return out, err
	}
	if out.Password, err = rabbitResolveValue(b, ctx, kubeContext, namespace, plan.Password); err != nil {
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
				Spec:   forwards.Spec{Context: kubeContext, Namespace: namespace, Resource: "services", Name: instance.Service, RemotePort: instance.Port},
				Scheme: instance.Scheme,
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
