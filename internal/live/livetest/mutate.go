package livetest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Writes. Before these existed every method was answered like a GET, so a PATCH or DELETE
// "succeeded" without changing anything and `kubectl diff` always reported no change.
//
// Supported, close enough to the API server for kubectl apply, diff, delete and Rubban's YAML
// editor: POST to a collection (create; 409 when it exists), PUT to an object (replace), PATCH to an
// object (merge patch, strategic merge patch with lists of named items merged by name and $-directives
// dropped, and server-side apply), DELETE. dryRun=All answers the result without storing it.
// Writes to the plain server's built-in kinds work too; nothing else in the tests sends them.

const maxBody = 4 << 20

func (s *Server) write(w http.ResponseWriter, r *http.Request, info resourceInfo, namespace, plural, name string) {
	dryRun := r.URL.Query().Get("dryRun") == "All"
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if err != nil {
		send(w, 400, status(400, "BadRequest", "reading the body: "+err.Error()))
		return
	}
	// client-go's typed clients write Secrets and ConfigMaps in protobuf (Helm's release storage
	// does): read those two, answer 415 for anything else, as an API server would for an unknown
	// format. (A DELETE carries DeleteOptions in protobuf; its body is not read.)
	if (r.Method == http.MethodPost || r.Method == http.MethodPut) && strings.HasPrefix(r.Header.Get("Content-Type"), "application/vnd.kubernetes.protobuf") {
		obj, err := decodeProtobuf(body)
		if err != nil {
			send(w, 415, status(415, "UnsupportedMediaType", err.Error()))
			return
		}
		body, _ = json.Marshal(obj)
	}
	key := fmt.Sprintf("%s/%s/%s", info.kind, namespace, name)
	s.mu.Lock()
	current, exists := s.store[key]
	s.mu.Unlock()
	switch r.Method {
	case http.MethodPost:
		if name != "" {
			send(w, 405, status(405, "MethodNotAllowed", "POST goes to the collection"))
			return
		}
		obj, err := decode(body)
		if err != nil {
			send(w, 400, status(400, "BadRequest", err.Error()))
			return
		}
		meta, _ := obj["metadata"].(Object)
		n, _ := meta["name"].(string)
		if n == "" {
			send(w, 422, status(422, "Invalid", fmt.Sprintf("%s.%s \"\" is invalid: metadata.name: Required value", plural, info.group)))
			return
		}
		key = fmt.Sprintf("%s/%s/%s", info.kind, namespace, n)
		s.mu.Lock()
		_, taken := s.store[key]
		s.mu.Unlock()
		if taken {
			send(w, 409, status(409, "AlreadyExists", fmt.Sprintf("%s %q already exists", plural, n)))
			return
		}
		s.finish(w, 201, obj, info, namespace, "ADDED", dryRun)
	case http.MethodPut, http.MethodPatch:
		if name == "" {
			send(w, 405, status(405, "MethodNotAllowed", r.Method+" goes to an object"))
			return
		}
		ctype := r.Header.Get("Content-Type")
		apply := strings.HasPrefix(ctype, "application/apply-patch")
		if !exists && !apply {
			send(w, 404, status(404, "NotFound", fmt.Sprintf("%s %q not found", plural, name)))
			return
		}
		var patch Object
		if strings.HasPrefix(ctype, "application/json-patch+json") && r.Method == http.MethodPatch {
			patch, err = applyJSONPatch(current, body)
		} else {
			patch, err = decode(body)
		}
		if err != nil {
			send(w, 400, status(400, "BadRequest", err.Error()))
			return
		}
		var next Object
		code := 200
		switch {
		case strings.HasPrefix(ctype, "application/json-patch+json"):
			next = patch
		case r.Method == http.MethodPut:
			next = patch
		case !exists: // server-side apply creates
			next, code = patch, 201
		default:
			next = merge(deepCopy(current), patch, strings.HasPrefix(ctype, "application/strategic-merge-patch") || apply).(Object)
		}
		if meta, _ := next["metadata"].(Object); meta == nil || meta["name"] != name {
			send(w, 400, status(400, "BadRequest", "the name in the body does not match the URL"))
			return
		}
		// The API server counts spec changes in metadata.generation, in the same write.
		if exists && current["spec"] != nil && !reflect.DeepEqual(current["spec"], next["spec"]) {
			cm, _ := current["metadata"].(Object)
			next["metadata"].(Object)["generation"] = intOr(cm["generation"], 1) + 1
		}
		typ := "MODIFIED"
		if code == 201 {
			typ = "ADDED"
		}
		s.finish(w, code, next, info, namespace, typ, dryRun)
	case http.MethodDelete:
		if name == "" || !exists {
			send(w, 404, status(404, "NotFound", fmt.Sprintf("%s %q not found", plural, name)))
			return
		}
		if !dryRun {
			s.Put("DELETED", current)
		}
		send(w, 200, current)
	default:
		send(w, 405, status(405, "MethodNotAllowed", r.Method+" is not supported"))
	}
}

// finish fills in what the API server sets and stores (or, for a dry run, only answers) the object.
func (s *Server) finish(w http.ResponseWriter, code int, obj Object, info resourceInfo, namespace, typ string, dryRun bool) {
	obj["kind"] = info.kind
	obj["apiVersion"] = strings.TrimPrefix(strings.TrimPrefix(info.prefix, "/apis/"), "/api/")
	meta, _ := obj["metadata"].(Object)
	if meta == nil {
		meta = Object{}
		obj["metadata"] = meta
	}
	if namespace != "" {
		meta["namespace"] = namespace
	}
	delete(meta, "managedFields")
	if dryRun {
		if meta["uid"] == nil {
			meta["uid"] = "dry-run"
		}
		send(w, code, obj)
		return
	}
	stored := s.Put(typ, obj)
	send(w, code, stored)
	if info.kind == "Deployment" && typ != "DELETED" {
		go s.rollOut(namespace, fmt.Sprint(meta["name"]))
	}
	if info.kind == "Application" && typ != "DELETED" && stored["operation"] != nil {
		go s.completeArgoOperation(namespace, fmt.Sprint(meta["name"]))
	}
}

func status(code int, reason, message string) Object {
	return Object{"kind": "Status", "apiVersion": "v1", "status": "Failure", "code": code, "reason": reason, "message": message}
}

// decode reads JSON or YAML (server-side apply sends YAML) into an Object with JSON-style numbers.
func decode(body []byte) (Object, error) {
	var out Object
	if err := json.Unmarshal(body, &out); err == nil {
		return out, nil
	}
	var y any
	if err := yaml.Unmarshal(body, &y); err != nil {
		return nil, fmt.Errorf("the body is neither JSON nor YAML: %v", err)
	}
	raw, err := json.Marshal(y)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return nil, fmt.Errorf("the body is not an object")
	}
	return out, nil
}

func deepCopy(o Object) Object {
	raw, _ := json.Marshal(o)
	var out Object
	_ = json.Unmarshal(raw, &out)
	return out
}

// merge applies a JSON merge patch (null deletes a key). With strategic, lists whose items all carry
// a name are merged item by item, and strategic-merge directives ($patch, $setElementOrder/…,
// $retainKeys, $deleteFromPrimitiveList/…) are dropped.
func merge(dst, patch any, strategic bool) any {
	pm, ok := patch.(map[string]any)
	if !ok {
		if strategic {
			if merged, ok := mergeNamed(dst, patch); ok {
				return merged
			}
		}
		return patch
	}
	dm, ok := dst.(map[string]any)
	if !ok {
		dm = map[string]any{}
	}
	for k, v := range pm {
		if strategic && strings.HasPrefix(k, "$") {
			continue
		}
		if v == nil {
			delete(dm, k)
			continue
		}
		dm[k] = merge(dm[k], v, strategic)
	}
	return dm
}

func mergeNamed(dst, patch any) (any, bool) {
	dl, ok1 := dst.([]any)
	pl, ok2 := patch.([]any)
	if !ok1 || !ok2 || len(pl) == 0 {
		return nil, false
	}
	nameOf := func(v any) (string, bool) {
		m, ok := v.(map[string]any)
		if !ok {
			return "", false
		}
		n, ok := m["name"].(string)
		return n, ok
	}
	for _, v := range pl {
		if _, ok := nameOf(v); !ok {
			return nil, false
		}
	}
	out := append([]any(nil), dl...)
	for _, v := range pl {
		n, _ := nameOf(v)
		if m, _ := v.(map[string]any); m["$patch"] == "delete" {
			for i, d := range out {
				if dn, _ := nameOf(d); dn == n {
					out = append(out[:i], out[i+1:]...)
					break
				}
			}
			continue
		}
		found := false
		for i, d := range out {
			if dn, _ := nameOf(d); dn == n {
				out[i] = merge(d, v, true)
				found = true
				break
			}
		}
		if !found {
			out = append(out, merge(nil, v, true))
		}
	}
	return out, true
}

// serveOpenAPI answers the OpenAPI v3 index and one small document per group version. The documents
// only declare, per kind, the create, replace and patch operations with the fieldValidation
// parameter: that is what kubectl looks for to validate on the server instead of downloading the
// full schema, which this server does not have.
func (s *Server) serveOpenAPI(w http.ResponseWriter, path string) {
	type kind struct{ plural, kind, group, version string }
	var kinds []kind
	for plural, r := range resources {
		v := strings.TrimPrefix(strings.TrimPrefix(r.prefix, "/apis/"), "/api/")
		version := v[strings.LastIndex(v, "/")+1:]
		kinds = append(kinds, kind{plural, r.kind, r.group, version})
	}
	s.mu.Lock()
	for plural, r := range s.extra {
		if _, builtin := resources[plural]; !builtin {
			kinds = append(kinds, kind{plural, r.kind, r.group, r.version})
		}
	}
	s.mu.Unlock()
	gvPath := func(k kind) string {
		if k.group == "" {
			return "api/" + k.version
		}
		return "apis/" + k.group + "/" + k.version
	}
	if path == "/openapi/v3" {
		paths := Object{}
		for _, k := range kinds {
			paths[gvPath(k)] = Object{"serverRelativeURL": "/openapi/v3/" + gvPath(k) + "?hash=fake"}
		}
		send(w, 200, Object{"paths": paths})
		return
	}
	want := strings.TrimPrefix(path, "/openapi/v3/")
	paths := Object{}
	param := []any{Object{"name": "fieldValidation", "in": "query", "schema": Object{"type": "string"}}}
	for _, k := range kinds {
		if gvPath(k) != want {
			continue
		}
		gvk := Object{"group": k.group, "version": k.version, "kind": k.kind}
		op := func(action string) Object {
			return Object{"x-kubernetes-action": action, "x-kubernetes-group-version-kind": gvk, "parameters": param,
				"responses": Object{"200": Object{"description": "OK"}}}
		}
		base := "/" + want + "/namespaces/{namespace}/" + k.plural
		paths[base] = Object{"post": op("post")}
		paths[base+"/{name}"] = Object{"put": op("put"), "patch": op("patch")}
		cluster := "/" + want + "/" + k.plural
		paths[cluster] = Object{"post": op("post")}
		paths[cluster+"/{name}"] = Object{"put": op("put"), "patch": op("patch")}
	}
	if len(paths) == 0 {
		send(w, 404, status(404, "NotFound", "no such group version"))
		return
	}
	send(w, 200, Object{"openapi": "3.0.0", "info": Object{"title": "Kubernetes (fake)", "version": "v1.34.0"}, "paths": paths})
}

var scaleRE = regexp.MustCompile(`^/apis/apps/v1/namespaces/([^/]+)/(deployments|statefulsets|replicasets)/([^/]+)/scale$`)

// serveScale answers the scale subresource (kubectl scale): GET the Scale, PUT or PATCH its
// spec.replicas, which changes the workload's spec.replicas.
func (s *Server) serveScale(w http.ResponseWriter, r *http.Request, namespace, plural, name string) {
	kind := map[string]string{"deployments": "Deployment", "statefulsets": "StatefulSet", "replicasets": "ReplicaSet"}[plural]
	key := kind + "/" + namespace + "/" + name
	s.mu.Lock()
	obj, ok := s.store[key]
	s.mu.Unlock()
	if !ok {
		send(w, 404, status(404, "NotFound", fmt.Sprintf("%s.apps %q not found", plural, name)))
		return
	}
	scale := func(o Object) Object {
		spec, _ := o["spec"].(Object)
		st, _ := o["status"].(Object)
		meta, _ := o["metadata"].(Object)
		return Object{"kind": "Scale", "apiVersion": "autoscaling/v1", "metadata": Object{"name": name, "namespace": namespace, "resourceVersion": meta["resourceVersion"]},
			"spec": Object{"replicas": spec["replicas"]}, "status": Object{"replicas": st["replicas"]}}
	}
	if r.Method == http.MethodGet {
		send(w, 200, scale(obj))
		return
	}
	if r.Method != http.MethodPut && r.Method != http.MethodPatch {
		send(w, 405, status(405, "MethodNotAllowed", r.Method+" is not supported on scale"))
		return
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxBody))
	patch, err := decode(body)
	if err != nil {
		send(w, 400, status(400, "BadRequest", err.Error()))
		return
	}
	replicas, ok := patch["spec"].(Object)["replicas"]
	if !ok {
		send(w, 422, status(422, "Invalid", "spec.replicas is required"))
		return
	}
	next := deepCopy(obj)
	next["spec"].(Object)["replicas"] = replicas
	if r.URL.Query().Get("dryRun") == "All" {
		send(w, 200, scale(next))
		return
	}
	send(w, 200, scale(s.Put("MODIFIED", next)))
}
