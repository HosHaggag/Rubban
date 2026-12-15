// Package compare serves POST /api/compare: one resource read from two clusters or namespaces,
// cleaned of the fields that always differ, as YAML for a side-by-side diff.
package compare

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/validate"
	"github.com/HosHaggag/rubban/internal/yamlutil"
)

// Compare one resource across two clusters (or namespaces): both objects are read, cleaned of the fields
// that always differ (uid, resourceVersion, managedFields, status …) and rendered as YAML with sorted keys,
// so the UI can show a side-by-side diff of what a person actually configured.

type compareSide struct {
	context, namespace, resource, name string
}

func parseCompareSide(v any, label string) (compareSide, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return compareSide{}, apierr.Bad("Invalid " + label)
	}
	var s compareSide
	var err error
	if s.context, err = validate.Text(m["context"], label+" context"); err != nil {
		return s, err
	}
	if s.namespace, err = validate.Namespace(m["namespace"], false); err != nil {
		return s, err
	}
	if s.resource, err = validate.Resource(m["resource"]); err != nil {
		return s, err
	}
	if s.name, err = validate.Name(m["name"], label+" name"); err != nil {
		return s, err
	}
	// Secret values never leave the cluster through a comparison.
	if s.resource == "secrets" || strings.HasPrefix(s.resource, "secrets.") || s.resource == "secret" {
		return s, apierr.Bad("Secrets cannot be compared")
	}
	return s, nil
}

// droppedMetadata are metadata fields that differ between clusters without meaning anything.
var droppedMetadata = []string{"managedFields", "uid", "resourceVersion", "creationTimestamp", "generation", "selfLink"}

var droppedAnnotations = []string{"kubectl.kubernetes.io/last-applied-configuration", "deployment.kubernetes.io/revision"}

const droppedAnnotationPrefix = "autoscaling.alpha.kubernetes.io/"

// normalizeForCompare returns a copy of the object without the fields that always differ. An annotations
// map that becomes empty is removed, so an object that never had one does not differ from it.
func normalizeForCompare(o kobj.Obj, includeStatus bool) kobj.Obj {
	out, _ := kobj.DeepCopy(o).(map[string]any)
	if out == nil {
		return kobj.Obj{}
	}
	if !includeStatus {
		delete(out, "status")
	}
	dropAssigned(out)
	meta := kobj.ObjOf(out["metadata"])
	if meta == nil {
		return out
	}
	for _, key := range droppedMetadata {
		delete(meta, key)
	}
	if ann := kobj.ObjOf(meta["annotations"]); ann != nil {
		for key := range ann {
			if strings.HasPrefix(key, droppedAnnotationPrefix) {
				delete(ann, key)
			}
		}
		for _, key := range droppedAnnotations {
			delete(ann, key)
		}
		if len(ann) == 0 {
			delete(meta, "annotations")
		}
	}
	return out
}

// controllerUIDLabels are the labels a Job's controller sets to the Job's own uid.
var controllerUIDLabels = []string{"batch.kubernetes.io/controller-uid", "controller-uid"}

// dropAssigned removes what each API server assigns on its own and so differs on every comparison: a
// Service's cluster IPs and node ports, a claim's bound volume name, owner uids, and the uid labels and
// selector of a Job.
func dropAssigned(o kobj.Obj) {
	meta := kobj.ObjOf(o["metadata"])
	for _, ref := range kobj.ListOf(meta["ownerReferences"]) {
		delete(kobj.ObjOf(ref), "uid")
	}
	spec := kobj.ObjOf(o["spec"])
	if spec == nil {
		return
	}
	switch kobj.StrOf(o["kind"]) {
	case "Service":
		delete(spec, "clusterIP")
		delete(spec, "clusterIPs")
		delete(spec, "healthCheckNodePort")
		for _, port := range kobj.ListOf(spec["ports"]) {
			delete(kobj.ObjOf(port), "nodePort")
		}
	case "PersistentVolumeClaim":
		delete(spec, "volumeName")
	case "Job":
		dropLabels := func(m kobj.Obj) {
			for _, key := range controllerUIDLabels {
				delete(m, key)
			}
		}
		dropLabels(kobj.ObjOf(meta["labels"]))
		dropLabels(kobj.ObjOf(kobj.ObjOf(spec["selector"])["matchLabels"]))
		dropLabels(kobj.ObjOf(kobj.ObjOf(kobj.ObjOf(spec["template"])["metadata"])["labels"]))
	}
}

// compareYAML is the YAML of the cleaned object; json.Marshal sorts every map's keys.
func compareYAML(o kobj.Obj, includeStatus bool) (string, error) {
	raw, err := json.Marshal(normalizeForCompare(o, includeStatus))
	if err != nil {
		return "", err
	}
	return yamlutil.ObjectYAML(raw)
}

type compareResult struct {
	yaml string
	err  error
}

func compareSideYAML(ctx context.Context, c server.Cluster, s compareSide, includeStatus bool) compareResult {
	o, err := c.GetObject(ctx, s.context, s.resource, s.namespace, s.name)
	if err != nil {
		return compareResult{err: err}
	}
	if kobj.StrOf(o["kind"]) == "Secret" {
		return compareResult{err: apierr.Bad("Secrets cannot be compared")}
	}
	text, err := compareYAML(o, includeStatus)
	return compareResult{yaml: text, err: err}
}

func sideMeta(s compareSide) kobj.Obj {
	return kobj.Obj{"context": s.context, "namespace": s.namespace, "resource": s.resource, "name": s.name}
}

// backend is what the route needs from the server: object reads and the credential book.
type backend interface {
	server.Cluster
	server.Credentials
}

func routeCompare(b backend, q *server.Request) (any, int, error) {
	left, err := parseCompareSide(q.Body["left"], "left side")
	if err != nil {
		return nil, 0, err
	}
	right, err := parseCompareSide(q.Body["right"], "right side")
	if err != nil {
		return nil, 0, err
	}
	includeStatus, _ := q.Body["includeStatus"].(bool)
	var results [2]compareResult
	var wg sync.WaitGroup
	for i, s := range []compareSide{left, right} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = compareSideYAML(q.Ctx, b, s, includeStatus)
		}()
	}
	wg.Wait()
	// A refusal is the whole request's; a side that cannot be read is reported next to the other one.
	for _, r := range results {
		if r.err != nil && apierr.StatusOf(r.err) == 400 {
			return nil, 0, r.err
		}
	}
	leftErr, rightErr := b.TagCredentials(results[0].err, left.context), b.TagCredentials(results[1].err, right.context)
	if leftErr != nil && rightErr != nil {
		// The side whose sign-in expired is the one worth acting on: it carries its own context.
		if credentialsCode(rightErr) != "" && credentialsCode(leftErr) == "" {
			return nil, 0, rightErr
		}
		return nil, 0, leftErr
	}
	answer := kobj.Obj{"left": results[0].yaml, "right": results[1].yaml, "leftMeta": sideMeta(left), "rightMeta": sideMeta(right), "includeStatus": includeStatus}
	for side, err := range map[string]error{"left": leftErr, "right": rightErr} {
		if err != nil {
			answer[side+"Error"] = apierr.ShortError(err)
			if code := credentialsCode(err); code != "" {
				answer[side+"Code"] = code
			}
		}
	}
	return answer, 200, nil
}

// credentialsCode is "credentials" for a failed sign-in, else "".
func credentialsCode(err error) string {
	var p *apierr.Problem
	if errors.As(err, &p) && p.Code == "credentials" {
		return p.Code
	}
	return ""
}

func init() {
	server.RegisterRoutes(func(b *server.Backend, q *server.Request) (any, int, bool, error) {
		if q.Method != "POST" || q.Route != "/api/compare" {
			return nil, 0, false, nil
		}
		v, status, err := routeCompare(b, q)
		return v, status, true, err
	})
}
