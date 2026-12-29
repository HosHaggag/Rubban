package addons

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/HosHaggag/rubban/internal/kobj"
)

type labels = map[string]string

// svc builds a Service. Each port is "name:port", "name:port:targetPort" or ":port" without a name; the
// selector is the labels in sel, and a name that starts with "headless " has no address of its own.
func svc(namespace, name string, l, sel labels, ports ...string) kobj.Obj {
	obj := func(m labels) kobj.Obj {
		out := kobj.Obj{}
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	name, headless := strings.CutPrefix(name, "headless ")
	spec := kobj.Obj{"clusterIP": "10.0.0.7", "selector": obj(sel)}
	if headless {
		spec["clusterIP"] = "None"
	}
	list := []any{}
	for _, p := range ports {
		parts := strings.Split(p, ":")
		port := kobj.Obj{}
		if parts[0] != "" {
			port["name"] = parts[0]
		}
		var number, target int
		fmt.Sscan(parts[1], &number)
		port["port"] = number
		if len(parts) > 2 {
			if n, _ := fmt.Sscan(parts[2], &target); n == 1 {
				port["targetPort"] = target
			} else {
				port["targetPort"] = parts[2]
			}
		}
		list = append(list, port)
	}
	spec["ports"] = list
	return kobj.Obj{"metadata": kobj.Obj{"name": name, "namespace": namespace, "labels": obj(l)}, "spec": spec}
}

func run(kind, namespace, name string, l labels) workload {
	return workload{Kind: kind, Namespace: namespace, Name: name, labels: l}
}

func helm(name, instance, chart string) labels {
	return labels{"app.kubernetes.io/name": name, "app.kubernetes.io/instance": instance, "helm.sh/chart": chart}
}

func component(l labels, name string) labels {
	out := labels{"app.kubernetes.io/component": name}
	for k, v := range l {
		out[k] = v
	}
	return out
}

func kindsOf(ids ...string) map[string]bool {
	out := map[string]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out
}

// The products of a cluster as they are installed there: Helm labels, operators' labels, the names and
// ports of the Services.
func TestEveryProductOfAClusterIsFound(t *testing.T) {
	sw := helm("seaweedfs", "seaweedfs", "seaweedfs-4.59.0")
	argo := func(name string) labels {
		return labels{"app.kubernetes.io/name": name, "app.kubernetes.io/instance": "argocd", "app.kubernetes.io/part-of": "argocd", "helm.sh/chart": "argo-cd-8.5.2", "app.kubernetes.io/version": "v3.1.5"}
	}
	stack := func(app string) labels {
		return labels{"app": "kube-prometheus-stack-" + app, "app.kubernetes.io/instance": "prometheus-stack", "app.kubernetes.io/part-of": "kube-prometheus-stack", "release": "prometheus-stack"}
	}
	for _, c := range []struct {
		name      string
		served    map[string]bool
		workloads []workload
		services  []kobj.Obj
		want      map[string]finding
	}{
		{
			name:      "Argo CD",
			served:    kindsOf("applications.argoproj.io", "applicationsets.argoproj.io", "appprojects.argoproj.io", "deployments.apps"),
			workloads: []workload{run("StatefulSet", "argocd", "argocd-application-controller", argo("argocd-application-controller")), run("Deployment", "argocd", "argocd-server", argo("argocd-server"))},
			services: []kobj.Obj{svc("argocd", "argocd-server", argo("argocd-server"), labels{"app.kubernetes.io/name": "argocd-server"}, "http:80:8080", "https:443:8080"),
				svc("argocd", "argocd-repo-server", argo("argocd-repo-server"), labels{"app.kubernetes.io/name": "argocd-repo-server"}, "tcp-repo-server:8081")},
			want: map[string]finding{"argocd": {Version: "v3.1.5", Namespaces: []string{"argocd"}, Consoles: map[string]int{},
				Evidence: []string{"Kind applications.argoproj.io", "Service argocd-repo-server in argocd", "Service argocd-server in argocd", "StatefulSet argocd-application-controller in argocd", "Deployment argocd-server in argocd"}}},
		},
		{
			name:   "RabbitMQ from its Cluster Operator",
			served: kindsOf("rabbitmqclusters.rabbitmq.com"),
			workloads: []workload{run("StatefulSet", "fms", "fms-mq-server", labels{"app.kubernetes.io/name": "fms-mq", "app.kubernetes.io/component": "rabbitmq", "app.kubernetes.io/part-of": "rabbitmq"}),
				run("Deployment", "rabbitmq-system", "rabbitmq-cluster-operator", labels{"app.kubernetes.io/name": "rabbitmq-cluster-operator", "app.kubernetes.io/part-of": "rabbitmq"})},
			services: []kobj.Obj{svc("fms", "fms-mq", labels{"app.kubernetes.io/name": "fms-mq", "app.kubernetes.io/part-of": "rabbitmq"}, labels{"app.kubernetes.io/name": "fms-mq"}, "amqp:5672", "management:15672")},
			want: map[string]finding{"rabbitmq": {Namespaces: []string{"fms", "rabbitmq-system"}, Consoles: map[string]int{},
				Evidence: []string{"Deployment rabbitmq-cluster-operator in rabbitmq-system", "Kind rabbitmqclusters.rabbitmq.com", "Service fms-mq in fms", "StatefulSet fms-mq-server in fms"}}},
		},
		{
			name:     "RabbitMQ known by its Service only",
			services: []kobj.Obj{svc("mq", "orders-rabbitmq", nil, labels{"app": "orders"}, "amqp:5672", "http-stats:15672")},
			want:     map[string]finding{"rabbitmq": {Namespaces: []string{"mq"}, Consoles: map[string]int{}, Evidence: []string{"Service orders-rabbitmq in mq"}}},
		},
		{
			name: "SeaweedFS from its chart",
			workloads: []workload{run("StatefulSet", "seaweedfs", "seaweedfs-master", component(sw, "master")), run("StatefulSet", "seaweedfs", "seaweedfs-volume", component(sw, "volume")),
				run("StatefulSet", "seaweedfs", "seaweedfs-filer", component(sw, "filer")), run("Deployment", "seaweedfs", "seaweedfs-s3", component(sw, "s3")),
				run("StatefulSet", "seaweedfs", "seaweedfs-admin", component(sw, "admin")), run("Deployment", "seaweedfs", "seaweedfs-worker", component(sw, "worker"))},
			services: []kobj.Obj{svc("seaweedfs", "headless seaweedfs-master", component(sw, "master"), component(sw, "master"), "swfs-master:9333", "swfs-master-grpc:19333", "metrics:9327"),
				svc("seaweedfs", "seaweedfs-s3", component(sw, "s3"), component(sw, "s3"), "swfs-s3:8333"),
				svc("seaweedfs", "seaweedfs-admin", component(sw, "admin"), component(sw, "admin"), "http:12535", "grpc:22535", "legacy-http:23646")},
			want: map[string]finding{"seaweedfs": {Version: "4.59.0", Namespaces: []string{"seaweedfs"}, Consoles: map[string]int{"admin": 1, "master": 1},
				Evidence: []string{"Deployment seaweedfs-s3 in seaweedfs", "Deployment seaweedfs-worker in seaweedfs", "StatefulSet seaweedfs-admin in seaweedfs", "StatefulSet seaweedfs-filer in seaweedfs", "StatefulSet seaweedfs-master in seaweedfs"}}},
		},
		{
			name:     "SeaweedFS under another name, known by its ports",
			services: []kobj.Obj{svc("files", "store-filer", labels{"app.kubernetes.io/name": "store"}, labels{"app": "store"}, "swfs-filer:8888")},
			want:     map[string]finding{"seaweedfs": {Namespaces: []string{"files"}, Consoles: map[string]int{}, Evidence: []string{"Service store-filer in files"}}},
		},
		{
			name:   "cert-manager",
			served: kindsOf("certificates.cert-manager.io", "certificaterequests.cert-manager.io", "issuers.cert-manager.io", "clusterissuers.cert-manager.io", "orders.acme.cert-manager.io", "challenges.acme.cert-manager.io"),
			workloads: []workload{run("Deployment", "cert-manager", "cert-manager", labels{"app": "cert-manager", "app.kubernetes.io/name": "cert-manager", "app.kubernetes.io/version": "v1.18.2"}),
				run("Deployment", "cert-manager", "cert-manager-webhook", labels{"app": "webhook", "app.kubernetes.io/name": "webhook"})},
			want: map[string]finding{"cert-manager": {Version: "v1.18.2", Namespaces: []string{"cert-manager"}, Consoles: map[string]int{},
				Evidence: []string{"API group cert-manager.io, 4 kinds", "Deployment cert-manager in cert-manager"}}},
		},
		{
			name:      "External Secrets",
			served:    kindsOf("externalsecrets.external-secrets.io", "passwords.generators.external-secrets.io"),
			workloads: []workload{run("Deployment", "external-secrets", "external-secrets", helm("external-secrets", "external-secrets", "external-secrets-0.19.2"))},
			want: map[string]finding{"external-secrets": {Version: "0.19.2", Namespaces: []string{"external-secrets"}, Consoles: map[string]int{},
				Evidence: []string{"API group external-secrets.io, 1 kind", "Deployment external-secrets in external-secrets"}}},
		},
		{
			name:   "Istio with Kiali",
			served: kindsOf("virtualservices.networking.istio.io", "gateways.networking.istio.io", "peerauthentications.security.istio.io"),
			workloads: []workload{run("Deployment", "istio-system", "istiod", labels{"app": "istiod", "app.kubernetes.io/name": "istiod", "app.kubernetes.io/version": "1.27.1"}),
				run("Deployment", "istio-ingress", "istio-ingressgateway", labels{"app": "istio-ingressgateway"})},
			services: []kobj.Obj{svc("istio-system", "istiod", labels{"app": "istiod"}, labels{"app": "istiod"}, "grpc-xds:15010", "https-dns:15012"),
				svc("istio-system", "kiali", labels{"app.kubernetes.io/name": "kiali"}, labels{"app.kubernetes.io/name": "kiali"}, "http:20001", "http-metrics:9090")},
			want: map[string]finding{"istio": {Version: "1.27.1", Namespaces: []string{"istio-system"}, Consoles: map[string]int{"kiali": 1},
				Evidence: []string{"API group networking.istio.io, 2 kinds", "API group security.istio.io, 1 kind", "Deployment istiod in istio-system", "Service istiod in istio-system", "Service kiali in istio-system"}}},
		},
		{
			// The operator's headless Service and the chart's regular one stand in front of the same pods: one console.
			name:   "kube-prometheus-stack",
			served: kindsOf("prometheuses.monitoring.coreos.com", "scrapeconfigs.monitoring.coreos.com"),
			workloads: []workload{run("Deployment", "monitoring", "prometheus-stack-kube-prom-operator", labels{"app.kubernetes.io/name": "kube-prometheus-stack-prometheus-operator", "app.kubernetes.io/component": "prometheus-operator", "app.kubernetes.io/version": "77.6.0"}),
				run("Deployment", "monitoring", "prometheus-stack-grafana", component(helm("grafana", "prometheus-stack", "grafana-9.4.4"), "grafana"))},
			services: []kobj.Obj{svc("monitoring", "headless prometheus-operated", labels{"operated-prometheus": "true"}, labels{"app.kubernetes.io/name": "prometheus"}, "http-web:9090:http-web"),
				svc("monitoring", "prometheus-stack-kube-prom-prometheus", stack("prometheus"), labels{"app.kubernetes.io/name": "prometheus", "operator.prometheus.io/name": "prometheus-stack-kube-prom-prometheus"}, "http-web:9090:9090", "reloader-web:8080:reloader-web"),
				svc("monitoring", "headless alertmanager-operated", labels{"operated-alertmanager": "true"}, labels{"app.kubernetes.io/name": "alertmanager"}, "http-web:9093:http-web", "tcp-mesh:9094"),
				svc("monitoring", "prometheus-stack-grafana", helm("grafana", "prometheus-stack", "grafana-9.4.4"), labels{"app.kubernetes.io/name": "grafana"}, "http-web:80:3000")},
			want: map[string]finding{
				"prometheus-operator": {Version: "77.6.0", Namespaces: []string{"monitoring"}, Consoles: map[string]int{"prometheus": 1, "alertmanager": 1},
					Evidence: []string{"API group monitoring.coreos.com, 2 kinds", "Deployment prometheus-stack-kube-prom-operator in monitoring", "Service alertmanager-operated in monitoring", "Service prometheus-operated in monitoring"}},
				"grafana": {Version: "9.4.4", Namespaces: []string{"monitoring"}, Consoles: map[string]int{"grafana": 1},
					Evidence: []string{"Deployment prometheus-stack-grafana in monitoring", "Service prometheus-stack-grafana in monitoring"}},
			},
		},
		{
			name:      "Loki",
			workloads: []workload{run("StatefulSet", "monitoring", "loki", component(helm("loki", "loki", "loki-6.40.0"), "single-binary"))},
			services: []kobj.Obj{svc("monitoring", "loki-gateway", component(helm("loki", "loki", "loki-6.40.0"), "gateway"), labels{"app.kubernetes.io/component": "gateway"}, "http-metrics:80:http-metrics"),
				svc("monitoring", "loki", helm("loki", "loki", "loki-6.40.0"), labels{"app.kubernetes.io/component": "single-binary"}, "http-metrics:3100", "grpc:9095")},
			want: map[string]finding{"loki": {Version: "6.40.0", Namespaces: []string{"monitoring"}, Consoles: map[string]int{},
				Evidence: []string{"Service loki in monitoring", "Service loki-gateway in monitoring", "StatefulSet loki in monitoring"}}},
		},
		{
			name:     "Tempo",
			services: []kobj.Obj{svc("monitoring", "tempo", helm("tempo", "tempo", "tempo-1.23.3"), labels{"app.kubernetes.io/name": "tempo"}, "tempo-prom-metrics:3200")},
			want:     map[string]finding{"tempo": {Namespaces: []string{"monitoring"}, Consoles: map[string]int{}, Evidence: []string{"Service tempo in monitoring"}}},
		},
		{
			name:      "Alloy",
			workloads: []workload{run("DaemonSet", "monitoring", "alloy", helm("alloy", "alloy", "alloy-1.2.1"))},
			services:  []kobj.Obj{svc("monitoring", "alloy", helm("alloy", "alloy", "alloy-1.2.1"), labels{"app.kubernetes.io/name": "alloy"}, "http-metrics:12345")},
			want: map[string]finding{"alloy": {Version: "1.2.1", Namespaces: []string{"monitoring"}, Consoles: map[string]int{"ui": 1},
				Evidence: []string{"DaemonSet alloy in monitoring", "Service alloy in monitoring"}}},
		},
		{
			name:      "OpenTelemetry Operator",
			served:    kindsOf("opentelemetrycollectors.opentelemetry.io", "instrumentations.opentelemetry.io"),
			workloads: []workload{run("Deployment", "opentelemetry", "opentelemetry-operator", helm("opentelemetry-operator", "opentelemetry-operator", "opentelemetry-operator-0.95.1"))},
			want: map[string]finding{"opentelemetry": {Version: "0.95.1", Namespaces: []string{"opentelemetry"}, Consoles: map[string]int{},
				Evidence: []string{"API group opentelemetry.io, 2 kinds", "Deployment opentelemetry-operator in opentelemetry"}}},
		},
		{
			name:   "Keycloak Operator",
			served: kindsOf("keycloaks.k8s.keycloak.org", "keycloakrealmimports.k8s.keycloak.org"),
			workloads: []workload{run("Deployment", "keycloak", "keycloak-operator", labels{"app.kubernetes.io/name": "keycloak-operator"}),
				run("StatefulSet", "keycloak", "fms-sso", labels{"app": "keycloak", "app.kubernetes.io/instance": "fms-sso"})},
			services: []kobj.Obj{svc("keycloak", "fms-sso-service", labels{"app": "keycloak", "app.kubernetes.io/instance": "fms-sso", "app.kubernetes.io/managed-by": "keycloak-operator"}, labels{"app": "keycloak"}, "http:8080", "management:9000")},
			want: map[string]finding{"keycloak": {Namespaces: []string{"keycloak"}, Consoles: map[string]int{"admin": 1},
				Evidence: []string{"API group k8s.keycloak.org, 2 kinds", "Deployment keycloak-operator in keycloak", "StatefulSet fms-sso in keycloak"}}},
		},
		{
			name:      "Gatekeeper",
			served:    kindsOf("constrainttemplates.templates.gatekeeper.sh", "k8srequiredlabels.constraints.gatekeeper.sh"),
			workloads: []workload{run("Deployment", "gatekeeper-system", "gatekeeper-audit", nil), run("Deployment", "gatekeeper-system", "gatekeeper-controller-manager", nil)},
			want: map[string]finding{"gatekeeper": {Namespaces: []string{"gatekeeper-system"}, Consoles: map[string]int{},
				Evidence: []string{"API group templates.gatekeeper.sh, 1 kind", "Deployment gatekeeper-audit in gatekeeper-system", "Deployment gatekeeper-controller-manager in gatekeeper-system"}}},
		},
	} {
		found := match(c.served, slices.Clone(c.workloads), c.services)
		if len(found) != len(c.want) {
			t.Errorf("%s: found %d add-ons, want %d: %v", c.name, len(found), len(c.want), found)
		}
		for id, want := range c.want {
			got := found[id]
			if got == nil {
				t.Errorf("%s: %s was not found", c.name, id)
				continue
			}
			slices.Sort(want.Evidence)
			if !reflect.DeepEqual(got.Evidence, want.Evidence) || !reflect.DeepEqual(got.Namespaces, want.Namespaces) || got.Version != want.Version || !reflect.DeepEqual(got.Consoles, want.Consoles) {
				t.Errorf("%s: %s\n got %+v\nwant %+v", c.name, id, *got, want)
			}
		}
	}
}

// What looks like a product and is not.
func TestLookalikesAreNotTakenForAProduct(t *testing.T) {
	for _, c := range []struct {
		name      string
		served    map[string]bool
		workloads []workload
		services  []kobj.Obj
		want      []string
	}{
		{name: "nginx on 15672", services: []kobj.Obj{svc("web", "nginx", labels{"app": "nginx"}, labels{"app": "nginx"}, "management:15672")}},
		{name: "a program on 9090 and 9093", services: []kobj.Obj{svc("web", "api", nil, labels{"app": "api"}, "http:9090", "web:9093")}},
		{name: "an exporter for RabbitMQ", services: []kobj.Obj{svc("mq", "rabbitmq-exporter", nil, labels{"app": "exporter"}, "metrics:9419")}},
		{name: "a client that has the product in its name", workloads: []workload{run("Deployment", "ops", "velero-notifications", nil), run("Deployment", "ops", "my-velero", labels{"app": "velero-ui"})}},
		// Three products share argoproj.io.
		{name: "Argo Rollouts alone", served: kindsOf("rollouts.argoproj.io", "analysisruns.argoproj.io"), want: []string{"argo-rollouts"}},
		{name: "Argo Workflows alone", served: kindsOf("workflows.argoproj.io"), want: []string{"argo-workflows"}},
		{name: "policy reports of another scanner", served: kindsOf("policyreports.wgpolicyk8s.io", "clusterpolicyreports.wgpolicyk8s.io")},
		{name: "the Gateway API that Linkerd installs too", served: kindsOf("httproutes.gateway.networking.k8s.io")},
		{name: "ACME kinds without the certificates", served: kindsOf("orders.acme.cert-manager.io")},
	} {
		var got []string
		for id := range match(c.served, c.workloads, c.services) {
			got = append(got, id)
		}
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: found %v, want %v", c.name, got, c.want)
		}
	}
}

func TestTheVersionComesFromTheFirstWorkloadThatHasOne(t *testing.T) {
	for label, want := range map[string]string{"seaweedfs-4.59.0": "4.59.0", "kube-prometheus-stack-77.6.0": "77.6.0", "app-2-v1.2.3-rc.1": "v1.2.3-rc.1", "chart": "", "": ""} {
		if got := run("Deployment", "a", "b", labels{"helm.sh/chart": label}).version(); got != want {
			t.Errorf("%q: %q", label, got)
		}
	}
	found := match(nil, []workload{run("Deployment", "z", "loki", helm("loki", "loki", "loki-3.0.0")), run("Deployment", "a", "loki", labels{"app.kubernetes.io/name": "loki"}), run("Deployment", "b", "loki", helm("loki", "loki", "loki-2.0.0"))}, nil)
	if f := found["loki"]; f == nil || f.Version != "2.0.0" || f.Workloads[0].Namespace != "a" {
		t.Fatalf("%+v", f)
	}
}

func TestTheConsolePortOfAServiceIsTheOneTheCatalogDescribes(t *testing.T) {
	console := func(addon, id string) *Console { return addonByID(addon).console(id) }
	harbor := labels{"app.kubernetes.io/name": "harbor"}
	for _, c := range []struct {
		console *Console
		service kobj.Obj
		want    string // "port scheme", "" when the Service is not the console
	}{
		{console("prometheus-operator", "prometheus"), svc("m", "x-prometheus", nil, nil, "reloader-web:8080", "http-web:9090"), "9090 http"},
		{console("prometheus-operator", "prometheus"), svc("m", "x-prometheus", nil, nil, "http-web:80:9090"), "80 http"},
		{console("prometheus-operator", "prometheus"), svc("m", "prometheus-node-exporter", nil, nil, "http-metrics:9100"), ""},
		{console("grafana", "grafana"), svc("m", "g", labels{"app.kubernetes.io/name": "grafana"}, nil, "service:80:3000"), "80 http"},
		{console("istio", "kiali"), svc("m", "kiali", labels{"app.kubernetes.io/name": "kiali"}, nil, "http-metrics:9090", "tcp:20001"), "20001 http"},
		{console("harbor", "portal"), svc("m", "harbor", harbor, nil, "http:80:8080", "https:443:8443"), "443 https"},
		{console("harbor", "portal"), svc("m", "harbor", harbor, nil, "http:80:8080"), "80 http"},
		{console("harbor", "portal"), svc("m", "harbor-core", harbor, nil, "http-web:80:8080"), ""},
		{console("rook-ceph", "dashboard"), svc("m", "rook-ceph-mgr-dashboard", nil, nil, "https-dashboard:8443"), "8443 https"},
		{console("vault", "ui"), svc("m", "vault", nil, nil, "http:8200", "https-internal:8201"), "8200 http"},
		{console("argo-workflows", "server"), svc("m", "argo-server", nil, nil, "web:2746"), "2746 http"},
		{console("seaweedfs", "master"), svc("m", "headless s-master", nil, nil, "swfs-master:9333", "swfs-master-grpc:19333"), "9333 http"},
	} {
		got := ""
		if e, _, ok := c.console.endpoint(c.service); ok {
			got = fmt.Sprintf("%d %s", e.Port, e.Scheme)
		}
		if got != c.want {
			t.Errorf("%s of %v: %q, want %q", c.console.Title, c.service["metadata"], got, c.want)
		}
	}
	// What speaks https without saying it in the name says it in appProtocol (Kiali).
	kiali := svc("m", "kiali", labels{"app.kubernetes.io/name": "kiali"}, nil, "tcp:20001")
	kiali["spec"].(kobj.Obj)["ports"].([]any)[0].(kobj.Obj)["appProtocol"] = "https"
	if e, _, _ := console("istio", "kiali").endpoint(kiali); e.Scheme != "https" {
		t.Errorf("appProtocol: %q", e.Scheme)
	}
}
