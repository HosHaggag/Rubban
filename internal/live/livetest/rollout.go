package livetest

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// rolloutStep is how long the fake Deployment controller takes per replaced pod (nanoseconds).
var rolloutStep atomic.Int64

func init() { rolloutStep.Store(int64(700 * time.Millisecond)) }

// SetRolloutStep changes how long the fake Deployment controller takes per replaced pod and returns
// the previous value.
func SetRolloutStep(d time.Duration) time.Duration { return time.Duration(rolloutStep.Swap(int64(d))) }

// rolloutMu keeps one rollout per Deployment at a time; a template change during a rollout starts a
// new one that takes over (the running one notices and stops).
var rolloutMu sync.Mutex

// rollOut acts like the Deployment controller after a write to a Deployment: when the pod template
// matches no ReplicaSet of the newest revision, the matching ReplicaSet (an older revision, for a
// rollback) or a new one becomes the newest revision, and the old pods are replaced one by one by
// ready pods of the new template. Restart, Roll back (kubectl rollout undo), Apply and image changes
// therefore progress on the fake cluster as on a real one; a scale or a label change does nothing.
func (s *Server) rollOut(namespace, name string) {
	rolloutMu.Lock()
	s.mu.Lock()
	d := deepCopy(s.store["Deployment/"+namespace+"/"+name])
	var sets []Object
	for _, o := range s.store {
		if o["kind"] == "ReplicaSet" && ownedBy(o, "Deployment", name) && nsOf(o) == namespace {
			sets = append(sets, deepCopy(o))
		}
	}
	s.mu.Unlock()
	if d == nil {
		rolloutMu.Unlock()
		return
	}
	spec, _ := d["spec"].(Object)
	template, _ := spec["template"].(Object)
	if template == nil {
		rolloutMu.Unlock()
		return
	}
	newest, maxRev := Object(nil), 0
	var match Object
	for _, rs := range sets {
		rev := revisionOf(rs)
		if rev > maxRev {
			newest, maxRev = rs, rev
		}
		if sameTemplate(field(rs, "spec")["template"], template) {
			match = rs
		}
	}
	if match != nil && newest != nil && fmt.Sprint(match["metadata"].(Object)["name"]) == fmt.Sprint(newest["metadata"].(Object)["name"]) {
		rolloutMu.Unlock()
		return
	}
	hash := templateHash(template)
	revision := strconv.Itoa(maxRev + 1)
	replicas := intOr(spec["replicas"], 1)
	if match == nil {
		labels := Object{}
		for k, v := range labelsOf(template) {
			labels[k] = v
		}
		labels["pod-template-hash"] = hash
		tmpl := deepCopy(template)
		tmpl["metadata"] = mergeObject(tmpl["metadata"], Object{"labels": labels})
		sel, _ := spec["selector"].(Object)
		selector := deepCopy(sel)
		if selector == nil {
			selector = Object{}
		}
		if ml, ok := selector["matchLabels"].(Object); ok {
			ml["pod-template-hash"] = hash
		}
		match = Object{"apiVersion": "apps/v1", "kind": "ReplicaSet",
			"metadata": Object{"name": name + "-" + hash, "namespace": namespace, "uid": "uid-rs-" + namespace + "-" + name + "-" + hash, "labels": labels,
				"creationTimestamp": time.Now().UTC().Format(time.RFC3339),
				"ownerReferences":   []any{Object{"apiVersion": "apps/v1", "kind": "Deployment", "name": name, "uid": d["metadata"].(Object)["uid"], "controller": true}}},
			"spec": Object{"selector": selector, "template": tmpl}}
	}
	targetName := fmt.Sprint(match["metadata"].(Object)["name"])
	targetHash := fmt.Sprint(labelsOf(field(field(match, "spec"), "template"))["pod-template-hash"])
	meta := match["metadata"].(Object)
	meta["annotations"] = mergeObject(meta["annotations"], Object{"deployment.kubernetes.io/revision": revision})
	if match["spec"] == nil {
		match["spec"] = Object{}
	}
	match["spec"].(Object)["replicas"] = 0
	match["status"] = Object{"replicas": 0, "readyReplicas": 0, "availableReplicas": 0}
	s.Put("MODIFIED", match)

	dm := d["metadata"].(Object)
	dm["annotations"] = mergeObject(dm["annotations"], Object{"deployment.kubernetes.io/revision": revision})
	generation := intOr(dm["generation"], 1)
	status := mergeObject(d["status"], Object{"observedGeneration": generation, "updatedReplicas": 0,
		"conditions": []any{
			Object{"type": "Available", "status": "True", "reason": "MinimumReplicasAvailable", "message": "Deployment has minimum availability.", "lastTransitionTime": time.Now().UTC().Format(time.RFC3339)},
			Object{"type": "Progressing", "status": "True", "reason": "ReplicaSetUpdated", "message": fmt.Sprintf("ReplicaSet %q is progressing.", targetName), "lastUpdateTime": time.Now().UTC().Format(time.RFC3339), "lastTransitionTime": time.Now().UTC().Format(time.RFC3339)},
		}})
	d["status"] = status
	s.Put("MODIFIED", d)
	go func() {
		defer rolloutMu.Unlock()
		s.replacePods(namespace, name, targetName, targetHash, template, replicas)
	}()
}

// replacePods brings the target ReplicaSet up to replicas ready pods, one at a time, deleting one
// old pod for each new one, then scales every other ReplicaSet of the Deployment to zero.
func (s *Server) replacePods(namespace, name, target, hash string, template Object, replicas int) {
	podsOf := func(own bool) []Object {
		s.mu.Lock()
		defer s.mu.Unlock()
		var out []Object
		for _, o := range s.store {
			if o["kind"] != "Pod" || nsOf(o) != namespace {
				continue
			}
			owner := controllerOf(o)
			if owner == "" || !strings.HasPrefix(owner, name+"-") || !s.ownedSet(namespace, owner, name) {
				continue
			}
			if (owner == target) == own {
				out = append(out, deepCopy(o))
			}
		}
		sort.Slice(out, func(i, j int) bool { return nameOf(out[i]) < nameOf(out[j]) })
		return out
	}
	old := podsOf(false)
	node := "node-01"
	if len(old) > 0 {
		if n, ok := old[0]["spec"].(Object)["nodeName"].(string); ok && n != "" {
			node = n
		}
	}
	for i := len(podsOf(true)); i < replicas; i++ {
		time.Sleep(time.Duration(rolloutStep.Load()))
		if !s.stillTemplate(namespace, name, template) {
			return
		}
		s.Put("ADDED", newPod(namespace, target, hash, template, node, i))
		if len(old) > 0 {
			s.Put("DELETED", old[0])
			old = old[1:]
		}
		s.setRolloutStatus(namespace, name, target, i+1, replicas, false)
	}
	time.Sleep(time.Duration(rolloutStep.Load()))
	if !s.stillTemplate(namespace, name, template) {
		return
	}
	for _, p := range old {
		s.Put("DELETED", p)
	}
	s.setRolloutStatus(namespace, name, target, replicas, replicas, true)
}

func (s *Server) stillTemplate(namespace, name string, template Object) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.store["Deployment/"+namespace+"/"+name]
	if d == nil {
		return false
	}
	t := field(d, "spec")["template"]
	return sameTemplate(t, template)
}

func (s *Server) ownedSet(namespace, rs, deployment string) bool {
	o := s.store["ReplicaSet/"+namespace+"/"+rs]
	return o != nil && ownedBy(o, "Deployment", deployment)
}

// setRolloutStatus writes the ReplicaSets' and the Deployment's status after a step.
func (s *Server) setRolloutStatus(namespace, name, target string, updated, replicas int, done bool) {
	s.mu.Lock()
	var sets []Object
	for _, o := range s.store {
		if o["kind"] == "ReplicaSet" && nsOf(o) == namespace && ownedBy(o, "Deployment", name) {
			sets = append(sets, deepCopy(o))
		}
	}
	d := deepCopy(s.store["Deployment/"+namespace+"/"+name])
	s.mu.Unlock()
	oldLeft := 0
	if !done {
		oldLeft = replicas - updated
	}
	for _, rs := range sets {
		n := 0
		if nameOf(rs) == target {
			n = updated
		} else if oldLeft > 0 {
			n, oldLeft = oldLeft, 0
		}
		rs["spec"] = mergeObject(rs["spec"], Object{"replicas": n})
		rs["status"] = Object{"replicas": n, "readyReplicas": n, "availableReplicas": n, "fullyLabeledReplicas": n, "observedGeneration": 1}
		s.Put("MODIFIED", rs)
	}
	if d == nil {
		return
	}
	total := updated + (replicas - updated)
	if done {
		total = replicas
	}
	st := mergeObject(d["status"], Object{"replicas": total, "updatedReplicas": updated, "readyReplicas": total, "availableReplicas": total, "unavailableReplicas": 0})
	if done {
		now := time.Now().UTC().Format(time.RFC3339)
		st["conditions"] = []any{
			Object{"type": "Available", "status": "True", "reason": "MinimumReplicasAvailable", "message": "Deployment has minimum availability.", "lastTransitionTime": now},
			Object{"type": "Progressing", "status": "True", "reason": "NewReplicaSetAvailable", "message": fmt.Sprintf("ReplicaSet %q has successfully progressed.", target), "lastUpdateTime": now, "lastTransitionTime": now},
		}
	}
	d["status"] = st
	s.Put("MODIFIED", d)
}

func newPod(namespace, rs, hash string, template Object, node string, i int) Object {
	now := time.Now().UTC().Format(time.RFC3339)
	suffix := fmt.Sprintf("%05x", (fnvOf(rs)+uint32(i)*7919+uint32(time.Now().UnixNano()))&0xfffff)
	name := rs + "-" + suffix
	labels := Object{}
	for k, v := range labelsOf(template) {
		labels[k] = v
	}
	labels["pod-template-hash"] = hash
	spec := deepCopy(field(template, "spec"))
	if spec == nil {
		spec = Object{}
	}
	spec["nodeName"] = node
	var statuses []any
	for _, c := range listOf(spec["containers"]) {
		cn := fmt.Sprint(c.(Object)["name"])
		statuses = append(statuses, Object{"name": cn, "image": c.(Object)["image"], "ready": true, "started": true, "restartCount": 0, "state": Object{"running": Object{"startedAt": now}}})
	}
	return Object{"apiVersion": "v1", "kind": "Pod",
		"metadata": Object{"name": name, "namespace": namespace, "uid": "uid-pod-" + namespace + "-" + name, "labels": labels, "creationTimestamp": now,
			"ownerReferences": []any{Object{"apiVersion": "apps/v1", "kind": "ReplicaSet", "name": rs, "uid": "uid-rs-" + rs, "controller": true}}},
		"spec": spec,
		"status": Object{"phase": "Running", "podIP": fmt.Sprintf("172.16.%d.%d", 100+i%50, 2+int(fnvOf(name)%250)), "hostIP": "10.0.0.11", "qosClass": "Burstable", "startTime": now,
			"conditions":        []any{Object{"type": "PodScheduled", "status": "True"}, Object{"type": "Ready", "status": "True", "lastTransitionTime": now}, Object{"type": "ContainersReady", "status": "True"}},
			"containerStatuses": statuses}}
}

// sameTemplate compares two pod templates without the pod-template-hash label the controller adds.
func sameTemplate(a, b any) bool {
	return reflect.DeepEqual(normalTemplate(a), normalTemplate(b))
}

func normalTemplate(t any) any {
	raw, _ := json.Marshal(t)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if meta, ok := out["metadata"].(map[string]any); ok {
		if labels, ok := meta["labels"].(map[string]any); ok {
			delete(labels, "pod-template-hash")
		}
		for k, v := range meta {
			if m, ok := v.(map[string]any); ok && len(m) == 0 {
				delete(meta, k)
			}
		}
	}
	return out
}

// templateHash is a pod-template-hash as the Deployment controller writes it: a 32-bit hash in decimal
// with each digit as one of 4-9, b, c, d and f (rand.SafeEncodeString). The UI knows a Deployment's
// pods, when they are gone, by that part of their names.
func templateHash(t Object) string {
	raw, _ := json.Marshal(normalTemplate(t))
	return strings.Map(func(digit rune) rune { return rune("456789bcdf"[digit-'0']) }, fmt.Sprint(fnvOf(string(raw))))
}

func fnvOf(s string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	return h.Sum32()
}

func revisionOf(o Object) int {
	meta, _ := o["metadata"].(Object)
	ann, _ := meta["annotations"].(Object)
	n, _ := strconv.Atoi(fmt.Sprint(ann["deployment.kubernetes.io/revision"]))
	return n
}

func ownedBy(o Object, kind, name string) bool {
	meta, _ := o["metadata"].(Object)
	for _, r := range listOf(meta["ownerReferences"]) {
		ref, _ := r.(Object)
		if ref["kind"] == kind && ref["name"] == name {
			return true
		}
	}
	return false
}

func controllerOf(o Object) string {
	meta, _ := o["metadata"].(Object)
	for _, r := range listOf(meta["ownerReferences"]) {
		ref, _ := r.(Object)
		if ref["kind"] == "ReplicaSet" {
			return fmt.Sprint(ref["name"])
		}
	}
	return ""
}

func nsOf(o Object) string {
	meta, _ := o["metadata"].(Object)
	ns, _ := meta["namespace"].(string)
	return ns
}

func nameOf(o Object) string {
	meta, _ := o["metadata"].(Object)
	n, _ := meta["name"].(string)
	return n
}

func labelsOf(t Object) Object {
	meta, _ := t["metadata"].(Object)
	labels, _ := meta["labels"].(Object)
	return labels
}

func listOf(v any) []any {
	l, _ := v.([]any)
	return l
}

func intOr(v any, fallback int) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			return int(i)
		}
	}
	return fallback
}

func mergeObject(base any, extra Object) Object {
	out := Object{}
	if b, ok := base.(Object); ok {
		for k, v := range b {
			out[k] = v
		}
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// applyJSONPatch applies an RFC 6902 patch (add, replace, remove, test) to a copy of doc, as kubectl
// rollout undo sends one for a Deployment.
func applyJSONPatch(doc Object, body []byte) (Object, error) {
	var ops []struct {
		Op    string `json:"op"`
		Path  string `json:"path"`
		Value any    `json:"value"`
	}
	if err := json.Unmarshal(body, &ops); err != nil {
		return nil, fmt.Errorf("the body is not a JSON patch: %v", err)
	}
	out := deepCopy(doc)
	for _, op := range ops {
		parts := strings.Split(strings.TrimPrefix(op.Path, "/"), "/")
		for i, p := range parts {
			parts[i] = strings.ReplaceAll(strings.ReplaceAll(p, "~1", "/"), "~0", "~")
		}
		var parent any = out
		for _, p := range parts[:len(parts)-1] {
			switch c := parent.(type) {
			case Object:
				parent = c[p]
			case []any:
				i, err := strconv.Atoi(p)
				if err != nil || i < 0 || i >= len(c) {
					return nil, fmt.Errorf("path %s: no element %s", op.Path, p)
				}
				parent = c[i]
			default:
				return nil, fmt.Errorf("path %s does not exist", op.Path)
			}
		}
		last := parts[len(parts)-1]
		obj, ok := parent.(Object)
		if !ok {
			return nil, fmt.Errorf("path %s: only object members can be patched here", op.Path)
		}
		switch op.Op {
		case "add", "replace":
			obj[last] = op.Value
		case "remove":
			delete(obj, last)
		case "test":
			if !reflect.DeepEqual(obj[last], op.Value) {
				return nil, fmt.Errorf("test failed at %s", op.Path)
			}
		default:
			return nil, fmt.Errorf("unsupported op %q", op.Op)
		}
	}
	return out, nil
}

// field is o[key] as an object, nil when it is missing or not an object.
func field(o Object, key string) Object {
	v, _ := o[key].(Object)
	return v
}
