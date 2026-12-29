package livetest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Register adds a kind the server serves: lists, gets and watches under prefix (/api/v1 or
// /apis/<group>/<version>), listed in aggregated discovery. scope is Namespaced or Cluster; verbs
// nil means get, list, watch, create and delete. Kinds that are already built in keep their entry.
func (s *Server) Register(plural, kind, group, version, scope string, verbs []any, shortNames ...string) {
	prefix := "/api/" + version
	if group != "" {
		prefix = "/apis/" + group + "/" + version
	}
	if verbs == nil {
		verbs = []any{"get", "list", "watch", "create", "delete"}
	}
	var short []any
	for _, n := range shortNames {
		short = append(short, n)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.extra[plural] = registered{resourceInfo: resourceInfo{kind, prefix, group}, version: version, scope: scope, verbs: verbs, shortNames: short}
}

// SetHistoryLimit keeps only the newest n watch events (0 keeps all). A watch that asks for a
// resourceVersion older than the oldest kept event gets an ERROR 410, as after etcd compaction.
// Long churn runs need it: without a limit the history grows by every change, forever.
func (s *Server) SetHistoryLimit(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.historyLimit = n
}

// extraDiscovery lists the kinds registered in a group, or in one of its versions.
func (s *Server) extraDiscovery(group string, version ...string) []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for plural, r := range s.extra {
		if _, builtin := resources[plural]; builtin && resources[plural].prefix == r.prefix {
			continue
		}
		if r.group == group && (len(version) == 0 || r.version == version[0]) {
			names = append(names, plural)
		}
	}
	sort.Strings(names)
	out := []any{}
	for _, plural := range names {
		r := s.extra[plural]
		d := discoveryResource(plural, r.kind, r.scope, r.verbs, r.group)
		d["responseKind"].(Object)["version"] = r.version
		if len(r.shortNames) > 0 {
			d["shortNames"] = r.shortNames
		}
		out = append(out, d)
	}
	return out
}

// extraGroups lists the registered groups other than core and apps, one discovery entry each. A group
// whose kinds were registered in several versions lists them all, the preferred one first: stable, then
// beta, then alpha.
func (s *Server) extraGroups() []any {
	s.mu.Lock()
	versions := map[string][]string{}
	for _, r := range s.extra {
		if r.group != "" && r.group != "apps" && !slices.Contains(versions[r.group], r.version) {
			versions[r.group] = append(versions[r.group], r.version)
		}
	}
	metrics := s.metrics
	s.mu.Unlock()
	rank := func(version string) int {
		switch {
		case strings.Contains(version, "alpha"):
			return 2
		case strings.Contains(version, "beta"):
			return 1
		}
		return 0
	}
	out := []any{}
	for _, g := range slices.Sorted(maps.Keys(versions)) {
		slices.SortFunc(versions[g], func(a, b string) int { return cmp.Or(rank(a)-rank(b), strings.Compare(b, a)) })
		served := []any{}
		for _, v := range versions[g] {
			served = append(served, Object{"version": v, "resources": s.extraDiscovery(g, v)})
		}
		out = append(out, Object{"metadata": Object{"name": g}, "versions": served})
	}
	if metrics {
		listOnly := []any{"get", "list"}
		out = append(out, Object{"metadata": Object{"name": "metrics.k8s.io"}, "versions": []any{Object{"version": "v1beta1", "resources": []any{
			discoveryResource("nodes", "NodeMetrics", "Cluster", listOnly, "metrics.k8s.io"),
			discoveryResource("pods", "PodMetrics", "Namespaced", listOnly, "metrics.k8s.io"),
		}}}})
	}
	return out
}

// builtinKinds are the kinds of a stock cluster the sidebar lists; SeedCluster registers them all
// so every view gets a real (possibly empty) list instead of a 404.
var builtinKinds = []struct{ plural, kind, group, version, scope string }{
	{"nodes", "Node", "", "v1", "Cluster"},
	{"services", "Service", "", "v1", "Namespaced"},
	{"endpoints", "Endpoints", "", "v1", "Namespaced"},
	{"serviceaccounts", "ServiceAccount", "", "v1", "Namespaced"},
	{"persistentvolumeclaims", "PersistentVolumeClaim", "", "v1", "Namespaced"},
	{"persistentvolumes", "PersistentVolume", "", "v1", "Cluster"},
	{"replicationcontrollers", "ReplicationController", "", "v1", "Namespaced"},
	{"resourcequotas", "ResourceQuota", "", "v1", "Namespaced"},
	{"limitranges", "LimitRange", "", "v1", "Namespaced"},
	{"replicasets", "ReplicaSet", "apps", "v1", "Namespaced"},
	{"statefulsets", "StatefulSet", "apps", "v1", "Namespaced"},
	{"daemonsets", "DaemonSet", "apps", "v1", "Namespaced"},
	{"controllerrevisions", "ControllerRevision", "apps", "v1", "Namespaced"}, // the Timeline reads StatefulSet and DaemonSet rollouts from them
	{"jobs", "Job", "batch", "v1", "Namespaced"},
	{"cronjobs", "CronJob", "batch", "v1", "Namespaced"},
	{"horizontalpodautoscalers", "HorizontalPodAutoscaler", "autoscaling", "v2", "Namespaced"},
	{"poddisruptionbudgets", "PodDisruptionBudget", "policy", "v1", "Namespaced"},
	{"priorityclasses", "PriorityClass", "scheduling.k8s.io", "v1", "Cluster"},
	{"runtimeclasses", "RuntimeClass", "node.k8s.io", "v1", "Cluster"},
	{"leases", "Lease", "coordination.k8s.io", "v1", "Namespaced"},
	{"mutatingwebhookconfigurations", "MutatingWebhookConfiguration", "admissionregistration.k8s.io", "v1", "Cluster"},
	{"validatingwebhookconfigurations", "ValidatingWebhookConfiguration", "admissionregistration.k8s.io", "v1", "Cluster"},
	{"endpointslices", "EndpointSlice", "discovery.k8s.io", "v1", "Namespaced"},
	{"ingresses", "Ingress", "networking.k8s.io", "v1", "Namespaced"},
	{"ingressclasses", "IngressClass", "networking.k8s.io", "v1", "Cluster"},
	{"networkpolicies", "NetworkPolicy", "networking.k8s.io", "v1", "Namespaced"},
	{"storageclasses", "StorageClass", "storage.k8s.io", "v1", "Cluster"},
	{"clusterroles", "ClusterRole", "rbac.authorization.k8s.io", "v1", "Cluster"},
	{"roles", "Role", "rbac.authorization.k8s.io", "v1", "Namespaced"},
	{"clusterrolebindings", "ClusterRoleBinding", "rbac.authorization.k8s.io", "v1", "Cluster"},
	{"rolebindings", "RoleBinding", "rbac.authorization.k8s.io", "v1", "Namespaced"},
	{"customresourcedefinitions", "CustomResourceDefinition", "apiextensions.k8s.io", "v1", "Cluster"},
}

// SeedCluster turns a server seeded with SeedPods into a small but complete cluster: every stock
// kind registered, namespaces, eight nodes, a Deployment, ReplicaSet, Service, ConfigMap and TLS
// Secret per app and namespace, warning events for the crash-looping and pending pods, one
// Deployment below its replica count, a failed Job, a pending volume claim and metrics-server
// usage for pods and nodes. now anchors event and job timestamps so the Timeline has recent rows.
func SeedCluster(s *Server, now time.Time) {
	for _, k := range builtinKinds {
		s.Register(k.plural, k.kind, k.group, k.version, k.scope, nil)
	}
	s.mu.Lock()
	s.metrics = true
	pods := []Object{}
	for _, o := range s.store {
		if o["kind"] == "Pod" {
			pods = append(pods, o)
		}
	}
	s.mu.Unlock()
	sort.Slice(pods, func(i, j int) bool { return keyOf(pods[i]) < keyOf(pods[j]) })

	ts := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339) }
	put := func(o Object) { s.seed(o) }
	meta := func(name, namespace string, extra Object) Object {
		m := Object{"name": name, "creationTimestamp": "2026-11-01T08:00:00Z", "uid": fmt.Sprintf("uid-%s-%s", namespace, name)}
		if namespace != "" {
			m["namespace"] = namespace
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	namespaces := map[string]bool{"default": true, "kube-system": true}
	type appKey struct{ ns, app string }
	apps := map[appKey]*struct {
		total, ready int
		image        string
	}{}
	var order []appKey
	for _, p := range pods {
		m := p["metadata"].(Object)
		ns := m["namespace"].(string)
		namespaces[ns] = true
		app, _ := m["labels"].(Object)["app"].(string)
		k := appKey{ns, app}
		a := apps[k]
		if a == nil {
			a = &struct {
				total, ready int
				image        string
			}{}
			apps[k] = a
			order = append(order, k)
			containers, _ := p["spec"].(Object)["containers"].([]any)
			if len(containers) > 0 {
				a.image, _ = containers[0].(Object)["image"].(string)
			}
		}
		a.total++
		if podReady(p) {
			a.ready++
		}
	}
	nsNames := make([]string, 0, len(namespaces))
	for ns := range namespaces {
		nsNames = append(nsNames, ns)
	}
	sort.Strings(nsNames)
	for _, ns := range nsNames {
		put(Object{"apiVersion": "v1", "kind": "Namespace", "metadata": meta(ns, "", Object{"labels": Object{"kubernetes.io/metadata.name": ns}}),
			"spec": Object{"finalizers": []any{"kubernetes"}}, "status": Object{"phase": "Active"}})
		put(Object{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": meta("default", ns, nil)})
	}

	for i := 0; i < 8; i++ {
		name := fmt.Sprintf("node-%02d", i)
		ready := Object{"type": "Ready", "status": "True", "reason": "KubeletReady", "message": "kubelet is posting ready status", "lastTransitionTime": "2026-11-01T07:00:00Z"}
		conditions := []any{
			Object{"type": "MemoryPressure", "status": "False", "reason": "KubeletHasSufficientMemory"},
			Object{"type": "DiskPressure", "status": "False", "reason": "KubeletHasNoDiskPressure"},
			Object{"type": "PIDPressure", "status": "False", "reason": "KubeletHasSufficientPID"},
			ready,
		}
		spec := Object{"podCIDR": fmt.Sprintf("172.16.%d.0/24", i), "providerID": "fake://" + name}
		if i == 7 {
			spec["taints"] = []any{Object{"key": "dedicated", "value": "batch", "effect": "NoSchedule"}}
		}
		put(Object{"apiVersion": "v1", "kind": "Node",
			"metadata": meta(name, "", Object{"labels": Object{"kubernetes.io/hostname": name, "kubernetes.io/os": "linux", "kubernetes.io/arch": "amd64",
				"node.kubernetes.io/instance-type": "e2-standard-4", "topology.kubernetes.io/zone": []string{"zone-a", "zone-b", "zone-c"}[i%3],
				"node-role.kubernetes.io/worker": ""}}),
			"spec": spec,
			"status": Object{
				"capacity":    Object{"cpu": "4", "memory": "16374584Ki", "pods": "110", "ephemeral-storage": "98831908Ki"},
				"allocatable": Object{"cpu": "3920m", "memory": "13409592Ki", "pods": "110", "ephemeral-storage": "47060071478"},
				"conditions":  conditions,
				"addresses":   []any{Object{"type": "InternalIP", "address": fmt.Sprintf("10.0.0.%d", i+10)}, Object{"type": "Hostname", "address": name}},
				"nodeInfo": Object{"kubeletVersion": "v1.33.5", "kubeProxyVersion": "v1.33.5", "osImage": "Container-Optimized OS from Google",
					"containerRuntimeVersion": "containerd://2.0.6", "kernelVersion": "6.6.97", "operatingSystem": "linux", "architecture": "amd64"},
			}})
	}

	for idx, k := range order {
		a := apps[k]
		labels := Object{"app": k.app, "app.kubernetes.io/name": k.app}
		replicas := a.total
		if idx%15 == 7 { // one in fifteen wants more pods than it has
			replicas++
		}
		deployUID := fmt.Sprintf("deploy-%s-%s", k.ns, k.app)
		template := Object{"metadata": Object{"labels": labels},
			"spec": Object{"containers": []any{Object{"name": k.app, "image": a.image, "ports": []any{Object{"containerPort": 8080, "protocol": "TCP"}},
				"resources": Object{"requests": Object{"cpu": "100m", "memory": "128Mi"}, "limits": Object{"cpu": "500m", "memory": "512Mi"}}}}}}
		put(Object{"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": meta(k.app, k.ns, Object{"uid": deployUID, "labels": labels, "generation": 3, "annotations": Object{"deployment.kubernetes.io/revision": "3"}}),
			"spec":     Object{"replicas": replicas, "selector": Object{"matchLabels": Object{"app": k.app}}, "template": template, "strategy": Object{"type": "RollingUpdate"}},
			"status": Object{"observedGeneration": 3, "replicas": a.total, "readyReplicas": a.ready, "availableReplicas": a.ready, "updatedReplicas": a.total,
				"unavailableReplicas": replicas - a.ready,
				"conditions": []any{Object{"type": "Available", "status": condStatus(a.ready >= replicas), "reason": "MinimumReplicasAvailable", "lastTransitionTime": ts(26 * time.Hour)},
					Object{"type": "Progressing", "status": "True", "reason": "NewReplicaSetAvailable", "lastTransitionTime": ts(26 * time.Hour)}}}})
		put(Object{"apiVersion": "apps/v1", "kind": "ReplicaSet",
			"metadata": meta(k.app+"-"+ReplicaSetHash, k.ns, Object{"uid": fmt.Sprintf("rs-%s-%s", k.ns, k.app), "labels": labels,
				"annotations":     Object{"deployment.kubernetes.io/revision": "3"},
				"ownerReferences": []any{Object{"apiVersion": "apps/v1", "kind": "Deployment", "name": k.app, "uid": deployUID, "controller": true, "blockOwnerDeletion": true}}}),
			"spec":   Object{"replicas": replicas, "selector": Object{"matchLabels": Object{"app": k.app}}, "template": template},
			"status": Object{"replicas": a.total, "readyReplicas": a.ready, "availableReplicas": a.ready, "fullyLabeledReplicas": a.total}})
		svcType := "ClusterIP"
		if idx == 0 {
			svcType = "LoadBalancer"
		}
		put(Object{"apiVersion": "v1", "kind": "Service", "metadata": meta(k.app, k.ns, Object{"labels": labels}),
			"spec": Object{"type": svcType, "clusterIP": fmt.Sprintf("10.96.%d.%d", idx/250, idx%250+1), "selector": Object{"app": k.app},
				"ports": []any{Object{"name": "http", "port": 80, "targetPort": 8080, "protocol": "TCP"}}},
			"status": Object{"loadBalancer": Object{}}})
		put(Object{"apiVersion": "v1", "kind": "ConfigMap", "metadata": meta(k.app+"-config", k.ns, Object{"labels": labels}),
			"data": Object{"LOG_LEVEL": "info", "app.properties": "server.port=8080\nfeature.flags=search,checkout\n"}})
		put(Object{"apiVersion": "v1", "kind": "Secret", "type": "kubernetes.io/tls", "metadata": meta(k.app+"-tls", k.ns, Object{"labels": labels}),
			"data": Object{"tls.crt": "RkFLRS1DRVJULU5PVC1BLVNFQ1JFVA==", "tls.key": "RkFLRS1LRVktTk9ULUEtU0VDUkVU"}})
		put(Object{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": meta(k.app, k.ns, Object{"labels": labels})})
	}

	// Events: warnings for the pods the Problems page should list, and a few normal ones.
	n := 0
	for i, p := range pods {
		m := p["metadata"].(Object)
		name, ns := m["name"].(string), m["namespace"].(string)
		reason, message, typ := "", "", "Warning"
		switch waitingReason(p) {
		case "CrashLoopBackOff":
			reason, message = "BackOff", "Back-off restarting failed container "+m["labels"].(Object)["app"].(string)+" in pod "+name
		case "ContainerCreating":
			reason, message = "FailedScheduling", "0/8 nodes are available: 1 node(s) had untolerated taint {dedicated: batch}, 7 Insufficient cpu. preemption: 0/8 nodes are available."
		default:
			if i%25 != 0 {
				continue
			}
			reason, message, typ = "Pulled", "Container image already present on machine", "Normal"
		}
		n++
		put(Object{"apiVersion": "v1", "kind": "Event", "metadata": meta(fmt.Sprintf("%s.%x", name, 0x1800000+n), ns, nil),
			"involvedObject": Object{"kind": "Pod", "namespace": ns, "name": name, "apiVersion": "v1", "uid": m["uid"]},
			"reason":         reason, "message": message, "type": typ, "count": 1 + i%9,
			"firstTimestamp": ts(time.Duration(30+i%90) * time.Minute), "lastTimestamp": ts(time.Duration(1+i%25) * time.Minute),
			"source": Object{"component": "kubelet", "host": p["spec"].(Object)["nodeName"]}, "reportingComponent": "kubelet"})
	}

	first := "default"
	if len(order) > 0 {
		first = order[0].ns
	}
	put(Object{"apiVersion": "batch/v1", "kind": "CronJob", "metadata": meta("nightly-report", first, nil),
		"spec": Object{"schedule": "0 2 * * *", "concurrencyPolicy": "Forbid", "suspend": false,
			"jobTemplate": Object{"spec": Object{"backoffLimit": 2, "template": Object{"spec": Object{"restartPolicy": "Never",
				"containers": []any{Object{"name": "report", "image": "registry.example/report:2.1.0"}}}}}}},
		"status": Object{"lastScheduleTime": ts(3 * time.Hour)}})
	put(Object{"apiVersion": "batch/v1", "kind": "Job", "metadata": meta("nightly-report-29010120", first, Object{"labels": Object{"job-name": "nightly-report-29010120"},
		"ownerReferences": []any{Object{"apiVersion": "batch/v1", "kind": "CronJob", "name": "nightly-report", "uid": fmt.Sprintf("uid-%s-nightly-report", first), "controller": true}}}),
		"spec": Object{"backoffLimit": 2, "completions": 1, "parallelism": 1, "template": Object{"spec": Object{"restartPolicy": "Never",
			"containers": []any{Object{"name": "report", "image": "registry.example/report:2.1.0"}}}}},
		"status": Object{"failed": 3, "startTime": ts(3 * time.Hour),
			"conditions": []any{Object{"type": "Failed", "status": "True", "reason": "BackoffLimitExceeded", "message": "Job has reached the specified backoff limit", "lastTransitionTime": ts(170 * time.Minute)}}}})
	put(Object{"apiVersion": "storage.k8s.io/v1", "kind": "StorageClass", "metadata": meta("standard-rwo", "", Object{"annotations": Object{"storageclass.kubernetes.io/is-default-class": "true"}}),
		"provisioner": "pd.csi.storage.gke.io", "reclaimPolicy": "Delete", "volumeBindingMode": "WaitForFirstConsumer", "allowVolumeExpansion": true})
	put(Object{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": meta("data-report-0", first, nil),
		"spec":   Object{"accessModes": []any{"ReadWriteOnce"}, "storageClassName": "fast-ssd", "resources": Object{"requests": Object{"storage": "50Gi"}}},
		"status": Object{"phase": "Pending"}})
	put(Object{"apiVersion": "scheduling.k8s.io/v1", "kind": "PriorityClass", "metadata": meta("system-cluster-critical", "", nil), "value": 2000000000, "globalDefault": false,
		"description": "Used for system critical pods that must run in the cluster."})
	put(Object{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "ClusterRole", "metadata": meta("view", "", nil),
		"rules": []any{Object{"apiGroups": []any{""}, "resources": []any{"pods", "services", "configmaps"}, "verbs": []any{"get", "list", "watch"}}}})
	put(Object{"apiVersion": "networking.k8s.io/v1", "kind": "IngressClass", "metadata": meta("nginx", "", nil), "spec": Object{"controller": "k8s.io/ingress-nginx"}})
}

// seed stores an object without a watch event, like SeedPods.
func (s *Server) seed(o Object) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rv++
	m := o["metadata"].(Object)
	m["resourceVersion"] = strconv.Itoa(s.rv)
	s.store[keyOf(o)] = o
}

const (
	ssarPath       = "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews"
	selfReviewPath = "/apis/authentication.k8s.io/v1/selfsubjectreviews"
)

// serveSelfReview answers SelfSubjectAccessReview (allowed, unless the resource, or the subresource as
// "pods/proxy", was forbidden with Forbid) and SelfSubjectReview (a fixed user), so the access check in
// Settings works.
func (s *Server) serveSelfReview(w http.ResponseWriter, r *http.Request, path string) {
	var review Object
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&review); err != nil {
		send(w, 400, Object{"kind": "Status", "code": 400, "message": "invalid review: " + err.Error()})
		return
	}
	if path == selfReviewPath {
		send(w, 201, Object{"apiVersion": "authentication.k8s.io/v1", "kind": "SelfSubjectReview",
			"status": Object{"userInfo": Object{"username": "fakeapi-user", "groups": []any{"system:authenticated"}}}})
		return
	}
	spec, _ := review["spec"].(Object)
	attrs, _ := spec["resourceAttributes"].(Object)
	resource, _ := attrs["resource"].(string)
	subresource, _ := attrs["subresource"].(string)
	s.mu.Lock()
	denied := s.forbidden[resource] || s.forbidden[resource+"/"+subresource]
	s.mu.Unlock()
	status := Object{"allowed": !denied}
	if denied {
		status["reason"] = "forbidden by the fake API server"
	}
	send(w, 201, Object{"apiVersion": "authorization.k8s.io/v1", "kind": "SelfSubjectAccessReview", "spec": spec, "status": status})
}

// podUse is one running pod's usage as metrics.k8s.io reports it (and the fake Prometheus serves).
type podUse struct {
	pod        Object
	containers []containerUse
}

type containerUse struct {
	name     string
	cpuMilli int // millicores
	memMi    int // MiB
}

// podUsage lists the running pods (of one namespace, or all) with their containers' usage, in key
// order. A deterministic spread: some pods sit far above their 100m/128Mi requests. A pod's usage
// is the same whether one namespace or all are asked for. Needs s.mu.
func (s *Server) podUsage(namespace string) []podUse {
	var keys []string
	for k, o := range s.store {
		if o["kind"] == "Pod" && podPhase(o) == "Running" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := make([]podUse, 0, len(keys))
	for i, k := range keys {
		o := s.store[k]
		if m, _ := o["metadata"].(Object); namespace != "" && m["namespace"] != namespace {
			continue
		}
		use := podUse{pod: o}
		for j, c := range o["spec"].(Object)["containers"].([]any) {
			name, _ := c.(Object)["name"].(string)
			use.containers = append(use.containers, containerUse{name: name, cpuMilli: 5 + (i*37+j*11)%240, memMi: 40 + (i*53+j*7)%420})
		}
		out = append(out, use)
	}
	return out
}

// nodeUsage is each node's usage (name order) as metrics.k8s.io reports it. Needs s.mu.
func (s *Server) nodeUsage() (names []string, cpuMilli, memMi []int) {
	for _, o := range s.store {
		if o["kind"] == "Node" {
			names = append(names, o["metadata"].(Object)["name"].(string))
		}
	}
	sort.Strings(names)
	for i := range names {
		cpuMilli = append(cpuMilli, 900+i*310%2600)
		memMi = append(memMi, 5200+i*730%7000)
	}
	return names, cpuMilli, memMi
}

// serveMetrics answers metrics.k8s.io lists with usage derived from the stored pods and nodes.
func (s *Server) serveMetrics(w http.ResponseWriter, kind, namespace string) {
	s.mu.Lock()
	var items []any
	if kind == "pods" {
		for _, use := range s.podUsage(namespace) {
			m := use.pod["metadata"].(Object)
			var containers []any
			for _, c := range use.containers {
				containers = append(containers, Object{"name": c.name, "usage": Object{"cpu": fmt.Sprintf("%dm", c.cpuMilli), "memory": fmt.Sprintf("%dMi", c.memMi)}})
			}
			items = append(items, Object{"metadata": Object{"name": m["name"], "namespace": m["namespace"], "creationTimestamp": time.Now().UTC().Format(time.RFC3339)},
				"timestamp": time.Now().UTC().Format(time.RFC3339), "window": "20s", "containers": containers})
		}
	} else {
		names, cpu, mem := s.nodeUsage()
		for i, name := range names {
			items = append(items, Object{"metadata": Object{"name": name}, "timestamp": time.Now().UTC().Format(time.RFC3339), "window": "20s",
				"usage": Object{"cpu": fmt.Sprintf("%dm", cpu[i]), "memory": fmt.Sprintf("%dMi", mem[i])}})
		}
	}
	s.mu.Unlock()
	if items == nil {
		items = []any{}
	}
	send(w, 200, Object{"kind": strings.TrimSuffix(strings.ToUpper(kind[:1])+kind[1:], "s") + "MetricsList", "apiVersion": "metrics.k8s.io/v1beta1", "metadata": Object{}, "items": items})
}

func podPhase(p Object) string {
	st, _ := p["status"].(Object)
	phase, _ := st["phase"].(string)
	return phase
}

func podReady(p Object) bool {
	st, _ := p["status"].(Object)
	conditions, _ := st["conditions"].([]any)
	for _, c := range conditions {
		if cm, _ := c.(Object); cm["type"] == "Ready" {
			return cm["status"] == "true" || cm["status"] == "True"
		}
	}
	return false
}

func waitingReason(p Object) string {
	st, _ := p["status"].(Object)
	statuses, _ := st["containerStatuses"].([]any)
	for _, c := range statuses {
		state, _ := c.(Object)["state"].(Object)
		if waiting, ok := state["waiting"].(Object); ok {
			r, _ := waiting["reason"].(string)
			return r
		}
	}
	return ""
}

func condStatus(ok bool) string {
	if ok {
		return "True"
	}
	return "False"
}
