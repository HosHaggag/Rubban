package livetest

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// SeededAddons are the add-ons of Rubban's catalog that SeedAddons puts into the cluster, in catalog
// order. With SeedGitOps there is Argo CD as well.
var SeededAddons = []string{"rabbitmq", "seaweedfs", "prometheus-operator", "grafana", "loki", "alloy", "cert-manager"}

// The logins of the consoles SeedAddons serves. Each is only in its Secret.
var (
	SeaweedLogin = Login{Secret: "seaweedfs-admin", User: "files-admin", Password: "seaweed-pass-1"}
	GrafanaLogin = Login{Secret: "grafana", User: "admin", Password: "grafana-pass-1"}
)

// Login is a login and the Secret it is kept in.
type Login struct{ Secret, User, Password string }

// Namespaces SeedAddons adds besides the ones of SeedRabbitMQ and MonitoringNamespace.
const (
	SeaweedNamespace     = "seaweedfs"
	CertManagerNamespace = "cert-manager"
	CertificateNamespace = "certs"
)

// SeedAddons adds what Rubban's add-ons are found by and show: RabbitMQ with its consoles and two
// kinds of its operators, SeaweedFS as its chart installs it with an admin dashboard, a master page and
// metrics, cert-manager with Certificates that are ready, being issued and failed, the kinds of the
// Prometheus Operator with a Prometheus and an Alertmanager, and Grafana, Loki and Alloy, which bring
// no kinds. All of it is in namespaces the churn leaves alone. Call it after SeedCluster, and after
// SeedPrometheus when both are wanted.
func SeedAddons(s *Server, now time.Time) {
	a := addonSeed{s: s, now: now}
	SeedRabbitMQ(s, now)
	a.rabbitKinds()
	a.seaweed()
	a.certManager()
	a.prometheusOperator()
	a.monitoring()
}

// --- the products ----------------------------------------------------------------------------

func (a addonSeed) rabbitKinds() {
	a.kind("rabbitmqclusters", "RabbitmqCluster", "rabbitmq.com", "v1beta1", "Namespaced", column("AllReplicasReady", `.status.conditions[?(@.type == 'AllReplicasReady')].status`))
	a.kind("queues", "Queue", "rabbitmq.com", "v1beta1", "Namespaced")
	q := RabbitMQs[0]
	condition := func(typ, status, reason string) Object {
		return Object{"type": typ, "status": status, "reason": reason, "lastTransitionTime": a.ago(26 * time.Hour)}
	}
	a.object("RabbitmqCluster", "rabbitmq.com/v1beta1", q.Namespace, q.Name, Object{"spec": Object{"replicas": 1}, "status": Object{
		"conditions":  []any{condition("AllReplicasReady", "True", "AllPodsAreReady"), condition("ClusterAvailable", "True", "AtLeastOneEndpointAvailable"), condition("ReconcileSuccess", "True", "Success")},
		"defaultUser": Object{"secretReference": Object{"name": q.Name + "-default-user", "namespace": q.Namespace}}}})
	reference := Object{"name": q.Name}
	a.object("Queue", "rabbitmq.com/v1beta1", q.Namespace, "orders", Object{"spec": Object{"name": "orders", "durable": true, "rabbitmqClusterReference": reference},
		"status": Object{"conditions": []any{condition("Ready", "True", "SuccessfulCreateOrUpdate")}}})
	a.object("Queue", "rabbitmq.com/v1beta1", q.Namespace, "payments-retry", Object{"spec": Object{"name": "payments.retry", "durable": true, "rabbitmqClusterReference": reference},
		"status": Object{"conditions": []any{Object{"type": "Ready", "status": "False", "reason": "FailedCreateOrUpdate", "message": "Error 406 (inequivalent arg 'durable')", "lastTransitionTime": a.ago(time.Hour)}}}})
}

func (a addonSeed) seaweed() {
	const ns = SeaweedNamespace
	a.namespace(ns)
	labels := func(part string) Object {
		return Object{"app.kubernetes.io/name": "seaweedfs", "app.kubernetes.io/instance": "seaweedfs", "app.kubernetes.io/component": part, "helm.sh/chart": "seaweedfs-4.59.0", "app.kubernetes.io/managed-by": "Helm"}
	}
	selector := func(part string) Object {
		return Object{"app.kubernetes.io/name": "seaweedfs", "app.kubernetes.io/instance": "seaweedfs", "app.kubernetes.io/component": part}
	}
	container := func(env []any, ports ...any) Object {
		return Object{"name": "seaweedfs", "image": "chrislusf/seaweedfs:4.59", "ports": ports, "env": env}
	}
	metrics := port("metrics", 9327)
	fromSecret := func(name, key string) Object {
		return Object{"name": name, "valueFrom": Object{"secretKeyRef": Object{"name": SeaweedLogin.Secret, "key": key}}}
	}
	masters := a.workload("StatefulSet", ns, "seaweedfs-master", labels("master"), 1, container(nil, port("swfs-master", 9333), metrics))
	volumes := a.workload("StatefulSet", ns, "seaweedfs-volume", labels("volume"), 2, container(nil, port("swfs-volume", 8080), metrics))
	a.workload("StatefulSet", ns, "seaweedfs-filer", labels("filer"), 1, container(nil, port("swfs-filer", 8888), metrics))
	a.workload("Deployment", ns, "seaweedfs-s3", labels("s3"), 1, container(nil, port("swfs-s3", 8333), metrics))
	a.workload("Deployment", ns, "seaweedfs-worker", labels("worker"), 1, container(nil, metrics))
	admin := a.workload("StatefulSet", ns, "seaweedfs-admin", labels("admin"), 1,
		container([]any{fromSecret("WEED_ADMIN_USER", "username"), fromSecret("WEED_ADMIN_PASSWORD", "password")}, port("http", 12535), port("grpc", 22535)))
	a.secret(ns, SeaweedLogin.Secret, Object{"username": SeaweedLogin.User, "password": SeaweedLogin.Password})
	a.service(ns, "seaweedfs-master", labels("master"), selector("master"), "None", port("swfs-master", 9333), port("swfs-master-grpc", 19333), metrics)
	a.service(ns, "seaweedfs-volume", labels("volume"), selector("volume"), "None", port("swfs-volume", 8080), metrics)
	a.service(ns, "seaweedfs-filer", labels("filer"), selector("filer"), "None", port("swfs-filer", 8888), metrics)
	a.service(ns, "seaweedfs-filer-client", labels("filer"), selector("filer"), "None", port("swfs-filer", 8888))
	a.service(ns, "seaweedfs-s3", labels("s3"), selector("s3"), "10.96.251.1", port("swfs-s3", 8333))
	a.service(ns, "seaweedfs-admin", labels("admin"), selector("admin"), "10.96.251.2", port("http", 12535), port("grpc", 22535))

	a.s.ServePod(ns, admin[0], 12535, FormConsole("SeaweedFS Admin", SeaweedLogin.User, SeaweedLogin.Password))
	a.s.ServePod(ns, masters[0], 9333, seaweedMaster(volumes))
	a.s.ServePod(ns, masters[0], 9327, metricsPage(seaweedMasterMetrics))
	for i, pod := range volumes {
		used := []string{"1.9030016e+07", "1.8652045e+10"}[i%2] // the second one is nearly full
		a.s.ServePod(ns, pod, 9327, metricsPage(strings.ReplaceAll(seaweedVolumeMetrics, "@USED@", used)))
	}
}

func (a addonSeed) certManager() {
	a.namespace(CertManagerNamespace)
	a.namespace(CertificateNamespace)
	for name, app := range map[string]string{"cert-manager": "cert-manager", "cert-manager-webhook": "webhook", "cert-manager-cainjector": "cainjector"} {
		a.workload("Deployment", CertManagerNamespace, name, Object{"app": app, "app.kubernetes.io/name": app, "app.kubernetes.io/instance": "cert-manager", "app.kubernetes.io/version": "v1.18.2"}, 1,
			Object{"name": name, "image": "quay.io/jetstack/" + name + ":v1.18.2"})
	}
	ready := column("Ready", `.status.conditions[?(@.type == "Ready")].status`)
	a.kind("certificates", "Certificate", "cert-manager.io", "v1", "Namespaced", ready, column("Secret", ".spec.secretName"))
	a.kind("certificaterequests", "CertificateRequest", "cert-manager.io", "v1", "Namespaced", ready)
	a.kind("issuers", "Issuer", "cert-manager.io", "v1", "Namespaced", ready)
	a.kind("clusterissuers", "ClusterIssuer", "cert-manager.io", "v1", "Cluster", ready)
	condition := func(typ, status, reason, message string, ago time.Duration) Object {
		return Object{"type": typ, "status": status, "reason": reason, "message": message, "lastTransitionTime": a.ago(ago), "observedGeneration": 1}
	}
	issuer := Object{"name": "letsencrypt", "kind": "ClusterIssuer", "group": "cert-manager.io"}
	a.object("ClusterIssuer", "cert-manager.io/v1", "", "letsencrypt", Object{"spec": Object{"acme": Object{"server": "https://acme.example.com/directory"}},
		"status": Object{"conditions": []any{condition("Ready", "True", "ACMEAccountRegistered", "The ACME account was registered with the ACME server", 700*time.Hour)}}})
	const day = 24 * time.Hour
	for _, c := range []struct {
		name   string
		status Object
	}{
		{"shop-web", Object{"revision": 3, "notBefore": a.ago(30 * day), "notAfter": a.ago(-60 * day), "renewalTime": a.ago(-30 * day),
			"conditions": []any{condition("Ready", "True", "Ready", "Certificate is up to date and has not expired", 30*day)}}},
		{"shop-api", Object{"revision": 1, "notAfter": a.ago(-5 * day), "renewalTime": a.ago(time.Hour),
			"conditions": []any{condition("Ready", "True", "Ready", "Certificate is up to date and has not expired", 85*day), condition("Issuing", "True", "Renewing", "Renewing certificate as renewal was scheduled", time.Hour)}}},
		{"shop-legacy", Object{"lastFailureTime": a.ago(3 * time.Hour), "failedIssuanceAttempts": 4,
			"conditions": []any{condition("Ready", "False", "DoesNotExist", "Issuing certificate as Secret does not exist", 2*day),
				condition("Issuing", "False", "Failed", `The certificate request has failed to complete and will be retried: Failed to wait for order resource "shop-legacy-1" to become ready: order is in "invalid" state`, 3*time.Hour)}}},
	} {
		host := strings.TrimPrefix(c.name, "shop-") + ".shop.example.com"
		a.object("Certificate", "cert-manager.io/v1", CertificateNamespace, c.name, Object{"spec": Object{"secretName": c.name + "-tls", "dnsNames": []any{host}, "issuerRef": issuer}, "status": c.status})
	}
	a.object("CertificateRequest", "cert-manager.io/v1", CertificateNamespace, "shop-api-2", Object{"spec": Object{"issuerRef": issuer},
		"status": Object{"conditions": []any{condition("Approved", "True", "cert-manager.io", "Certificate request has been approved by cert-manager.io", time.Hour), condition("Ready", "False", "Pending", "Waiting on certificate issuance from order", time.Hour)}}})
}

func (a addonSeed) prometheusOperator() {
	const ns, group = MonitoringNamespace, "monitoring.coreos.com"
	a.namespace(ns)
	a.kind("prometheuses", "Prometheus", group, "v1", "Namespaced", column("Ready", ".status.availableReplicas"))
	a.kind("alertmanagers", "Alertmanager", group, "v1", "Namespaced", column("Ready", ".status.availableReplicas"))
	a.kind("servicemonitors", "ServiceMonitor", group, "v1", "Namespaced")
	a.kind("prometheusrules", "PrometheusRule", group, "v1", "Namespaced")
	// The group prefers v1 and has this kind in another version only.
	a.kind("scrapeconfigs", "ScrapeConfig", group, "v1alpha1", "Namespaced")
	a.workload("Deployment", ns, "prometheus-operator", Object{"app.kubernetes.io/name": "prometheus-operator", "app.kubernetes.io/version": "0.85.0"}, 1, Object{"name": "prometheus-operator", "image": "quay.io/prometheus-operator/prometheus-operator:v0.85.0"})
	well := func(replicas int) Object {
		condition := func(typ string) Object {
			return Object{"type": typ, "status": "True", "lastTransitionTime": a.ago(90 * time.Hour), "observedGeneration": 1}
		}
		return Object{"replicas": replicas, "availableReplicas": replicas, "unavailableReplicas": 0, "paused": false, "conditions": []any{condition("Available"), condition("Reconciled")}}
	}
	a.object("Prometheus", group+"/v1", ns, "k8s", Object{"spec": Object{"replicas": 1, "version": "v3.5.0"}, "status": well(1)})
	a.object("Alertmanager", group+"/v1", ns, "main", Object{"spec": Object{"replicas": 1}, "status": well(1)})
	a.object("ServiceMonitor", group+"/v1", ns, "shop", Object{"spec": Object{"selector": Object{"matchLabels": Object{"app": "app-1"}}, "endpoints": []any{Object{"port": "http"}}}})
	a.object("PrometheusRule", group+"/v1", ns, "shop", Object{"spec": Object{"groups": []any{Object{"name": "shop", "rules": []any{Object{"alert": "ShopDown", "expr": "up == 0", "for": "5m"}}}}}})
	a.object("ScrapeConfig", group+"/v1alpha1", ns, "static-targets", Object{"spec": Object{"staticConfigs": []any{Object{"targets": []any{"10.0.0.50:9100"}}}}})

	// The operator's headless Service stands in front of every Prometheus of the namespace and the
	// regular one in front of this one: two Services, one console.
	pod := Object{"app.kubernetes.io/name": "prometheus", "prometheus": "k8s"}
	a.workload("StatefulSet", ns, "prometheus-k8s", pod, 1, Object{"name": "prometheus", "image": "quay.io/prometheus/prometheus:v3.5.0", "ports": []any{port("web", PrometheusPort)}})
	a.service(ns, PrometheusService, Object{"operated-prometheus": "true"}, Object{"app.kubernetes.io/name": "prometheus"}, "None", port("web", PrometheusPort))
	a.service(ns, "prometheus-k8s", pod, pod, "10.96.251.10", port("web", PrometheusPort), port("reloader-web", 8080))
	alerts := Object{"app.kubernetes.io/name": "alertmanager", "alertmanager": "main"}
	a.workload("StatefulSet", ns, "alertmanager-main", alerts, 1, Object{"name": "alertmanager", "image": "quay.io/prometheus/alertmanager:v0.28.1", "ports": []any{port("web", 9093)}})
	a.service(ns, "alertmanager-operated", Object{"operated-alertmanager": "true"}, Object{"app.kubernetes.io/name": "alertmanager"}, "None", port("web", 9093))
	a.s.ServePod(ns, "prometheus-k8s-0", PrometheusPort, plainConsole("Prometheus", "/query", "/api/v1/labels", "/-/quit", "/api/v1/admin/tsdb/delete_series"))
	a.s.ServePod(ns, "alertmanager-main-0", 9093, plainConsole("Alertmanager", "/", "/api/v2/silences"))
}

// monitoring adds the products that bring no kinds: Grafana, whose console signs in, Loki, which has
// none, and Alloy, whose console opens in the browser.
func (a addonSeed) monitoring() {
	const ns = MonitoringNamespace
	labels := func(name, chart string) Object {
		return Object{"app.kubernetes.io/name": name, "app.kubernetes.io/instance": name, "helm.sh/chart": chart}
	}
	fromSecret := func(name, key string) Object {
		return Object{"name": name, "valueFrom": Object{"secretKeyRef": Object{"name": GrafanaLogin.Secret, "key": key}}}
	}
	grafana := labels("grafana", "grafana-9.4.4")
	pods := a.workload("Deployment", ns, "grafana", grafana, 1, Object{"name": "grafana", "image": "docker.io/grafana/grafana:12.1.1", "ports": []any{port("grafana", 3000)},
		"env": []any{fromSecret("GF_SECURITY_ADMIN_USER", "admin-user"), fromSecret("GF_SECURITY_ADMIN_PASSWORD", "admin-password")}})
	web := port("http-web", 80)
	web["targetPort"] = "grafana"
	a.service(ns, "grafana", grafana, Object{"app.kubernetes.io/name": "grafana"}, "10.96.251.11", web)
	a.secret(ns, GrafanaLogin.Secret, Object{"admin-user": GrafanaLogin.User, "admin-password": GrafanaLogin.Password})
	a.s.ServePod(ns, pods[0], 3000, ScriptConsole("Grafana", GrafanaLogin.User, GrafanaLogin.Password))

	loki := labels("loki", "loki-6.40.0")
	a.workload("StatefulSet", ns, "loki", loki, 1, Object{"name": "loki", "image": "docker.io/grafana/loki:3.5.5", "ports": []any{port("http-metrics", 3100)}})
	a.service(ns, "loki", loki, Object{"app.kubernetes.io/name": "loki"}, "10.96.251.12", port("http-metrics", 3100))
	alloy := labels("alloy", "alloy-1.2.1")
	pods = a.workload("DaemonSet", ns, "alloy", alloy, 1, Object{"name": "alloy", "image": "docker.io/grafana/alloy:v1.10.2", "ports": []any{port("http-metrics", 12345)}})
	a.service(ns, "alloy", alloy, Object{"app.kubernetes.io/name": "alloy"}, "10.96.251.13", port("http-metrics", 12345))
	a.s.ServePod(ns, pods[0], 12345, plainConsole("Alloy", "/"))
}

// --- the objects -----------------------------------------------------------------------------

type addonSeed struct {
	s   *Server
	now time.Time
}

func (a addonSeed) ago(d time.Duration) string { return a.now.Add(-d).UTC().Format(time.RFC3339) }

func port(name string, number int) Object {
	return Object{"name": name, "port": number, "containerPort": number, "protocol": "TCP"}
}

func column(name, path string) Object {
	return Object{"name": name, "type": "string", "jsonPath": path}
}

func (a addonSeed) meta(kind, namespace, name string, labels Object) Object {
	m := Object{"name": name, "uid": fmt.Sprintf("uid-%s-%s-%s", strings.ToLower(kind), namespace, name), "creationTimestamp": a.ago(26 * time.Hour), "generation": 1}
	if namespace != "" {
		m["namespace"] = namespace
	}
	if labels != nil {
		m["labels"] = labels
	}
	return m
}

func (a addonSeed) namespace(name string) {
	a.s.keepStill(name)
	a.s.seed(Object{"kind": "Namespace", "apiVersion": "v1", "metadata": a.meta("Namespace", "", name, Object{"kubernetes.io/metadata.name": name}), "status": Object{"phase": "Active"}})
}

// kind registers a custom kind and stores its definition.
func (a addonSeed) kind(plural, kind, group, version, scope string, columns ...any) {
	a.s.Register(plural, kind, group, version, scope, []any{"get", "list", "watch", "create", "update", "patch", "delete"})
	a.s.seed(Object{"kind": "CustomResourceDefinition", "apiVersion": "apiextensions.k8s.io/v1", "metadata": a.meta("CustomResourceDefinition", "", plural+"."+group, nil),
		"spec": Object{"group": group, "scope": scope, "names": Object{"plural": plural, "singular": strings.ToLower(kind), "kind": kind},
			"versions": []any{Object{"name": version, "served": true, "storage": true, "subresources": Object{"status": Object{}}, "additionalPrinterColumns": columns}}}})
}

func (a addonSeed) object(kind, apiVersion, namespace, name string, rest Object) {
	o := Object{"kind": kind, "apiVersion": apiVersion, "metadata": a.meta(kind, namespace, name, nil)}
	for k, v := range rest {
		o[k] = v
	}
	a.s.seed(o)
}

func (a addonSeed) secret(namespace, name string, values Object) {
	data := Object{}
	for k, v := range values {
		data[k] = base64.StdEncoding.EncodeToString([]byte(v.(string)))
	}
	a.object("Secret", "v1", namespace, name, Object{"type": "Opaque", "data": data})
}

func (a addonSeed) service(namespace, name string, labels, selector Object, clusterIP string, ports ...any) {
	list := []any{}
	for _, p := range ports {
		from := p.(Object)
		target := from["targetPort"]
		if target == nil {
			target = from["port"]
		}
		list = append(list, Object{"name": from["name"], "port": from["port"], "targetPort": target, "protocol": "TCP"})
	}
	a.s.seed(Object{"kind": "Service", "apiVersion": "v1", "metadata": a.meta("Service", namespace, name, labels),
		"spec": Object{"type": "ClusterIP", "clusterIP": clusterIP, "selector": selector, "ports": list}, "status": Object{"loadBalancer": Object{}}})
}

// workload stores a workload with its pods, all of them ready, and returns the names of the pods.
func (a addonSeed) workload(kind, namespace, name string, labels Object, replicas int, container Object) []string {
	template := Object{"metadata": Object{"labels": labels}, "spec": Object{"containers": []any{containerOf(container)}}}
	spec := Object{"replicas": replicas, "selector": Object{"matchLabels": labels}, "template": template}
	status := Object{"observedGeneration": 1, "replicas": replicas, "readyReplicas": replicas, "availableReplicas": replicas, "updatedReplicas": replicas}
	owner, ownerName := kind, name
	pods := []string{}
	switch kind {
	case "StatefulSet":
		spec["serviceName"], status["currentReplicas"] = name, replicas
		for i := range replicas {
			pods = append(pods, fmt.Sprintf("%s-%d", name, i))
		}
	case "DaemonSet":
		delete(spec, "replicas")
		status = Object{"observedGeneration": 1, "desiredNumberScheduled": replicas, "currentNumberScheduled": replicas, "numberReady": replicas, "numberAvailable": replicas, "updatedNumberScheduled": replicas}
	case "Deployment":
		status["conditions"] = []any{Object{"type": "Available", "status": "True", "reason": "MinimumReplicasAvailable", "lastTransitionTime": a.ago(26 * time.Hour)}}
		owner, ownerName = "ReplicaSet", name+"-"+ReplicaSetHash
		set := a.meta("ReplicaSet", namespace, ownerName, labels)
		set["ownerReferences"] = []any{Object{"apiVersion": "apps/v1", "kind": kind, "name": name, "uid": a.meta(kind, namespace, name, nil)["uid"], "controller": true}}
		set["annotations"] = Object{"deployment.kubernetes.io/revision": "1"}
		a.s.seed(Object{"kind": "ReplicaSet", "apiVersion": "apps/v1", "metadata": set, "spec": spec, "status": Object{"replicas": replicas, "readyReplicas": replicas, "availableReplicas": replicas}})
	}
	for i := len(pods); i < replicas; i++ {
		pods = append(pods, fmt.Sprintf("%s-%05d", ownerName, i))
	}
	a.s.seed(Object{"kind": kind, "apiVersion": "apps/v1", "metadata": a.meta(kind, namespace, name, labels), "spec": spec, "status": status})
	for _, pod := range pods {
		a.pod(owner, namespace, ownerName, pod, labels, container)
	}
	return pods
}

func containerOf(container Object) Object {
	c := Object{"resources": Object{"requests": Object{"cpu": "100m", "memory": "128Mi"}, "limits": Object{"memory": "1Gi"}}}
	for k, v := range container {
		c[k] = v
	}
	ports := []any{}
	list, _ := container["ports"].([]any)
	for _, p := range list {
		ports = append(ports, Object{"name": p.(Object)["name"], "containerPort": p.(Object)["containerPort"], "protocol": "TCP"})
	}
	c["ports"] = ports
	return c
}

func (a addonSeed) pod(ownerKind, namespace, owner, name string, labels Object, container Object) {
	started := a.ago(26 * time.Hour)
	meta := a.meta("Pod", namespace, name, labels)
	meta["ownerReferences"] = []any{Object{"apiVersion": "apps/v1", "kind": ownerKind, "name": owner, "uid": a.meta(ownerKind, namespace, owner, nil)["uid"], "controller": true}}
	conditions := []any{}
	for _, typ := range []string{"PodScheduled", "Initialized", "ContainersReady", "Ready"} {
		conditions = append(conditions, Object{"type": typ, "status": "True", "lastTransitionTime": started})
	}
	a.s.seed(Object{"kind": "Pod", "apiVersion": "v1", "metadata": meta,
		"spec": Object{"nodeName": fmt.Sprintf("node-%02d", len(name)%8), "restartPolicy": "Always", "containers": []any{containerOf(container)}},
		"status": Object{"phase": "Running", "podIP": "172.16.0.251", "hostIP": "10.0.0.10", "startTime": started, "conditions": conditions,
			"containerStatuses": []any{Object{"name": container["name"], "ready": true, "started": true, "restartCount": 0, "image": container["image"], "state": Object{"running": Object{"startedAt": started}}, "lastState": Object{}}}}})
}

// --- what answers behind the ports --------------------------------------------------------------

func metricsPage(text string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/metrics" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = io.WriteString(w, text)
	})
}

const seaweedMasterMetrics = `# HELP SeaweedFS_build_info The version this server was built from.
# TYPE SeaweedFS_build_info gauge
SeaweedFS_build_info{commit="0000000",goarch="amd64",goos="linux",sizelimit="30GB",version="4.59"} 1
# HELP SeaweedFS_master_is_leader is leader
# TYPE SeaweedFS_master_is_leader gauge
SeaweedFS_master_is_leader 1
# TYPE SeaweedFS_master_under_replicated_volumes gauge
SeaweedFS_master_under_replicated_volumes{collection="",disk="",rp="001",ttl=""} 0
SeaweedFS_master_under_replicated_volumes{collection="photos",disk="",rp="001",ttl=""} 1
# TYPE SeaweedFS_master_volume_growth_frozen gauge
SeaweedFS_master_volume_growth_frozen 0
# TYPE SeaweedFS_master_volume_layout_crowded gauge
SeaweedFS_master_volume_layout_crowded{collection="",disk="",rp="001",ttl=""} 0
# TYPE SeaweedFS_master_volume_layout_writable gauge
SeaweedFS_master_volume_layout_writable{collection="",disk="",rp="001",ttl=""} 6
SeaweedFS_master_volume_layout_writable{collection="photos",disk="",rp="001",ttl=""} 5
`

const seaweedVolumeMetrics = `# TYPE SeaweedFS_build_info gauge
SeaweedFS_build_info{commit="0000000",goarch="amd64",goos="linux",sizelimit="30GB",version="4.59"} 1
# TYPE SeaweedFS_master_is_leader gauge
SeaweedFS_master_is_leader 0
# TYPE SeaweedFS_volumeServer_disk_error_status gauge
SeaweedFS_volumeServer_disk_error_status{name="/data1",type="error"} 0
# TYPE SeaweedFS_volumeServer_io_quarantine gauge
SeaweedFS_volumeServer_io_quarantine{kind="volume"} 0
# TYPE SeaweedFS_volumeServer_max_volumes gauge
SeaweedFS_volumeServer_max_volumes 20
# TYPE SeaweedFS_volumeServer_read_only_volumes gauge
SeaweedFS_volumeServer_read_only_volumes{collection="",type="IsReadOnly"} 0
SeaweedFS_volumeServer_read_only_volumes{collection="photos",type="IsReadOnly"} 1
# TYPE SeaweedFS_volumeServer_resource gauge
SeaweedFS_volumeServer_resource{name="/data1",type="all"} 2.0957446144e+10
SeaweedFS_volumeServer_resource{name="/data1",type="used"} @USED@
# TYPE SeaweedFS_volumeServer_volumes gauge
SeaweedFS_volumeServer_volumes{collection="",type="volume"} 6
SeaweedFS_volumeServer_volumes{collection="photos",type="volume"} 6
`

// seaweedMaster stands in for the pages of a SeaweedFS master: a status page with its style sheet, two
// JSON answers, and the calls on the same port that change the cluster without a sign-in, some of them
// by GET. A test asks the request log whether one of those was ever reached.
func seaweedMaster(volumes []string) http.Handler {
	mux := http.NewServeMux()
	index := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html lang="en"><head><meta charset="UTF-8"><title>SeaweedFS Master</title><link rel="stylesheet" href="/seaweedfsstatic/master.css"></head><body><h1>SeaweedFS Master</h1><p id="leader">Leader</p><a href="/dir/status">Topology</a><ul>`)
		for _, v := range volumes {
			fmt.Fprintf(w, "<li>%s</li>", v)
		}
		fmt.Fprint(w, `</ul></body></html>`)
	}
	mux.HandleFunc("GET /{$}", index)
	mux.HandleFunc("GET /ui/index.html", index)
	mux.HandleFunc("GET /seaweedfsstatic/master.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		fmt.Fprint(w, "body{font-family:sans-serif}")
	})
	mux.HandleFunc("GET /cluster/status", func(w http.ResponseWriter, r *http.Request) {
		send(w, 200, Object{"IsLeader": true, "Leader": "seaweedfs-master-0.seaweedfs-master.seaweedfs:9333", "MaxVolumeId": 12})
	})
	mux.HandleFunc("GET /dir/status", func(w http.ResponseWriter, r *http.Request) {
		send(w, 200, Object{"Version": "4.59", "Topology": Object{"Free": 16, "Max": 40}})
	})
	for _, change := range []string{"/vol/grow", "/vol/vacuum", "/col/delete", "/submit"} {
		mux.HandleFunc(change, func(w http.ResponseWriter, r *http.Request) { send(w, 200, Object{"changed": change}) })
	}
	return mux
}

// plainConsole stands in for a console without a sign-in: "/" leads to its start page, and it answers
// any method on the API paths given.
func plainConsole(title, start string, api ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/" && start != "/":
			http.Redirect(w, r, start, http.StatusFound)
		case r.URL.Path == start:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, `<!doctype html><html lang="en"><head><meta charset="UTF-8"><title>%[1]s</title></head><body><h1>%[1]s</h1><input type="text" name="expression"></body></html>`, title)
		case slices.Contains(api, r.URL.Path):
			send(w, 200, Object{"status": "success", "method": r.Method, "data": []any{}})
		default:
			http.NotFound(w, r)
		}
	})
}

// ScriptConsole stands in for a console whose page draws its own sign-in form and posts it with a
// script, as Grafana's does: the form has no action, so a submit before the script is ready would put
// the password into the address. A right login sets an HttpOnly cookie and loads the start page, which
// shows the user's picture; a wrong one shows a message in the form. The page may not be framed.
func ScriptConsole(title, user, password string) http.Handler {
	const form = `<!doctype html><html lang="en"><head><meta charset="UTF-8"><title>%[1]s</title></head><body><div id="root"></div><script>
setTimeout(() => {
  document.querySelector('#root').innerHTML = '<form><input name="user"><input name="password" type="password"><button type="submit">Log in</button></form>';
  document.querySelector('form').addEventListener('submit', async event => {
    event.preventDefault();
    const [user, password] = ['user', 'password'].map(name => document.querySelector('[name="' + name + '"]').value);
    const response = await fetch('/login', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ user, password }) });
    if (response.ok) { location.href = '/'; return; }
    const refusal = document.createElement('div');
    refusal.dataset.testid = 'data-testid Alert error';
    refusal.textContent = 'Invalid username or password';
    document.querySelector('form').before(refusal);
  });
}, 200);
</script></body></html>`
	const session = "script_console_session"
	var mu sync.Mutex
	logins := 0
	mux := http.NewServeMux()
	page := func(w http.ResponseWriter, format string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Frame-Options", "deny")
		fmt.Fprintf(w, format, title)
	}
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) { page(w, form) })
	mux.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ User, Password string }
		if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body) != nil || body.User != user || body.Password != password {
			send(w, 401, Object{"message": "Invalid username or password"})
			return
		}
		mu.Lock()
		logins++
		value := fmt.Sprint(logins)
		mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: session, Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 86400})
		send(w, 200, Object{"message": "Logged in"})
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(session); err != nil || c.Value == "" {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		page(w, `<!doctype html><html lang="en"><head><meta charset="UTF-8"><title>%[1]s</title></head><body><header><button aria-label="Profile"><img alt="User avatar" src="data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7"></button></header><h1>%[1]s home</h1><input type="text" name="search"></body></html>`)
	})
	return mux
}
