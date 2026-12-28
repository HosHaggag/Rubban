package livetest

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strconv"
	"time"
)

// ReplicaSetHash is the pod-template-hash of every generated Deployment's ReplicaSet: it ends the
// ReplicaSet's name and labels its pods, as in a real cluster.
const ReplicaSetHash = "7c66c444db"

// Pod builds a realistic pod for load tests: labels, an owner, two containers with requests and
// limits, container statuses, conditions, a node and an IP. i selects deterministic variety: one in
// twelve pods has restarts, one in forty is in CrashLoopBackOff, one in sixty is Pending.
func Pod(namespace, name string, i int) Object {
	app := fmt.Sprintf("app-%d", i%37)
	restarts := 0
	if i%12 == 0 {
		restarts = i % 7
	}
	phase := "Running"
	ready := true
	state := Object{"running": Object{"startedAt": "2026-11-01T08:00:00Z"}}
	if i%40 == 0 {
		ready = false
		state = Object{"waiting": Object{"reason": "CrashLoopBackOff", "message": "back-off 5m0s restarting failed container"}}
	} else if i%60 == 0 {
		phase, ready = "Pending", false
		state = Object{"waiting": Object{"reason": "ContainerCreating"}}
	}
	tiers := []string{"web", "worker", "api"}
	container := func(cname, image, cpu, mem string) Object {
		return Object{"name": cname, "image": image, "imagePullPolicy": "IfNotPresent",
			"ports":        []any{Object{"containerPort": 8080, "protocol": "TCP"}},
			"resources":    Object{"requests": Object{"cpu": cpu, "memory": mem}, "limits": Object{"cpu": "500m", "memory": "512Mi"}},
			"env":          []any{Object{"name": "APP", "value": app}, Object{"name": "POD_NAME", "valueFrom": Object{"fieldRef": Object{"fieldPath": "metadata.name"}}}},
			"volumeMounts": []any{Object{"name": "config", "mountPath": "/etc/app"}}}
	}
	status := func(cname string) Object {
		return Object{"name": cname, "ready": ready, "restartCount": restarts, "image": "registry.example/" + cname + ":1.4." + strconv.Itoa(i%9),
			"imageID": "registry.example/" + cname + "@sha256:" + fmt.Sprintf("%064x", i), "started": ready, "state": state,
			"lastState": Object{}}
	}
	return Object{
		"kind": "Pod",
		"metadata": Object{
			"name": name, "namespace": namespace,
			"labels":            Object{"app": app, "app.kubernetes.io/name": app, "app.kubernetes.io/instance": app + "-" + namespace, "pod-template-hash": ReplicaSetHash, "tier": tiers[i%3]},
			"annotations":       Object{"kubectl.kubernetes.io/restartedAt": "2026-10-26T09:44:40+03:00", "prometheus.io/scrape": "true"},
			"ownerReferences":   []any{Object{"apiVersion": "apps/v1", "kind": "ReplicaSet", "name": app + "-" + ReplicaSetHash, "uid": fmt.Sprintf("rs-%s-%s", namespace, app), "controller": true, "blockOwnerDeletion": true}},
			"creationTimestamp": "2026-11-01T08:00:00Z",
		},
		"spec": Object{
			"nodeName":           fmt.Sprintf("node-%02d", i%8),
			"serviceAccountName": app,
			"restartPolicy":      "Always",
			"containers":         []any{container(app, "registry.example/"+app+":1.4."+strconv.Itoa(i%9), "100m", "128Mi"), container("istio-proxy", "docker.io/istio/proxyv2:1.26.0", "100m", "128Mi")},
			"initContainers":     []any{container("istio-init", "docker.io/istio/proxyv2:1.26.0", "10m", "40Mi")},
			"volumes":            []any{Object{"name": "config", "configMap": Object{"name": app + "-config"}}},
			"tolerations":        []any{Object{"key": "node.kubernetes.io/not-ready", "operator": "Exists", "effect": "NoExecute", "tolerationSeconds": 300}},
		},
		"status": Object{
			"phase": phase, "qosClass": "Burstable", "podIP": fmt.Sprintf("172.16.%d.%d", (i/250)%16, i%250+1), "hostIP": fmt.Sprintf("10.0.0.%d", i%8+10),
			"startTime":             "2026-11-01T08:00:00Z",
			"conditions":            []any{Object{"type": "Initialized", "status": "True"}, Object{"type": "Ready", "status": condStatus(ready)}, Object{"type": "ContainersReady", "status": condStatus(ready)}, Object{"type": "PodScheduled", "status": "True"}},
			"containerStatuses":     []any{status(app), status("istio-proxy")},
			"initContainerStatuses": []any{Object{"name": "istio-init", "ready": true, "restartCount": 0, "state": Object{"terminated": Object{"exitCode": 0, "reason": "Completed"}}}},
		},
	}
}

// SeedPods stores n pods spread over the given number of namespaces (ns-00, ns-01, …) without
// replaying them as watch history, so a watch that starts afterwards begins with a bookmark only.
func SeedPods(s *Server, n, namespaces int) {
	if namespaces < 1 {
		namespaces = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := 0; i < n; i++ {
		ns := fmt.Sprintf("ns-%02d", i%namespaces)
		pod := Pod(ns, fmt.Sprintf("app-%d-%s-%05d", i%37, ReplicaSetHash, i), i)
		s.rv++
		meta := pod["metadata"].(Object)
		meta["uid"] = fmt.Sprintf("uid-pod-%s-%05d", ns, i)
		meta["resourceVersion"] = strconv.Itoa(s.rv)
		meta["managedFields"] = []any{Object{"manager": "kubelet", "operation": "Update", "apiVersion": "v1", "time": "2026-11-01T08:00:00Z", "fieldsType": "FieldsV1", "fieldsV1": Object{"f:status": Object{"f:phase": Object{}}}}}
		pod["apiVersion"] = "v1"
		s.store[keyOf(pod)] = pod
	}
}

// Modified returns a copy of a stored pod with one change (a restart counted or readiness flipped),
// the shape of a real MODIFIED event. Put it with "MODIFIED" to deliver it.
func Modified(pod Object, flipReady bool) Object {
	next := copyObject(pod)
	st, _ := next["status"].(Object)
	statuses, _ := st["containerStatuses"].([]any)
	if len(statuses) == 0 {
		return next
	}
	first := copyObject(statuses[0].(Object))
	if flipReady {
		first["ready"] = !boolOf(first["ready"])
	} else {
		first["restartCount"] = intOf(first["restartCount"]) + 1
	}
	rest := append([]any{first}, statuses[1:]...)
	next["status"] = withKey(st, "containerStatuses", rest)
	return next
}

// Churn modifies random stored objects of a kind at the given rate (events per second) until ctx
// ends; each change is a fresh resourceVersion delivered to open watches.
func Churn(ctx context.Context, s *Server, kind string, perSecond int) {
	if perSecond <= 0 {
		return
	}
	ticker := time.NewTicker(time.Second / time.Duration(perSecond))
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		s.mu.Lock()
		var pick Object
		n := 0
		for _, o := range s.store {
			if o["kind"] != kind {
				continue
			}
			meta, _ := o["metadata"].(Object)
			if ns, _ := meta["namespace"].(string); ns == IncidentsNamespace || s.still[ns] {
				continue // the incidents keep the exact state they show
			}
			n++
			if rand.IntN(n) == 0 { // #nosec G404 -- test load, not a secret
				pick = o
			}
		}
		s.mu.Unlock()
		if pick == nil {
			continue
		}
		s.Put("MODIFIED", Modified(pick, rand.IntN(2) == 0)) // #nosec G404
	}
}

// keepStill makes Churn leave a namespace alone: what is seeded there keeps the state it shows.
func (s *Server) keepStill(namespace string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.still == nil {
		s.still = map[string]bool{}
	}
	s.still[namespace] = true
}

func copyObject(o Object) Object {
	out := make(Object, len(o))
	for k, v := range o {
		out[k] = v
	}
	return out
}

func withKey(o Object, key string, v any) Object { c := copyObject(o); c[key] = v; return c }

func intOf(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case float64:
		return int(t)
	}
	return 0
}

func boolOf(v any) bool { b, _ := v.(bool); return b }
