package livetest

import (
	"fmt"
	"time"
)

// The second wave of incidents: what is wrong that is not a pod's own state (scheduling reasons,
// Services, Ingresses, claims, autoscalers, a node that strands a workload).
var secondWave = []Incident{
	{"unschedulable-memory", "pods", "Cannot be scheduled", true, "scheduled", "no node has enough memory"},
	{"unschedulable-selector", "pods", "Cannot be scheduled", true, "scheduled", "the nodeSelector matches no node"},
	{"unschedulable-claim", "pods", "Cannot be scheduled", true, "scheduled", "its claim is not bound"},
	{"unschedulable-anti-affinity", "pods", "Cannot be scheduled", true, "scheduled", "pod anti-affinity leaves no node"},
	{"unschedulable-spread", "pods", "Cannot be scheduled", true, "scheduled", "topology spread constraints leave no node"},
	{"unschedulable-volume-zone", "pods", "Cannot be scheduled", true, "scheduled", "its volume is in another zone"},
	{"unschedulable-ports", "pods", "Cannot be scheduled", true, "scheduled", "the host port is taken on every node"},
	{"unschedulable-max-pods", "pods", "Cannot be scheduled", true, "scheduled", "every node is at its pod limit"},
	{"stranded", "deployments", "Its node is not ready", true, "node", "both pods run on node-down, which stopped reporting"},
	{"svc-no-endpoints", "services", "", true, "matches no pod", "the selector matches no pod"},
	{"svc-unready", "services", "", true, "ready", "the selector matches only a pod that is not ready"},
	{"svc-wrong-port", "services", "", true, "port", "targetPort names a port no container declares"},
	{"ingress-missing-backend", "ingresses", "", true, "does not exist", "the backend Service does not exist"},
	{"ingress-expired-tls", "ingresses", "", true, "expired", "its TLS Secret holds an expired certificate"},
	{"pvc-no-class", "persistentvolumeclaims", "Claim pending", true, "StorageClass", "Pending: the StorageClass does not exist"},
	{"pvc-provisioning-failed", "persistentvolumeclaims", "Claim pending", true, "could not be created", "Pending: the provisioner fails (disk quota)"},
	{"pvc-waiting-consumer", "persistentvolumeclaims", "", false, "", "Pending until a pod uses it (WaitForFirstConsumer); not a problem"},
	{"hpa-no-metrics", "horizontalpodautoscalers", "Autoscaler cannot read metrics", true, "metrics", "cannot read CPU metrics"},
	{"hpa-pinned", "horizontalpodautoscalers", "Autoscaler at its maximum", true, "maximum", "at maxReplicas and wants more"},
}

func init() { Incidents = append(Incidents, secondWave...) }

func seedSecondWave(s *Server, now time.Time) {
	ts := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339) }
	ns := IncidentsNamespace
	seq := 0
	event := func(kind, name, uid, typ, reason, message, component string, ago time.Duration, count int) {
		seq++
		s.seed(Object{"apiVersion": "v1", "kind": "Event",
			"metadata":       Object{"name": fmt.Sprintf("%s.%x", name, 0x3a00000+seq), "namespace": ns, "uid": fmt.Sprintf("uid-event-incident2-%d", seq)},
			"involvedObject": Object{"kind": kind, "namespace": ns, "name": name, "uid": uid},
			"type":           typ, "reason": reason, "message": message, "count": count,
			"firstTimestamp": ts(ago + 15*time.Minute), "lastTimestamp": ts(ago), "source": Object{"component": component}})
	}
	container := func(name string, extra Object) Object {
		c := Object{"name": name, "image": "registry.example/" + name + ":1.0", "resources": Object{"requests": Object{"cpu": "100m", "memory": "128Mi"}}}
		for k, v := range extra {
			c[k] = v
		}
		return c
	}
	pending := func(name, message string, spec Object) {
		uid := "uid-pod-incident-" + name
		sp := Object{"restartPolicy": "Always", "containers": []any{container(name, nil)}}
		for k, v := range spec {
			sp[k] = v
		}
		s.seed(Object{"apiVersion": "v1", "kind": "Pod", "metadata": Object{"name": name, "namespace": ns, "uid": uid, "creationTimestamp": ts(20 * time.Minute), "labels": Object{"app": name, "scenario": "incidents"}},
			"spec": sp, "status": Object{"phase": "Pending", "qosClass": "Burstable", "conditions": []any{
				Object{"type": "PodScheduled", "status": "False", "reason": "Unschedulable", "message": message, "lastTransitionTime": ts(20 * time.Minute)}}}})
		event("Pod", name, uid, "Warning", "FailedScheduling", message, "default-scheduler", time.Minute, 12)
	}
	tail := " preemption: 0/9 nodes are available: 9 Preemption is not helpful for scheduling."
	pending("unschedulable-memory", "0/9 nodes are available: 1 node(s) had untolerated taint {node.kubernetes.io/unreachable: }, 8 Insufficient memory."+tail,
		Object{"containers": []any{container("unschedulable-memory", Object{"resources": Object{"requests": Object{"cpu": "100m", "memory": "64Gi"}}})}})
	pending("unschedulable-selector", "0/9 nodes are available: 1 node(s) had untolerated taint {node.kubernetes.io/unreachable: }, 8 node(s) didn't match Pod's node affinity/selector."+tail,
		Object{"nodeSelector": Object{"cloud.google.com/gke-nodepool": "gpu-pool"}})
	pending("unschedulable-claim", "0/9 nodes are available: pod has unbound immediate PersistentVolumeClaims."+tail,
		Object{"volumes": []any{Object{"name": "data", "persistentVolumeClaim": Object{"claimName": "pvc-no-class"}}}})
	pending("unschedulable-anti-affinity", "0/9 nodes are available: 1 node(s) had untolerated taint {node.kubernetes.io/unreachable: }, 8 node(s) didn't match pod anti-affinity rules."+tail,
		Object{"affinity": Object{"podAntiAffinity": Object{"requiredDuringSchedulingIgnoredDuringExecution": []any{Object{"topologyKey": "kubernetes.io/hostname", "labelSelector": Object{"matchLabels": Object{"tier": "web"}}}}}}})
	pending("unschedulable-spread", "0/9 nodes are available: 1 node(s) had untolerated taint {node.kubernetes.io/unreachable: }, 8 node(s) didn't match pod topology spread constraints."+tail,
		Object{"topologySpreadConstraints": []any{Object{"maxSkew": 1, "topologyKey": "topology.kubernetes.io/zone", "whenUnsatisfiable": "DoNotSchedule", "labelSelector": Object{"matchLabels": Object{"app": "unschedulable-spread"}}}}})
	pending("unschedulable-volume-zone", "0/9 nodes are available: 1 node(s) had untolerated taint {node.kubernetes.io/unreachable: }, 8 node(s) had volume node affinity conflict."+tail, nil)
	pending("unschedulable-ports", "0/9 nodes are available: 1 node(s) had untolerated taint {node.kubernetes.io/unreachable: }, 8 node(s) didn't have free ports for the requested pod ports."+tail,
		Object{"containers": []any{container("unschedulable-ports", Object{"ports": []any{Object{"containerPort": 80, "hostPort": 80, "protocol": "TCP"}}})}})
	pending("unschedulable-max-pods", "0/9 nodes are available: 1 node(s) had untolerated taint {node.kubernetes.io/unreachable: }, 8 Too many pods."+tail, nil)

	// A workload whose every pod sits on the node that stopped reporting.
	labels := Object{"app": "stranded"}
	s.seed(Object{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": Object{"name": "stranded", "namespace": ns, "uid": "uid-deploy-incident-stranded", "generation": 1, "creationTimestamp": ts(10 * 24 * time.Hour), "labels": labels},
		"spec": Object{"replicas": 2, "selector": Object{"matchLabels": labels}, "template": Object{"metadata": Object{"labels": labels}, "spec": Object{"containers": []any{container("stranded", nil)}}}},
		"status": Object{"observedGeneration": 1, "replicas": 2, "readyReplicas": 0, "availableReplicas": 0, "unavailableReplicas": 2, "conditions": []any{
			Object{"type": "Available", "status": "False", "reason": "MinimumReplicasUnavailable", "message": "Deployment does not have minimum availability.", "lastTransitionTime": ts(24 * time.Minute)}}}})
	s.seed(Object{"apiVersion": "apps/v1", "kind": "ReplicaSet", "metadata": Object{"name": "stranded-6b7c8d9f5", "namespace": ns, "uid": "uid-rs-incident-stranded", "labels": labels,
		"ownerReferences": []any{Object{"apiVersion": "apps/v1", "kind": "Deployment", "name": "stranded", "uid": "uid-deploy-incident-stranded", "controller": true}}},
		"spec": Object{"replicas": 2, "selector": Object{"matchLabels": labels}}, "status": Object{"replicas": 2, "readyReplicas": 0}})
	for i, suffix := range []string{"x2k9p", "q7m4t"} {
		name := "stranded-6b7c8d9f5-" + suffix
		s.seed(Object{"apiVersion": "v1", "kind": "Pod", "metadata": Object{"name": name, "namespace": ns, "uid": "uid-pod-incident-" + name, "creationTimestamp": ts(10 * 24 * time.Hour), "labels": labels,
			"ownerReferences": []any{Object{"apiVersion": "apps/v1", "kind": "ReplicaSet", "name": "stranded-6b7c8d9f5", "uid": "uid-rs-incident-stranded", "controller": true}}},
			"spec": Object{"nodeName": "node-down", "containers": []any{container("stranded", nil)},
				"tolerations": []any{Object{"key": "node.kubernetes.io/unreachable", "operator": "Exists", "effect": "NoExecute", "tolerationSeconds": 300}}},
			"status": Object{"phase": "Running", "podIP": fmt.Sprintf("172.16.98.%d", i+1), "hostIP": "10.0.0.40", "conditions": []any{
				Object{"type": "PodScheduled", "status": "True"},
				Object{"type": "Ready", "status": "False", "reason": "NodeNotReady", "lastTransitionTime": ts(24 * time.Minute)}},
				"containerStatuses": []any{Object{"name": "stranded", "ready": false, "restartCount": 0, "state": Object{"running": Object{"startedAt": ts(10 * 24 * time.Hour)}}}}}})
	}

	// Services: a selector that matches nothing, one that matches only an unready pod, a targetPort nobody declares.
	service := func(name string, selector Object, targetPort any) {
		s.seed(Object{"apiVersion": "v1", "kind": "Service", "metadata": Object{"name": name, "namespace": ns, "uid": "uid-svc-incident-" + name, "creationTimestamp": ts(5 * 24 * time.Hour)},
			"spec": Object{"type": "ClusterIP", "clusterIP": "10.96.200." + fmt.Sprint(len(name)), "selector": selector, "ports": []any{Object{"name": "http", "port": 80, "targetPort": targetPort, "protocol": "TCP"}}}})
	}
	service("svc-no-endpoints", Object{"app": "checkout-v2"}, 8080)
	s.seed(Object{"apiVersion": "v1", "kind": "Endpoints", "metadata": Object{"name": "svc-no-endpoints", "namespace": ns, "uid": "uid-ep-incident-svc-no-endpoints"}})
	service("svc-unready", Object{"app": "not-ready"}, 8080)
	s.seed(Object{"apiVersion": "v1", "kind": "Endpoints", "metadata": Object{"name": "svc-unready", "namespace": ns, "uid": "uid-ep-incident-svc-unready"},
		"subsets": []any{Object{"notReadyAddresses": []any{Object{"ip": "172.16.99.9", "targetRef": Object{"kind": "Pod", "name": "not-ready", "namespace": ns}}}, "ports": []any{Object{"name": "http", "port": 8080, "protocol": "TCP"}}}}})
	service("svc-wrong-port", Object{"app": "db-0"}, "metrics")
	s.seed(Object{"apiVersion": "v1", "kind": "Endpoints", "metadata": Object{"name": "svc-wrong-port", "namespace": ns, "uid": "uid-ep-incident-svc-wrong-port"}})

	// Ingresses: a backend Service that does not exist, and an expired certificate.
	ingress := func(name, host, backend, secret string) {
		spec := Object{"ingressClassName": "nginx", "rules": []any{Object{"host": host, "http": Object{"paths": []any{Object{"path": "/", "pathType": "Prefix",
			"backend": Object{"service": Object{"name": backend, "port": Object{"number": 80}}}}}}}}}
		if secret != "" {
			spec["tls"] = []any{Object{"hosts": []any{host}, "secretName": secret}}
		}
		s.seed(Object{"apiVersion": "networking.k8s.io/v1", "kind": "Ingress", "metadata": Object{"name": name, "namespace": ns, "uid": "uid-ing-incident-" + name, "creationTimestamp": ts(3 * 24 * time.Hour)},
			"spec": spec, "status": Object{"loadBalancer": Object{"ingress": []any{Object{"ip": "34.0.0.10"}}}}})
	}
	ingress("ingress-missing-backend", "shop.incidents.example", "storefront-v3", "")
	ingress("ingress-expired-tls", "tls-expired.incidents.example", "svc-unready", "tls-expired")

	// Claims Pending for different reasons.
	claim := func(name, class string) {
		s.seed(Object{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": Object{"name": name, "namespace": ns, "uid": "uid-pvc-incident-" + name, "creationTimestamp": ts(40 * time.Minute)},
			"spec":   Object{"accessModes": []any{"ReadWriteOnce"}, "storageClassName": class, "resources": Object{"requests": Object{"storage": "100Gi"}}},
			"status": Object{"phase": "Pending"}})
	}
	claim("pvc-no-class", "fast-ssd")
	event("PersistentVolumeClaim", "pvc-no-class", "uid-pvc-incident-pvc-no-class", "Warning", "ProvisioningFailed", `storageclass.storage.k8s.io "fast-ssd" not found`, "persistentvolume-controller", 30*time.Second, 160)
	// An Immediate class, so the provisioner tries (and fails) without waiting for a pod.
	s.seed(Object{"apiVersion": "storage.k8s.io/v1", "kind": "StorageClass", "metadata": Object{"name": "premium-rwo", "uid": "uid-sc-premium-rwo"},
		"provisioner": "pd.csi.storage.gke.io", "parameters": Object{"type": "pd-ssd"}, "reclaimPolicy": "Delete", "volumeBindingMode": "Immediate", "allowVolumeExpansion": true})
	claim("pvc-provisioning-failed", "premium-rwo")
	event("PersistentVolumeClaim", "pvc-provisioning-failed", "uid-pvc-incident-pvc-provisioning-failed", "Warning", "ProvisioningFailed",
		`failed to provision volume with StorageClass "premium-rwo": rpc error: code = ResourceExhausted desc = Quota 'SSD_TOTAL_GB' exceeded. Limit: 500.0 in region me-central2.`, "pd.csi.storage.gke.io_gke-1a2b3c-csi", 2*time.Minute, 23)
	claim("pvc-waiting-consumer", "standard-rwo")
	event("PersistentVolumeClaim", "pvc-waiting-consumer", "uid-pvc-incident-pvc-waiting-consumer", "Normal", "WaitForFirstConsumer", "waiting for first consumer to be created before binding", "persistentvolume-controller", time.Minute, 150)

	// Autoscalers: one that cannot read metrics, one pinned at its maximum.
	hpa := func(name string, min, max, current, desired int, conditions []any, metrics []any) {
		s.seed(Object{"apiVersion": "autoscaling/v2", "kind": "HorizontalPodAutoscaler", "metadata": Object{"name": name, "namespace": ns, "uid": "uid-hpa-incident-" + name, "creationTimestamp": ts(7 * 24 * time.Hour)},
			"spec": Object{"scaleTargetRef": Object{"apiVersion": "apps/v1", "kind": "Deployment", "name": "quota-refused"}, "minReplicas": min, "maxReplicas": max,
				"metrics": []any{Object{"type": "Resource", "resource": Object{"name": "cpu", "target": Object{"type": "Utilization", "averageUtilization": 70}}}}},
			"status": func() Object {
				st := Object{"currentReplicas": current, "desiredReplicas": desired, "conditions": conditions}
				if metrics != nil {
					st["currentMetrics"] = metrics
				}
				return st
			}()})
	}
	hpa("hpa-no-metrics", 2, 10, 2, 2, []any{
		Object{"type": "AbleToScale", "status": "True", "reason": "SucceededGetScale", "message": "the HPA controller was able to get the target's current scale", "lastTransitionTime": ts(7 * 24 * time.Hour)},
		Object{"type": "ScalingActive", "status": "False", "reason": "FailedGetResourceMetric", "message": "the HPA was unable to compute the replica count: failed to get cpu utilization: unable to get metrics for resource cpu: no metrics returned from resource metrics API", "lastTransitionTime": ts(3 * time.Hour)},
	}, nil)
	hpa("hpa-pinned", 2, 6, 6, 6, []any{
		Object{"type": "AbleToScale", "status": "True", "reason": "ReadyForNewScale", "message": "recommended size matches current size", "lastTransitionTime": ts(2 * time.Hour)},
		Object{"type": "ScalingActive", "status": "True", "reason": "ValidMetricFound", "message": "the HPA was able to successfully calculate a replica count from cpu resource utilization (percentage of request)", "lastTransitionTime": ts(7 * 24 * time.Hour)},
		Object{"type": "ScalingLimited", "status": "True", "reason": "TooManyReplicas", "message": "the desired replica count is more than the maximum replica count", "lastTransitionTime": ts(2 * time.Hour)},
	}, []any{Object{"type": "Resource", "resource": Object{"name": "cpu", "current": Object{"averageUtilization": 168, "averageValue": "168m"}}}})
}
