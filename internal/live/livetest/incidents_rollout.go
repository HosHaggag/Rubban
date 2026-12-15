package livetest

import (
	"fmt"
	"time"
)

// RolloutWorkload is a Deployment in the incidents namespace whose newest rollout broke it while an
// old warning series was still going: its revision 1 pods have failed a readiness probe now and then
// for three days (one Event series, last seen 12 minutes ago), revision 2 was rolled out 10 minutes
// ago, and its new pod has crash-looped since 8 minutes ago while the old pod keeps serving. The
// Timeline must mark the rollout "likely related" to the crash loop, however old the warning series
// is (T-032).
const RolloutWorkload = "checkout"

const (
	rolloutOldHash = "6b7f9d8c5"
	rolloutNewHash = "7c9d4f6b8"
	rolloutOldPod  = RolloutWorkload + "-" + rolloutOldHash + "-q4w2x"
	rolloutNewPod  = RolloutWorkload + "-" + rolloutNewHash + "-m8z3k"
)

func init() {
	Incidents = append(Incidents, Incident{rolloutNewPod, "pods", "Crash loop", true, "Crash loop", "Deployment checkout rolled out 10 minutes ago and its new pod crash-loops, while a readiness warning series on its old pod has run for 3 days (Timeline: the rollout is likely related)"})
}

func seedRollout(s *Server, now time.Time) {
	ts := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339) }
	ns, name := IncidentsNamespace, RolloutWorkload
	labels := Object{"app": name}
	container := func(version string) Object {
		return Object{"name": name, "image": "registry.example/checkout:" + version, "imagePullPolicy": "IfNotPresent",
			"ports":          []any{Object{"name": "http", "containerPort": 8080, "protocol": "TCP"}},
			"readinessProbe": Object{"httpGet": Object{"path": "/ready", "port": "http"}, "periodSeconds": 10, "failureThreshold": 3},
			"resources":      Object{"requests": Object{"cpu": "100m", "memory": "128Mi"}, "limits": Object{"memory": "256Mi"}}}
	}
	template := func(hash, version string) Object {
		return Object{"metadata": Object{"labels": Object{"app": name, "pod-template-hash": hash}}, "spec": Object{"containers": []any{container(version)}}}
	}
	deployUID := "uid-deploy-incident-" + name
	s.seed(Object{"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": Object{"name": name, "namespace": ns, "uid": deployUID, "generation": 2, "creationTimestamp": ts(30 * 24 * time.Hour), "labels": labels,
			"annotations": Object{"deployment.kubernetes.io/revision": "2"}},
		"spec": Object{"replicas": 2, "selector": Object{"matchLabels": labels},
			"strategy": Object{"type": "RollingUpdate", "rollingUpdate": Object{"maxUnavailable": 1, "maxSurge": 0}},
			"template": Object{"metadata": Object{"labels": labels}, "spec": Object{"containers": []any{container("2.5.0")}}}},
		"status": Object{"observedGeneration": 2, "replicas": 2, "updatedReplicas": 1, "readyReplicas": 1, "availableReplicas": 1, "unavailableReplicas": 1, "conditions": []any{
			Object{"type": "Available", "status": "True", "reason": "MinimumReplicasAvailable", "message": "Deployment has minimum availability.", "lastUpdateTime": ts(30 * 24 * time.Hour), "lastTransitionTime": ts(30 * 24 * time.Hour)},
			Object{"type": "Progressing", "status": "True", "reason": "ReplicaSetUpdated", "message": fmt.Sprintf("ReplicaSet \"%s-%s\" is progressing.", name, rolloutNewHash), "lastUpdateTime": ts(time.Minute), "lastTransitionTime": ts(10 * time.Minute)}}}})
	rs := func(hash, revision, version string, age time.Duration, replicas, ready int) {
		s.seed(Object{"apiVersion": "apps/v1", "kind": "ReplicaSet",
			"metadata": Object{"name": name + "-" + hash, "namespace": ns, "uid": "uid-rs-incident-" + name + "-" + hash, "creationTimestamp": ts(age),
				"labels": Object{"app": name, "pod-template-hash": hash}, "annotations": Object{"deployment.kubernetes.io/revision": revision, "deployment.kubernetes.io/desired-replicas": "2"},
				"ownerReferences": []any{Object{"apiVersion": "apps/v1", "kind": "Deployment", "name": name, "uid": deployUID, "controller": true, "blockOwnerDeletion": true}}},
			"spec":   Object{"replicas": replicas, "selector": Object{"matchLabels": Object{"app": name, "pod-template-hash": hash}}, "template": template(hash, version)},
			"status": Object{"replicas": replicas, "readyReplicas": ready, "availableReplicas": ready, "fullyLabeledReplicas": replicas, "observedGeneration": 1}})
	}
	rs(rolloutOldHash, "1", "2.4.0", 30*24*time.Hour, 1, 1)
	rs(rolloutNewHash, "2", "2.5.0", 10*time.Minute, 1, 0)
	pod := func(podName, hash, version string, age time.Duration, status Object, ready bool) {
		uid := "uid-pod-incident-" + podName
		readyStatus := condStatus(ready)
		s.seed(Object{"apiVersion": "v1", "kind": "Pod",
			"metadata": Object{"name": podName, "namespace": ns, "uid": uid, "creationTimestamp": ts(age),
				"labels":          Object{"app": name, "pod-template-hash": hash, "scenario": "incidents"},
				"ownerReferences": []any{Object{"apiVersion": "apps/v1", "kind": "ReplicaSet", "name": name + "-" + hash, "uid": "uid-rs-incident-" + name + "-" + hash, "controller": true, "blockOwnerDeletion": true}}},
			"spec": Object{"nodeName": "node-03", "restartPolicy": "Always", "serviceAccountName": "default", "containers": []any{container(version)}},
			"status": Object{"phase": "Running", "podIP": "172.16.98." + fmt.Sprint(len(podName)), "hostIP": "10.0.0.13", "qosClass": "Burstable", "startTime": ts(age),
				"conditions": []any{Object{"type": "PodScheduled", "status": "True"}, Object{"type": "Initialized", "status": "True"},
					Object{"type": "Ready", "status": readyStatus, "lastTransitionTime": ts(age - time.Minute)}, Object{"type": "ContainersReady", "status": readyStatus, "lastTransitionTime": ts(age - time.Minute)}},
				"containerStatuses": []any{status}}})
	}
	pod(rolloutOldPod, rolloutOldHash, "2.4.0", 30*24*time.Hour, Object{"name": name, "image": "registry.example/checkout:2.4.0", "ready": true, "started": true, "restartCount": 0,
		"state": Object{"running": Object{"startedAt": ts(30 * 24 * time.Hour)}}, "lastState": Object{}}, true)
	newUID := "uid-pod-incident-" + rolloutNewPod
	pod(rolloutNewPod, rolloutNewHash, "2.5.0", 10*time.Minute, Object{"name": name, "image": "registry.example/checkout:2.5.0", "ready": false, "started": false, "restartCount": 6,
		"state":     Object{"waiting": Object{"reason": "CrashLoopBackOff", "message": "back-off 2m40s restarting failed container=" + name + " pod=" + rolloutNewPod + "_" + ns + "(" + newUID + ")"}},
		"lastState": Object{"terminated": Object{"exitCode": 1, "reason": "Error", "startedAt": ts(150 * time.Second), "finishedAt": ts(140 * time.Second), "message": "panic: config key payments.endpoint is required (renamed from payment.url in 2.5.0)"}}}, false)
	seq := 0
	event := func(kind, object, uid, typ, reason, message, component string, first, last time.Duration, count int) {
		seq++
		s.seed(Object{"apiVersion": "v1", "kind": "Event",
			"metadata":       Object{"name": fmt.Sprintf("%s.%x", object, 0x5a00000+seq), "namespace": ns, "uid": fmt.Sprintf("uid-event-incident-rollout-%d", seq), "creationTimestamp": ts(first)},
			"involvedObject": Object{"kind": kind, "namespace": ns, "name": object, "uid": uid, "apiVersion": "v1"},
			"type":           typ, "reason": reason, "message": message, "count": count,
			"firstTimestamp": ts(first), "lastTimestamp": ts(last), "source": Object{"component": component}, "reportingComponent": component})
	}
	// The old warning series: a readiness probe that has failed now and then for three days.
	event("Pod", rolloutOldPod, "uid-pod-incident-"+rolloutOldPod, "Warning", "Unhealthy", "Readiness probe failed: HTTP probe failed with statuscode: 503", "kubelet", 72*time.Hour, 12*time.Minute, 40)
	// The rollout, and the crash loop of its new pod.
	event("Deployment", name, deployUID, "Normal", "ScalingReplicaSet", fmt.Sprintf("Scaled down replica set %s-%s from 2 to 1", name, rolloutOldHash), "deployment-controller", 10*time.Minute, 10*time.Minute, 1)
	event("Deployment", name, deployUID, "Normal", "ScalingReplicaSet", fmt.Sprintf("Scaled up replica set %s-%s from 0 to 1", name, rolloutNewHash), "deployment-controller", 10*time.Minute, 10*time.Minute, 1)
	event("Pod", rolloutNewPod, newUID, "Normal", "Pulled", `Container image "registry.example/checkout:2.5.0" already present on machine`, "kubelet", 9*time.Minute, 150*time.Second, 7)
	event("Pod", rolloutNewPod, newUID, "Warning", "BackOff", "Back-off restarting failed container "+name+" in pod "+rolloutNewPod+"_"+ns+"("+newUID+")", "kubelet", 8*time.Minute, time.Minute, 6)
}
