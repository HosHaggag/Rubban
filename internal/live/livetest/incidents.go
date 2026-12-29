package livetest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// IncidentsNamespace holds one workload for every failure Rubban detects or explains.
const IncidentsNamespace = "incidents"

// Incident is one scenario of SeedIncidents: the object that shows the failure and what the
// Problems page and the Diagnosis are expected to say about it.
type Incident struct {
	Name     string `json:"name"`     // object name in IncidentsNamespace (or the cluster-scoped name)
	Resource string `json:"resource"` // plural: pods, deployments, jobs, cronjobs, persistentvolumeclaims, secrets, resourcequotas, namespaces, nodes
	Problem  string `json:"problem"`  // expected Problems title, matched as a substring; "" when no rule covers it yet
	Diagnose bool   `json:"diagnose"` // the details drawer is expected to show a Diagnosis card
	Expect   string `json:"expect"`   // a word of the Diagnosis title it should show; "" for any title
	Note     string `json:"note"`     // the failure, in plain words
}

// Incidents lists the scenarios SeedIncidents creates, in a stable order.
var Incidents = []Incident{
	{"volume-missing-configmap", "pods", "Pending", true, "volume", "FailedMount: the ConfigMap behind a volume does not exist"},
	{"volume-multi-attach", "pods", "Pending", true, "volume", "FailedAttachVolume: a ReadWriteOnce disk is attached to another node"},
	{"sandbox-cni", "pods", "Pending", true, "network", "FailedCreatePodSandBox: the CNI plugin fails"},
	{"start-not-on-path", "pods", "CrashLoopBackOff", true, "cannot start", "StartError 128: the command is not on the PATH"},
	{"start-permission", "pods", "RunContainerError", true, "cannot start", "RunContainerError: the entrypoint cannot be executed"},
	{"start-exec-format", "pods", "CrashLoopBackOff", true, "cannot start", "exec format error: image for another CPU"},
	{"init-stuck", "pods", "Pending", true, "init container", "an init container has been running for 20 minutes"},
	{"liveness-kills", "pods", "CrashLoopBackOff", true, "Crash loop", "the liveness probe kills the container"},
	{"oom-killed", "pods", "CrashLoopBackOff", true, "memory", "OOMKilled: over its memory limit"},
	{"image-pull", "pods", "ImagePullBackOff", true, "Image", "the image tag does not exist"},
	{"config-missing", "pods", "CreateContainerConfigError", true, "Configuration", "a Secret referenced by env does not exist"},
	{"unschedulable", "pods", "Cannot be scheduled", true, "scheduled", "no node has enough CPU"},
	{"not-ready", "pods", "Not ready", true, "not ready", "running, but the readiness probe fails"},
	{"preempted", "pods", "higher-priority", true, "higher-priority", "removed for a higher-priority pod"},
	{"node-shutdown", "pods", "Failed", true, "node shutdown", "ended by the shutdown of its spot node"},
	{"quota-refused", "deployments", "Pods cannot be created", true, "cannot be created", "FailedCreate: exceeded quota"},
	{"pod-security-refused", "deployments", "Pods cannot be created", true, "cannot be created", "FailedCreate: violates PodSecurity"},
	{"webhook-refused", "deployments", "Pods cannot be created", true, "cannot be created", "FailedCreate: an admission webhook denies the pods"},
	{"serviceaccount-missing", "deployments", "Pods cannot be created", true, "cannot be created", "FailedCreate: serviceaccount not found"},
	{"limitrange-refused", "deployments", "Pods cannot be created", true, "cannot be created", "FailedCreate: over the LimitRange maximum"},
	{"job-backoff", "jobs", "Job failed", true, "gave up", "BackoffLimitExceeded"},
	{"job-deadline", "jobs", "Job failed", true, "out of time", "DeadlineExceeded"},
	{"data-nearly-full", "persistentvolumeclaims", "Volume almost full", false, "", "a claim 96% full (kubelet summary)"},
	{"logs-filling", "persistentvolumeclaims", "Volume filling up", false, "", "a claim 88% full, inodes 91% (kubelet summary)"},
	{"stuck-terminating", "pods", "Stuck deleting", true, "finalizers", "deleted 40 minutes ago, held by a finalizer"},
	{"old-data", "persistentvolumeclaims", "Claim stuck deleting", true, "in use", "deleting for 30 minutes, still mounted (pvc-protection)"},
	{"incidents-terminating", "namespaces", "Namespace stuck terminating", true, "inside", "Terminating for an hour, finalizers remain"},
	{"hourly-sync", "cronjobs", "Missed its last run", true, "missed", "missed its runs: last scheduled 5 hours ago"},
	{"nightly-etl", "cronjobs", "Missed its last run", true, "old run", "Forbid: yesterday's run is still going, so today's was skipped"},
	{"paused-report", "cronjobs", "", true, "Suspended", "suspended"},
	{"compute-quota", "resourcequotas", "Quota used up", false, "", "limits.memory used up (4Gi of 4Gi)"},
	{"pods-quota", "resourcequotas", "Quota almost used up", false, "", "19 of 20 pods"},
	{"tls-expiring", "secrets", "Certificate expiring", false, "", "TLS certificate expires in 10 days"},
	{"tls-hostile-names", "secrets", "Certificate expiring", false, "", "a certificate whose subject and names carry HTML and script (must show as text)"},
	{"tls-expired", "secrets", "Certificate expired", false, "", "TLS certificate expired 2 days ago"},
	{"node-down", "nodes", "Node not ready", false, "", "a node NotReady for 25 minutes"},
}

// SeedIncidents adds the incidents namespace to a SeedCluster server: pods, workloads, events,
// claims, quotas, certificates and a NotReady node in the states Kubernetes reports for each
// failure, with the message texts the kubelet, the runtime and the controllers really write. The
// kubelet summary (nodes/<node>/proxy/stats/summary) reports the claims' usage.
func SeedIncidents(s *Server, now time.Time) {
	ts := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339) }
	ns := IncidentsNamespace
	seq := 0
	event := func(kind, name, uid, typ, reason, message string, ago time.Duration, count int) {
		seq++
		s.seed(Object{"apiVersion": "v1", "kind": "Event",
			"metadata":       Object{"name": fmt.Sprintf("%s.%x", name, 0x2a00000+seq), "namespace": ns, "uid": fmt.Sprintf("uid-event-incident-%d", seq), "creationTimestamp": ts(ago + time.Minute)},
			"involvedObject": Object{"kind": kind, "namespace": ns, "name": name, "uid": uid, "apiVersion": "v1"},
			"type":           typ, "reason": reason, "message": message, "count": count,
			"firstTimestamp": ts(ago + 10*time.Minute), "lastTimestamp": ts(ago),
			"source": Object{"component": "kubelet"}, "reportingComponent": "kubelet"})
	}
	s.seed(Object{"apiVersion": "v1", "kind": "Namespace", "metadata": Object{"name": ns, "uid": "uid-ns-incidents", "creationTimestamp": ts(48 * time.Hour),
		"labels": Object{"kubernetes.io/metadata.name": ns, "pod-security.kubernetes.io/enforce": "restricted"}}, "status": Object{"phase": "Active"}})

	type podSpec struct {
		name, phase, node string
		age               time.Duration
		container         Object // containerStatuses[0] beyond name
		ready             bool
		conditions        []any
		init              []any // initContainerStatuses
		extra             Object
	}
	pod := func(p podSpec) string {
		uid := "uid-pod-incident-" + p.name
		if p.node == "" {
			p.node = "node-02"
		}
		status := Object{"name": p.name, "image": "registry.example/" + p.name + ":1.0", "ready": p.ready, "restartCount": 0, "started": p.ready}
		for k, v := range p.container {
			status[k] = v
		}
		since := ts(p.age - time.Minute)
		conds := []any{Object{"type": "PodScheduled", "status": "True", "lastTransitionTime": ts(p.age)}, Object{"type": "Ready", "status": condStatus(p.ready), "lastTransitionTime": since}}
		if !p.ready {
			conds[1].(Object)["reason"] = "ContainersNotReady"
			conds[1].(Object)["message"] = "containers with unready status: [" + p.name + "]"
		}
		// A condition of the same type replaces the default one.
		for _, c := range p.conditions {
			replaced := false
			for i, d := range conds {
				if d.(Object)["type"] == c.(Object)["type"] {
					conds[i], replaced = c, true
				}
			}
			if !replaced {
				conds = append(conds, c)
			}
		}
		spec := Object{"nodeName": p.node, "restartPolicy": "Always", "terminationGracePeriodSeconds": 30,
			"containers": []any{Object{"name": p.name, "image": "registry.example/" + p.name + ":1.0",
				"resources":      Object{"requests": Object{"cpu": "100m", "memory": "128Mi"}, "limits": Object{"cpu": "500m", "memory": "256Mi"}},
				"livenessProbe":  Object{"httpGet": Object{"path": "/healthz", "port": 8080}, "periodSeconds": 10},
				"readinessProbe": Object{"httpGet": Object{"path": "/ready", "port": 8080}, "periodSeconds": 5}}}}
		meta := Object{"name": p.name, "namespace": ns, "uid": uid, "creationTimestamp": ts(p.age), "labels": Object{"app": p.name, "scenario": "incidents"}}
		st := Object{"phase": p.phase, "qosClass": "Burstable", "hostIP": "10.0.0.12", "startTime": ts(p.age), "conditions": conds, "containerStatuses": []any{status}}
		if p.phase != "Pending" {
			st["podIP"] = "172.16.99." + strconv.Itoa(len(p.name))
		}
		if p.init != nil {
			st["initContainerStatuses"] = p.init
		}
		obj := Object{"apiVersion": "v1", "kind": "Pod", "metadata": meta, "spec": spec, "status": st}
		for k, v := range p.extra {
			switch k {
			case "spec":
				for sk, sv := range v.(Object) {
					if sv == nil {
						delete(spec, sk)
					} else {
						spec[sk] = sv
					}
				}
			case "metadata":
				for mk, mv := range v.(Object) {
					meta[mk] = mv
				}
			case "status":
				for sk, sv := range v.(Object) {
					st[sk] = sv
				}
			}
		}
		s.seed(obj)
		return uid
	}
	creating := Object{"state": Object{"waiting": Object{"reason": "ContainerCreating"}}}
	oci := "failed to create containerd task: failed to create shim task: OCI runtime create failed: runc create failed: unable to start container process: "

	uid := pod(podSpec{name: "volume-missing-configmap", phase: "Pending", age: 25 * time.Minute, container: creating,
		extra: Object{"spec": Object{"volumes": []any{Object{"name": "config", "configMap": Object{"name": "app-config"}}}}}})
	event("Pod", "volume-missing-configmap", uid, "Warning", "FailedMount", `MountVolume.SetUp failed for volume "config" : configmap "app-config" not found`, 40*time.Second, 14)

	uid = pod(podSpec{name: "volume-multi-attach", phase: "Pending", age: 18 * time.Minute, container: creating})
	event("Pod", "volume-multi-attach", uid, "Warning", "FailedAttachVolume", `Multi-Attach error for volume "pvc-3f2a9c1e-5b7d-4a8e-9c3f-1d2e3f4a5b6c" Volume is already exclusively attached to one node and can't be attached to another`, 50*time.Second, 9)

	uid = pod(podSpec{name: "sandbox-cni", phase: "Pending", age: 12 * time.Minute, container: creating})
	event("Pod", "sandbox-cni", uid, "Warning", "FailedCreatePodSandBox", `Failed to create pod sandbox: rpc error: code = Unknown desc = failed to setup network for sandbox "8c1b9f": plugin type="calico" failed (add): error getting ClusterInformation: connection is unauthorized: Unauthorized`, 30*time.Second, 22)

	pod(podSpec{name: "start-not-on-path", phase: "Running", age: 9 * time.Minute, container: Object{"restartCount": 4,
		"state":     Object{"waiting": Object{"reason": "CrashLoopBackOff", "message": "back-off 1m20s restarting failed container=start-not-on-path pod=start-not-on-path_incidents(4f1c)"}},
		"lastState": Object{"terminated": Object{"exitCode": 128, "reason": "StartError", "message": oci + `exec: "gunicorn": executable file not found in $PATH: unknown`, "finishedAt": ts(40 * time.Second)}}}})

	pod(podSpec{name: "start-permission", phase: "Running", age: 6 * time.Minute, container: Object{"restartCount": 3,
		"state": Object{"waiting": Object{"reason": "RunContainerError", "message": oci + `exec: "/entrypoint.sh": permission denied: unknown`}}}})

	pod(podSpec{name: "start-exec-format", phase: "Running", age: 7 * time.Minute, container: Object{"restartCount": 5,
		"state":     Object{"waiting": Object{"reason": "CrashLoopBackOff", "message": "back-off 2m40s restarting failed container=start-exec-format pod=start-exec-format_incidents(9a2b)"}},
		"lastState": Object{"terminated": Object{"exitCode": 255, "reason": "Error", "message": "exec /usr/local/bin/app: exec format error", "finishedAt": ts(time.Minute)}}}})

	uid = pod(podSpec{name: "init-stuck", phase: "Pending", age: 21 * time.Minute,
		container: Object{"state": Object{"waiting": Object{"reason": "PodInitializing"}}},
		init:      []any{Object{"name": "wait-for-db", "image": "busybox:1.36", "ready": false, "restartCount": 0, "state": Object{"running": Object{"startedAt": ts(20 * time.Minute)}}}},
		extra:     Object{"spec": Object{"initContainers": []any{Object{"name": "wait-for-db", "image": "busybox:1.36", "command": []any{"sh", "-c", "until nc -z db 5432; do sleep 2; done"}}}}}})
	event("Pod", "init-stuck", uid, "Normal", "Started", "Started container wait-for-db", 1190*time.Second, 1)

	uid = pod(podSpec{name: "liveness-kills", phase: "Running", age: 30 * time.Minute, container: Object{"restartCount": 7,
		"state":     Object{"waiting": Object{"reason": "CrashLoopBackOff", "message": "back-off 5m0s restarting failed container=liveness-kills pod=liveness-kills_incidents(77aa)"}},
		"lastState": Object{"terminated": Object{"exitCode": 137, "reason": "Error", "finishedAt": ts(44 * time.Second)}}}})
	event("Pod", "liveness-kills", uid, "Warning", "Unhealthy", "Liveness probe failed: HTTP probe failed with statuscode: 500", 50*time.Second, 21)
	event("Pod", "liveness-kills", uid, "Normal", "Killing", "Container liveness-kills failed liveness probe, will be restarted", 45*time.Second, 7)

	pod(podSpec{name: "oom-killed", phase: "Running", age: 40 * time.Minute, container: Object{"restartCount": 6,
		"state":     Object{"waiting": Object{"reason": "CrashLoopBackOff", "message": "back-off 5m0s restarting failed container=oom-killed pod=oom-killed_incidents(1b2c)"}},
		"lastState": Object{"terminated": Object{"exitCode": 137, "reason": "OOMKilled", "finishedAt": ts(2 * time.Minute)}}}})

	uid = pod(podSpec{name: "image-pull", phase: "Pending", age: 15 * time.Minute, container: Object{
		"state": Object{"waiting": Object{"reason": "ImagePullBackOff", "message": `Back-off pulling image "registry.example/image-pull:1.0.9"`}}}})
	event("Pod", "image-pull", uid, "Warning", "Failed", `Failed to pull image "registry.example/image-pull:1.0.9": rpc error: code = NotFound desc = failed to pull and unpack image "registry.example/image-pull:1.0.9": failed to resolve reference "registry.example/image-pull:1.0.9": registry.example/image-pull:1.0.9: not found`, time.Minute, 6)

	pod(podSpec{name: "config-missing", phase: "Pending", age: 11 * time.Minute, container: Object{
		"state": Object{"waiting": Object{"reason": "CreateContainerConfigError", "message": `secret "db-credentials" not found`}}}})

	uid = pod(podSpec{name: "unschedulable", phase: "Pending", age: 16 * time.Minute, container: Object{"state": Object{"waiting": Object{"reason": "ContainerCreating"}}},
		conditions: []any{Object{"type": "PodScheduled", "status": "False", "reason": "Unschedulable", "lastTransitionTime": ts(16 * time.Minute),
			"message": "0/9 nodes are available: 1 node(s) had untolerated taint {dedicated: batch}, 1 node(s) were unschedulable, 7 Insufficient cpu. preemption: 0/9 nodes are available: 2 Preemption is not helpful for scheduling, 7 No preemption victims found for incoming pod."}},
		extra: Object{"spec": Object{"nodeName": nil, "containers": []any{Object{"name": "unschedulable", "image": "registry.example/unschedulable:1.0",
			"resources": Object{"requests": Object{"cpu": "6", "memory": "2Gi"}}}}}}})
	event("Pod", "unschedulable", uid, "Warning", "FailedScheduling", "0/9 nodes are available: 1 node(s) had untolerated taint {dedicated: batch}, 1 node(s) were unschedulable, 7 Insufficient cpu. preemption: 0/9 nodes are available: 2 Preemption is not helpful for scheduling, 7 No preemption victims found for incoming pod.", 2*time.Minute, 17)

	uid = pod(podSpec{name: "not-ready", phase: "Running", age: 35 * time.Minute, container: Object{"ready": false, "started": true,
		"state": Object{"running": Object{"startedAt": ts(34 * time.Minute)}}}})
	event("Pod", "not-ready", uid, "Warning", "Unhealthy", `Readiness probe failed: Get "http://172.16.99.9:8080/ready": dial tcp 172.16.99.9:8080: connect: connection refused`, 20*time.Second, 410)

	uid = pod(podSpec{name: "preempted", phase: "Failed", age: 50 * time.Minute, container: Object{"state": Object{"terminated": Object{"exitCode": 137, "reason": "Error", "finishedAt": ts(3 * time.Minute)}}},
		conditions: []any{Object{"type": "DisruptionTarget", "status": "True", "reason": "PreemptionByScheduler", "message": "default-scheduler: preempting to accommodate a higher priority pod", "lastTransitionTime": ts(4 * time.Minute)}}})
	event("Pod", "preempted", uid, "Normal", "Preempted", "Preempted by pod 8d0b3c2e-1f4a-4b6c-9d7e-2a3b4c5d6e7f on node node-03", 4*time.Minute, 1)

	// The kubelet of a node that shuts down ends its pods; they stay listed as Failed.
	pod(podSpec{name: "node-shutdown", phase: "Failed", age: 3 * time.Hour, container: Object{"state": Object{"terminated": Object{"exitCode": 143, "reason": "Error", "finishedAt": ts(2 * time.Hour)}}},
		extra: Object{"status": Object{"reason": "Terminated", "message": "Pod was terminated in response to imminent node shutdown."}}})

	// Deployments whose ReplicaSet cannot create pods.
	refused := map[string]string{
		"quota-refused":          `Error creating: pods "quota-refused-5d8f7c9b8-x7k2p" is forbidden: exceeded quota: compute-quota, requested: limits.memory=1Gi, used: limits.memory=4Gi, limited: limits.memory=4Gi`,
		"pod-security-refused":   `Error creating: pods "pod-security-refused-5d8f7c9b8-x2" is forbidden: violates PodSecurity "restricted:latest": allowPrivilegeEscalation != false (container "app" must set securityContext.allowPrivilegeEscalation=false), unrestricted capabilities (container "app" must set securityContext.capabilities.drop=["ALL"]), runAsNonRoot != true (pod or container "app" must set securityContext.runAsNonRoot=true)`,
		"webhook-refused":        `Error creating: admission webhook "validate.kyverno.svc-fail" denied the request: policy Deployment/incidents/webhook-refused for resource violation: require-labels: label team is required`,
		"serviceaccount-missing": `Error creating: pods "serviceaccount-missing-5d8f7c9b8-" is forbidden: error looking up service account incidents/app: serviceaccount "app" not found`,
		"limitrange-refused":     `Error creating: pods "limitrange-refused-5d8f7c9b8-q" is forbidden: maximum cpu usage per Container is 2, but limit is 4`,
	}
	for _, inc := range Incidents {
		message, ok := refused[inc.Name]
		if !ok {
			continue
		}
		name := inc.Name
		duid := "uid-deploy-incident-" + name
		rs := name + "-5d8f7c9b8"
		labels := Object{"app": name}
		template := Object{"metadata": Object{"labels": labels}, "spec": Object{"containers": []any{Object{"name": "app", "image": "registry.example/" + name + ":2.0",
			"resources": Object{"limits": Object{"cpu": "4", "memory": "1Gi"}}}}}}
		s.seed(Object{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": Object{"name": name, "namespace": ns, "uid": duid, "generation": 2, "creationTimestamp": ts(2 * time.Hour), "labels": labels},
			"spec": Object{"replicas": 2, "selector": Object{"matchLabels": labels}, "template": template},
			"status": Object{"observedGeneration": 2, "replicas": 0, "unavailableReplicas": 2, "conditions": []any{
				Object{"type": "Available", "status": "False", "reason": "MinimumReplicasUnavailable", "message": "Deployment does not have minimum availability.", "lastTransitionTime": ts(20 * time.Minute)},
				Object{"type": "ReplicaFailure", "status": "True", "reason": "FailedCreate", "message": message, "lastTransitionTime": ts(20 * time.Minute)},
				Object{"type": "Progressing", "status": "True", "reason": "ReplicaSetUpdated", "lastTransitionTime": ts(20 * time.Minute)}}}})
		s.seed(Object{"apiVersion": "apps/v1", "kind": "ReplicaSet", "metadata": Object{"name": rs, "namespace": ns, "uid": "uid-rs-incident-" + name, "creationTimestamp": ts(20 * time.Minute), "labels": labels,
			"ownerReferences": []any{Object{"apiVersion": "apps/v1", "kind": "Deployment", "name": name, "uid": duid, "controller": true}}},
			"spec": Object{"replicas": 2, "selector": Object{"matchLabels": labels}, "template": template}, "status": Object{"replicas": 0}})
		seq++
		s.seed(Object{"apiVersion": "v1", "kind": "Event", "metadata": Object{"name": fmt.Sprintf("%s.%x", rs, 0x2b00000+seq), "namespace": ns, "uid": fmt.Sprintf("uid-event-incident-%d", seq)},
			"involvedObject": Object{"kind": "ReplicaSet", "namespace": ns, "name": rs, "uid": "uid-rs-incident-" + name, "apiVersion": "apps/v1"},
			"type":           "Warning", "reason": "FailedCreate", "message": message, "count": 19,
			"firstTimestamp": ts(20 * time.Minute), "lastTimestamp": ts(90 * time.Second), "source": Object{"component": "replicaset-controller"}})
	}
	s.seed(Object{"apiVersion": "v1", "kind": "LimitRange", "metadata": Object{"name": "container-limits", "namespace": ns, "uid": "uid-lr-incidents"},
		"spec": Object{"limits": []any{Object{"type": "Container", "max": Object{"cpu": "2", "memory": "2Gi"}, "default": Object{"cpu": "500m", "memory": "256Mi"}}}}})

	job := func(name, reason, message string, spec Object, failed int) {
		js := Object{"backoffLimit": 4, "completions": 1, "parallelism": 1, "template": Object{"spec": Object{"restartPolicy": "Never", "containers": []any{Object{"name": "work", "image": "registry.example/report:2.1.0"}}}}}
		for k, v := range spec {
			js[k] = v
		}
		s.seed(Object{"apiVersion": "batch/v1", "kind": "Job", "metadata": Object{"name": name, "namespace": ns, "uid": "uid-job-incident-" + name, "creationTimestamp": ts(2 * time.Hour), "labels": Object{"job-name": name}},
			"spec": js, "status": Object{"failed": failed, "startTime": ts(2 * time.Hour), "conditions": []any{
				Object{"type": "Failed", "status": "True", "reason": reason, "message": message, "lastTransitionTime": ts(80 * time.Minute)}}}})
	}
	job("job-backoff", "BackoffLimitExceeded", "Job has reached the specified backoff limit", nil, 5)
	job("job-deadline", "DeadlineExceeded", "Job was active longer than specified deadline", Object{"activeDeadlineSeconds": 600}, 1)

	// Claims and the pod that mounts them; usage comes from the kubelet summary.
	claim := func(name string, extra Object) {
		meta := Object{"name": name, "namespace": ns, "uid": "uid-pvc-incident-" + name, "creationTimestamp": ts(30 * 24 * time.Hour), "finalizers": []any{"kubernetes.io/pvc-protection"}}
		for k, v := range extra {
			meta[k] = v
		}
		s.seed(Object{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": meta,
			"spec":   Object{"accessModes": []any{"ReadWriteOnce"}, "storageClassName": "standard-rwo", "volumeName": "pvc-" + name, "resources": Object{"requests": Object{"storage": "50Gi"}}},
			"status": Object{"phase": "Bound", "capacity": Object{"storage": "50Gi"}, "accessModes": []any{"ReadWriteOnce"}}})
	}
	claim("data-nearly-full", nil)
	claim("logs-filling", nil)
	claim("old-data", Object{"deletionTimestamp": ts(30 * time.Minute), "deletionGracePeriodSeconds": 0})
	pod(podSpec{name: "db-0", phase: "Running", node: "node-01", age: 20 * 24 * time.Hour, ready: true, container: Object{"started": true, "state": Object{"running": Object{"startedAt": ts(20 * 24 * time.Hour)}}},
		extra: Object{"spec": Object{"volumes": []any{
			Object{"name": "data", "persistentVolumeClaim": Object{"claimName": "data-nearly-full"}},
			Object{"name": "logs", "persistentVolumeClaim": Object{"claimName": "logs-filling"}},
			Object{"name": "old", "persistentVolumeClaim": Object{"claimName": "old-data"}}}}}})

	// Stuck deleting: a pod past its grace period, held by a finalizer; a namespace that cannot finish.
	pod(podSpec{name: "stuck-terminating", phase: "Running", age: 3 * time.Hour, ready: false, container: Object{"started": true, "state": Object{"running": Object{"startedAt": ts(3 * time.Hour)}}},
		extra: Object{"metadata": Object{"deletionTimestamp": ts(40 * time.Minute), "deletionGracePeriodSeconds": 30, "finalizers": []any{"example.com/drain-connections"}}}})
	s.seed(Object{"apiVersion": "v1", "kind": "Namespace", "metadata": Object{"name": "incidents-terminating", "uid": "uid-ns-incidents-terminating", "creationTimestamp": ts(72 * time.Hour),
		"deletionTimestamp": ts(time.Hour), "labels": Object{"kubernetes.io/metadata.name": "incidents-terminating"}},
		"spec": Object{"finalizers": []any{"kubernetes"}},
		"status": Object{"phase": "Terminating", "conditions": []any{
			Object{"type": "NamespaceDeletionDiscoveryFailure", "status": "False", "reason": "ResourcesDiscovered", "message": "All resources successfully discovered", "lastTransitionTime": ts(time.Hour)},
			Object{"type": "NamespaceDeletionContentFailure", "status": "False", "reason": "ContentDeleted", "message": "All content successfully deleted, may be waiting on finalization", "lastTransitionTime": ts(time.Hour)},
			Object{"type": "NamespaceContentRemaining", "status": "True", "reason": "SomeResourcesRemain", "message": "Some resources are remaining: certificates.cert-manager.io has 1 resource instances", "lastTransitionTime": ts(time.Hour)},
			Object{"type": "NamespaceFinalizersRemaining", "status": "True", "reason": "SomeFinalizersRemain", "message": "Some content in the namespace has finalizers remaining: finalizer.cert-manager.io in 1 resource instances", "lastTransitionTime": ts(time.Hour)}}}})

	// CronJobs: missed runs, Forbid with a run that never ends, suspended.
	cron := func(name, schedule string, spec, status Object) {
		cs := Object{"schedule": schedule, "concurrencyPolicy": "Allow", "suspend": false, "jobTemplate": Object{"spec": Object{"template": Object{"spec": Object{"restartPolicy": "OnFailure",
			"containers": []any{Object{"name": name, "image": "registry.example/" + name + ":1.2"}}}}}}}
		for k, v := range spec {
			cs[k] = v
		}
		s.seed(Object{"apiVersion": "batch/v1", "kind": "CronJob", "metadata": Object{"name": name, "namespace": ns, "uid": "uid-cron-incident-" + name, "creationTimestamp": ts(30 * 24 * time.Hour)},
			"spec": cs, "status": status})
	}
	// Hourly at the minute half an hour before seeding, so its last expected run is always well past
	// the five-minute allowance while a test runs (at "0 * * * *" it was not, just after the hour).
	hourly := fmt.Sprintf("%d * * * *", now.Add(-30*time.Minute).UTC().Minute())
	cron("hourly-sync", hourly, Object{"startingDeadlineSeconds": 120}, Object{"lastScheduleTime": ts(5 * time.Hour), "lastSuccessfulTime": ts(5*time.Hour - 3*time.Minute)})
	seq++
	s.seed(Object{"apiVersion": "v1", "kind": "Event", "metadata": Object{"name": fmt.Sprintf("hourly-sync.%x", 0x2c00000+seq), "namespace": ns, "uid": fmt.Sprintf("uid-event-incident-%d", seq)},
		"involvedObject": Object{"kind": "CronJob", "namespace": ns, "name": "hourly-sync", "uid": "uid-cron-incident-hourly-sync", "apiVersion": "batch/v1"},
		"type":           "Warning", "reason": "TooManyMissedTimes", "message": "too many missed start times: 101. Set or decrease .spec.startingDeadlineSeconds or check clock skew", "count": 4,
		"firstTimestamp": ts(4 * time.Hour), "lastTimestamp": ts(10 * time.Minute), "source": Object{"component": "cronjob-controller"}})
	// nightly-etl: Forbid, and yesterday's 02:00 run is still going, so today's 02:00 run was skipped.
	today := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 2, 0, 0, 0, time.UTC)
	if today.After(now) {
		today = today.Add(-24 * time.Hour)
	}
	started := today.Add(-24 * time.Hour)
	since := now.Sub(started)
	cron("nightly-etl", "0 2 * * *", Object{"concurrencyPolicy": "Forbid"}, Object{"lastScheduleTime": ts(since), "lastSuccessfulTime": ts(since + 24*time.Hour - 40*time.Minute),
		"active": []any{Object{"apiVersion": "batch/v1", "kind": "Job", "name": "nightly-etl-29010120", "namespace": ns, "uid": "uid-job-incident-nightly-etl-29010120"}}})
	s.seed(Object{"apiVersion": "batch/v1", "kind": "Job", "metadata": Object{"name": "nightly-etl-29010120", "namespace": ns, "uid": "uid-job-incident-nightly-etl-29010120", "creationTimestamp": ts(since),
		"ownerReferences": []any{Object{"apiVersion": "batch/v1", "kind": "CronJob", "name": "nightly-etl", "uid": "uid-cron-incident-nightly-etl", "controller": true}}},
		"spec":   Object{"backoffLimit": 2, "template": Object{"spec": Object{"restartPolicy": "Never", "containers": []any{Object{"name": "etl", "image": "registry.example/etl:3.4"}}}}},
		"status": Object{"active": 1, "startTime": ts(since)}})
	seq++
	s.seed(Object{"apiVersion": "v1", "kind": "Event", "metadata": Object{"name": fmt.Sprintf("nightly-etl.%x", 0x2c00000+seq), "namespace": ns, "uid": fmt.Sprintf("uid-event-incident-%d", seq)},
		"involvedObject": Object{"kind": "CronJob", "namespace": ns, "name": "nightly-etl", "uid": "uid-cron-incident-nightly-etl", "apiVersion": "batch/v1"},
		"type":           "Normal", "reason": "JobAlreadyActive", "message": "Not starting job because prior execution is running and concurrency policy is Forbid", "count": 1,
		"firstTimestamp": ts(now.Sub(today)), "lastTimestamp": ts(now.Sub(today)), "source": Object{"component": "cronjob-controller"}})
	cron("paused-report", "30 6 * * 1-5", Object{"suspend": true}, Object{"lastScheduleTime": ts(6 * 24 * time.Hour)})

	// Quotas: one used up (it refuses quota-refused's pods), one nearly.
	s.seed(Object{"apiVersion": "v1", "kind": "ResourceQuota", "metadata": Object{"name": "compute-quota", "namespace": ns, "uid": "uid-quota-compute"},
		"spec":   Object{"hard": Object{"limits.memory": "4Gi", "limits.cpu": "8", "requests.cpu": "4"}},
		"status": Object{"hard": Object{"limits.memory": "4Gi", "limits.cpu": "8", "requests.cpu": "4"}, "used": Object{"limits.memory": "4Gi", "limits.cpu": "3500m", "requests.cpu": "1200m"}}})
	s.seed(Object{"apiVersion": "v1", "kind": "ResourceQuota", "metadata": Object{"name": "pods-quota", "namespace": ns, "uid": "uid-quota-pods"},
		"spec": Object{"hard": Object{"pods": "20"}}, "status": Object{"hard": Object{"pods": "20"}, "used": Object{"pods": "19"}}})

	// Certificates: real self-signed ones, so the expiry can be read from tls.crt.
	for _, c := range []struct {
		name  string
		after time.Duration
	}{{"tls-expiring", 10 * 24 * time.Hour}, {"tls-expired", -2 * 24 * time.Hour}} {
		crt, key := selfSigned(c.name+".incidents.example", now.Add(-80*24*time.Hour), now.Add(c.after))
		s.seed(Object{"apiVersion": "v1", "kind": "Secret", "type": "kubernetes.io/tls", "metadata": Object{"name": c.name, "namespace": ns, "uid": "uid-secret-incident-" + c.name, "creationTimestamp": ts(80 * 24 * time.Hour)},
			"data": Object{"tls.crt": base64.StdEncoding.EncodeToString(crt), "tls.key": base64.StdEncoding.EncodeToString(key)}})
	}

	// A certificate whose names are markup: whatever shows them must treat them as text.
	hostile := `<img src=x onerror=alert(1)>`
	crt, key := selfSignedNames(hostile, []string{`"><script>alert(2)</script>`, "ok.incidents.example"}, now.Add(-time.Hour), now.Add(5*24*time.Hour))
	s.seed(Object{"apiVersion": "v1", "kind": "Secret", "type": "kubernetes.io/tls", "metadata": Object{"name": "tls-hostile-names", "namespace": ns, "uid": "uid-secret-incident-tls-hostile-names", "creationTimestamp": ts(time.Hour)},
		"data": Object{"tls.crt": base64.StdEncoding.EncodeToString(crt), "tls.key": base64.StdEncoding.EncodeToString(key)}})

	// A node that stopped reporting.
	s.seed(Object{"apiVersion": "v1", "kind": "Node", "metadata": Object{"name": "node-down", "uid": "uid-node-down", "creationTimestamp": ts(60 * 24 * time.Hour),
		"labels": Object{"kubernetes.io/hostname": "node-down", "kubernetes.io/os": "linux", "topology.kubernetes.io/zone": "zone-b", "node.kubernetes.io/instance-type": "e2-standard-4"}},
		"spec": Object{"taints": []any{Object{"key": "node.kubernetes.io/unreachable", "effect": "NoSchedule", "timeAdded": ts(25 * time.Minute)}, Object{"key": "node.kubernetes.io/unreachable", "effect": "NoExecute", "timeAdded": ts(24 * time.Minute)}}},
		"status": Object{"capacity": Object{"cpu": "4", "memory": "16374584Ki", "pods": "110"}, "allocatable": Object{"cpu": "3920m", "memory": "13409592Ki", "pods": "110"},
			"conditions": []any{Object{"type": "Ready", "status": "Unknown", "reason": "NodeStatusUnknown", "message": "Kubelet stopped posting node status.", "lastHeartbeatTime": ts(25 * time.Minute), "lastTransitionTime": ts(24 * time.Minute)}},
			"addresses":  []any{Object{"type": "InternalIP", "address": "10.0.0.40"}},
			"nodeInfo":   Object{"kubeletVersion": "v1.33.5", "osImage": "Container-Optimized OS from Google", "containerRuntimeVersion": "containerd://2.0.6"}}})

	seedSecondWave(s, now)
	seedSecrets(s, now)
	seedRollout(s, now)

	s.mu.Lock()
	s.summaries = map[string]Object{"node-01": kubeletSummary("node-01", now, []volumeUsage{
		{"data-nearly-full", "db-0", 50 << 30, 48 << 30, 3_276_800, 1_100_000},
		{"logs-filling", "db-0", 50 << 30, 44 << 30, 3_276_800, 2_990_000},
		{"old-data", "db-0", 50 << 30, 5 << 30, 3_276_800, 40_000},
	})}
	s.mu.Unlock()
}

type volumeUsage struct {
	claim, pod         string
	capacity, used     int64
	inodes, inodesUsed int64
}

func kubeletSummary(node string, now time.Time, volumes []volumeUsage) Object {
	var vols []any
	for _, v := range volumes {
		vols = append(vols, Object{"time": now.UTC().Format(time.RFC3339), "name": strings.SplitN(v.claim, "-", 2)[0],
			"capacityBytes": v.capacity, "usedBytes": v.used, "availableBytes": v.capacity - v.used,
			"inodes": v.inodes, "inodesUsed": v.inodesUsed, "inodesFree": v.inodes - v.inodesUsed,
			"pvcRef": Object{"name": v.claim, "namespace": IncidentsNamespace}})
	}
	return Object{"node": Object{"nodeName": node, "cpu": Object{"time": now.UTC().Format(time.RFC3339), "usageNanoCores": 1_200_000_000}, "memory": Object{"time": now.UTC().Format(time.RFC3339), "workingSetBytes": 6 << 30}},
		"pods": []any{Object{"podRef": Object{"name": volumes[0].pod, "namespace": IncidentsNamespace, "uid": "uid-pod-incident-" + volumes[0].pod},
			"cpu": Object{"usageNanoCores": 250_000_000}, "memory": Object{"workingSetBytes": 900 << 20}, "volume": vols}}}
}

var summaryRE = regexp.MustCompile(`^/api/v1/nodes/([^/]+)/proxy/stats/summary$`)

// serveSummary answers the kubelet summary through the node proxy. only_cpu_and_memory=true leaves
// out the volumes, as the kubelet does. Nodes without seeded volumes report CPU and memory only.
func (s *Server) serveSummary(w http.ResponseWriter, r *http.Request, node string) {
	s.mu.Lock()
	summary, ok := s.summaries[node]
	_, exists := s.store["Node//"+node]
	s.mu.Unlock()
	if !exists {
		send(w, 404, status(404, "NotFound", fmt.Sprintf("nodes %q not found", node)))
		return
	}
	if !ok {
		summary = Object{"node": Object{"nodeName": node, "cpu": Object{"usageNanoCores": 900_000_000}, "memory": Object{"workingSetBytes": 5 << 30}}, "pods": []any{}}
	}
	if r.URL.Query().Get("only_cpu_and_memory") == "true" {
		trimmed := Object{"node": summary["node"]}
		var pods []any
		for _, p := range summary["pods"].([]any) {
			pm := p.(Object)
			pods = append(pods, Object{"podRef": pm["podRef"], "cpu": pm["cpu"], "memory": pm["memory"]})
		}
		if pods == nil {
			pods = []any{}
		}
		trimmed["pods"] = pods
		summary = trimmed
	}
	send(w, 200, summary)
}

// selfSigned makes a real ECDSA certificate and key in PEM, valid between the two times.
func selfSigned(host string, notBefore, notAfter time.Time) (crt, key []byte) {
	return selfSignedNames(host, []string{host, "www." + host}, notBefore, notAfter)
}

func selfSignedNames(cn string, names []string, notBefore, notAfter time.Time) (crt, key []byte) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: cn, Organization: []string{"Rubban fake cluster"}},
		DNSNames: names, NotBefore: notBefore, NotAfter: notAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		panic(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(priv)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}
