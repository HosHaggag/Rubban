// Package argocd manages Argo CD applications through the Kubernetes API: POST /api/argocd.
package argocd

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/validate"
)

// Argo CD application management through the Kubernetes API, using the same kubeconfig
// credentials and RBAC as every other Rubban action (no separate Argo CD login):
//   - refresh / hard refresh: the argocd.argoproj.io/refresh annotation the controller watches
//   - sync and rollback: an `operation` written on the Application, as the Argo CD API server does; the
//     controller takes sync options and retry from the operation, so the application's own are copied in
//   - terminate: operationState.phase = Terminating (the Application CRD has no status subresource)
//   - auto-sync: spec.syncPolicy.automated
//   - delete: the resources finalizer decides cascading (foreground/background) or not

const (
	argoApps                = "applications.argoproj.io"
	argoResourcesFinalizer  = "resources-finalizer.argocd.argoproj.io"
	argoBusyMessage         = "Another operation is already in progress for this application"
	argoRollbackAutoMessage = "Turn off auto-sync before rolling back; Argo CD would otherwise sync forward again"
)

// argoSyncOptions maps the UI's boolean options to Argo CD sync option strings, in the order the
// Node backend emitted them. An application may set others, which have no box in the UI.
var argoSyncOptions = []struct{ key, value string }{
	{"skipSchemaValidation", "Validate=false"},
	{"createNamespace", "CreateNamespace=true"},
	{"pruneLast", "PruneLast=true"},
	{"applyOutOfSyncOnly", "ApplyOutOfSyncOnly=true"},
	{"respectIgnoreDifferences", "RespectIgnoreDifferences=true"},
	{"serverSideApply", "ServerSideApply=true"},
	{"replace", "Replace=true"},
}

var (
	argoRevisionRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/@:+~-]*$`)
	argoKindRE     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*$`)
	argoGroupRE    = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
)

// argoTruthy is JavaScript truthiness for decoded JSON values.
func argoTruthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case float64:
		return t != 0
	case json.Number:
		f, err := t.Float64()
		return err != nil || f != 0
	}
	return true
}

func argoRevision(v any) (string, error) {
	if v == nil || v == "" {
		return "", nil
	}
	revision, err := validate.TextOpt(v, "revision", true, 256)
	if err != nil {
		return "", err
	}
	if !argoRevisionRE.MatchString(revision) {
		return "", apierr.Bad("Invalid revision")
	}
	return revision, nil
}

func argoResourceRef(entry any) (kobj.Obj, error) {
	m, ok := entry.(map[string]any)
	if !ok || m == nil {
		return nil, apierr.Bad("Invalid resource selection")
	}
	kind, err := validate.TextOpt(m["kind"], "resource kind", true, 100)
	if err != nil {
		return nil, err
	}
	if !argoKindRE.MatchString(kind) {
		return nil, apierr.Bad("Invalid resource kind")
	}
	group := ""
	if argoTruthy(m["group"]) {
		if group, err = validate.TextOpt(m["group"], "resource group", true, 253); err != nil {
			return nil, err
		}
		if group != "" && !argoGroupRE.MatchString(group) {
			return nil, apierr.Bad("Invalid resource group")
		}
	}
	name, err := validate.Name(m["name"], "resource name")
	if err != nil {
		return nil, err
	}
	namespace := ""
	if argoTruthy(m["namespace"]) {
		if namespace, err = validate.Namespace(m["namespace"], false); err != nil {
			return nil, err
		}
	}
	return kobj.Obj{"group": group, "kind": kind, "name": name, "namespace": namespace}, nil
}

var argoInitiatedBy = kobj.Obj{"username": "rubban"}

// argoSyncPolicy is spec.syncPolicy: the application's own sync options, retry and automated sync.
func argoSyncPolicy(app kobj.Obj) kobj.Obj { return kobj.ObjOf(kobj.ObjOf(app["spec"])["syncPolicy"]) }

// argoAutoSync reports whether Argo CD syncs the application by itself: automated is there, and not
// switched off with `enabled: false` (Argo CD 3.1 and later).
func argoAutoSync(app kobj.Obj) bool {
	automated := argoSyncPolicy(app)["automated"]
	return automated != nil && kobj.ObjOf(automated)["enabled"] != false
}

// argoOperationOptions are the sync options of an operation: the application's own, except those the
// request decides (true or false; for the propagation policy a value, or "" for Argo CD's default).
func argoOperationOptions(app kobj.Obj, options map[string]any) ([]any, error) {
	name := func(option string) string { before, _, _ := strings.Cut(option, "="); return before }
	decided := map[string]bool{}
	var asked, out []any
	for _, o := range argoSyncOptions {
		if on, ok := options[o.key].(bool); ok {
			decided[name(o.value)] = true
			if on {
				asked = append(asked, o.value)
			}
		}
	}
	if policy := options["prunePropagationPolicy"]; policy != nil {
		decided["PrunePropagationPolicy"] = true
		if argoTruthy(policy) {
			if policy != "foreground" && policy != "background" && policy != "orphan" {
				return nil, apierr.Bad("Invalid prune propagation policy")
			}
			asked = append(asked, fmt.Sprintf("PrunePropagationPolicy=%v", policy))
		}
	}
	for _, v := range kobj.ListOf(argoSyncPolicy(app)["syncOptions"]) {
		if own := kobj.StrOf(v); own != "" && !decided[name(own)] {
			out = append(out, own)
		}
	}
	return append(out, asked...), nil
}

// argoOperationRetry is the retry policy of an operation: the application's own unless the request turns
// it off (false) or on (true), with a limit of its own if it names one. Nil is no retry.
func argoOperationRetry(app kobj.Obj, options map[string]any) (kobj.Obj, error) {
	own := kobj.ObjOf(argoSyncPolicy(app)["retry"])
	switch options["retry"] {
	case nil:
		return own, nil
	case true:
		retry := kobj.Obj{"limit": 5, "backoff": kobj.Obj{"duration": "5s", "factor": 2, "maxDuration": "3m"}}
		for key, value := range own {
			retry[key] = value
		}
		if options["retryLimit"] != nil {
			limit, err := validate.Integer(options["retryLimit"], "retry limit", 1, 100, nil)
			if err != nil {
				return nil, err
			}
			retry["limit"] = limit
		}
		return retry, nil
	}
	return nil, nil
}

func argoSyncOperation(app kobj.Obj, options map[string]any) (kobj.Obj, error) {
	syncOptions, err := argoOperationOptions(app, options)
	if err != nil {
		return nil, err
	}
	force := kobj.Obj{"force": options["force"] == true}
	strategy := kobj.Obj{"hook": force}
	if options["applyOnly"] == true {
		strategy = kobj.Obj{"apply": force}
	}
	sync := kobj.Obj{"prune": options["prune"] == true, "dryRun": options["dryRun"] == true, "syncStrategy": strategy}
	if len(syncOptions) > 0 {
		sync["syncOptions"] = syncOptions
	}
	revision, err := argoRevision(options["revision"])
	if err != nil {
		return nil, err
	}
	if revision != "" {
		sync["revision"] = revision
	}
	if resources, present := options["resources"]; present {
		list, ok := resources.([]any)
		if !ok || len(list) > 1000 {
			return nil, apierr.Bad("Resources must be a list of up to 1000 entries")
		}
		if len(list) > 0 {
			refs := make([]any, len(list))
			for i, entry := range list {
				if refs[i], err = argoResourceRef(entry); err != nil {
					return nil, err
				}
			}
			sync["resources"] = refs
		}
	}
	operation := kobj.Obj{"initiatedBy": argoInitiatedBy, "sync": sync}
	retry, err := argoOperationRetry(app, options)
	if err != nil {
		return nil, err
	}
	if len(retry) > 0 {
		operation["retry"] = retry
	}
	return operation, nil
}

// run handles POST /api/argocd with the kubectl runner of the Backend.
func run(ctx context.Context, kubectl server.Kubectl, body map[string]any) (any, error) {
	kubeContext, err := validate.Text(body["context"], "context")
	if err != nil {
		return nil, err
	}
	namespace, err := validate.Namespace(body["namespace"], false)
	if err != nil {
		return nil, err
	}
	name, err := validate.Name(body["name"], "application")
	if err != nil {
		return nil, err
	}
	base := []string{"--context=" + kubeContext}
	if namespace != "" {
		base = append(base, "--namespace="+namespace)
	}
	kube := func(args ...string) (server.Result, error) {
		return kubectl.Kube(ctx, append(append([]string{}, base...), args...), server.RunOptions{})
	}
	read := func() (kobj.Obj, error) {
		res, err := kube("get", argoApps, name, "--output=json")
		if err != nil {
			return nil, err
		}
		return kobj.ParseObject(res.Stdout, "kubectl")
	}
	patch := func(value any) error {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		_, err = kube("patch", argoApps, name, "--type=merge", "--patch="+string(data))
		return err
	}
	resourceVersion := func(app kobj.Obj) any { return kobj.ObjOf(app["metadata"])["resourceVersion"] }
	done := func(output string) (any, error) { return kobj.Obj{"output": output}, nil }

	action, _ := body["action"].(string)
	switch action {
	case "refresh", "hard-refresh":
		mode := "normal"
		if action == "hard-refresh" {
			mode = "hard"
		}
		res, err := kube("annotate", argoApps, name, "argocd.argoproj.io/refresh="+mode, "--overwrite")
		if err != nil {
			return nil, err
		}
		if out := strings.TrimSpace(res.Stdout); out != "" {
			return done(out)
		}
		return done(fmt.Sprintf("%s %s refresh requested", name, mode))
	case "sync":
		app, err := read()
		if err != nil {
			return nil, err
		}
		if app["operation"] != nil {
			return nil, apierr.New(argoBusyMessage, 409)
		}
		options, _ := body["options"].(map[string]any)
		operation, err := argoSyncOperation(app, options)
		if err != nil {
			return nil, err
		}
		if err := patch(kobj.Obj{"metadata": kobj.Obj{"resourceVersion": resourceVersion(app)}, "operation": operation}); err != nil {
			return nil, err
		}
		sync := operation["sync"].(kobj.Obj)
		message := name + ": "
		if sync["dryRun"] == true {
			message += "dry-run "
		}
		message += "sync requested"
		if revision, _ := sync["revision"].(string); revision != "" {
			message += " to " + revision
		}
		return done(message)
	case "rollback":
		app, err := read()
		if err != nil {
			return nil, err
		}
		if app["operation"] != nil {
			return nil, apierr.New(argoBusyMessage, 409)
		}
		if argoAutoSync(app) {
			return nil, apierr.New(argoRollbackAutoMessage, 409)
		}
		id, err := validate.Integer(body["id"], "history id", 0, 1e9, nil)
		if err != nil {
			return nil, err
		}
		var entry kobj.Obj
		for _, item := range kobj.ListOf(kobj.ObjOf(app["status"])["history"]) {
			if m := kobj.ObjOf(item); argoNumber(m["id"]) == id {
				entry = m
				break
			}
		}
		if entry == nil {
			return nil, apierr.New(fmt.Sprintf("History entry %d was not found", id), 404)
		}
		// As Argo CD's own rollback: the application's sync options, and no hooks (an old version's
		// migration Job is not run again).
		sync := kobj.Obj{"prune": body["prune"] == true, "dryRun": body["dryRun"] == true, "syncStrategy": kobj.Obj{"apply": kobj.Obj{}}}
		if own := kobj.ListOf(argoSyncPolicy(app)["syncOptions"]); len(own) > 0 {
			sync["syncOptions"] = own
		}
		if revisions := kobj.ListOf(entry["revisions"]); len(revisions) > 0 {
			sync["revisions"] = revisions
			if entry["sources"] != nil {
				sync["sources"] = entry["sources"]
			}
		} else {
			if entry["revision"] != nil {
				sync["revision"] = entry["revision"]
			}
			if entry["source"] != nil {
				sync["source"] = entry["source"]
			}
		}
		if err := patch(kobj.Obj{"metadata": kobj.Obj{"resourceVersion": resourceVersion(app)}, "operation": kobj.Obj{"initiatedBy": argoInitiatedBy, "sync": sync}}); err != nil {
			return nil, err
		}
		revision := kobj.StrOf(entry["revision"])
		if !argoTruthy(entry["revision"]) {
			if revisions := kobj.ListOf(entry["revisions"]); len(revisions) > 0 {
				revision = kobj.StrOf(revisions[0])
			}
		}
		if r := []rune(revision); len(r) > 12 {
			revision = string(r[:12])
		}
		return done(fmt.Sprintf("%s: rollback to history %d (%s) requested", name, id, revision))
	case "terminate":
		app, err := read()
		if err != nil {
			return nil, err
		}
		if kobj.StrOf(kobj.ObjOf(kobj.ObjOf(app["status"])["operationState"])["phase"]) != "Running" {
			return nil, apierr.New("No operation is running for this application", 409)
		}
		if err := patch(kobj.Obj{"metadata": kobj.Obj{"resourceVersion": resourceVersion(app)}, "status": kobj.Obj{"operationState": kobj.Obj{"phase": "Terminating"}}}); err != nil {
			return nil, err
		}
		return done(name + ": termination requested")
	case "auto-sync":
		var automated any
		summary := "off"
		if body["enabled"] == true {
			prune, selfHeal := body["prune"] == true, body["selfHeal"] == true
			// A merge patch leaves alone what it does not name: null removes an allowEmpty that was
			// unticked and an `enabled: false`.
			value := kobj.Obj{"prune": prune, "selfHeal": selfHeal, "allowEmpty": nil, "enabled": nil}
			if body["allowEmpty"] == true {
				value["allowEmpty"] = true
			}
			automated = value
			summary = "on"
			if prune {
				summary += " · prune"
			}
			if selfHeal {
				summary += " · self-heal"
			}
		}
		if err := patch(kobj.Obj{"spec": kobj.Obj{"syncPolicy": kobj.Obj{"automated": automated}}}); err != nil {
			return nil, err
		}
		return done(fmt.Sprintf("%s: auto-sync %s", name, summary))
	case "delete":
		cascade := "foreground"
		if argoTruthy(body["cascade"]) {
			cascade, _ = body["cascade"].(string)
		}
		if cascade != "foreground" && cascade != "background" && cascade != "none" {
			return nil, apierr.Bad("Cascade must be foreground, background or none")
		}
		app, err := read()
		if err != nil {
			return nil, err
		}
		finalizers := []any{}
		for _, item := range kobj.ListOf(kobj.ObjOf(app["metadata"])["finalizers"]) {
			if s, ok := item.(string); !ok || !strings.HasPrefix(s, argoResourcesFinalizer) {
				finalizers = append(finalizers, item)
			}
		}
		if cascade == "background" {
			finalizers = append(finalizers, argoResourcesFinalizer+"/background")
		} else if cascade != "none" {
			finalizers = append(finalizers, argoResourcesFinalizer)
		}
		// Same resourceVersion guard as Argo CD: the finalizer must match the cascade the user chose.
		if err := patch(kobj.Obj{"metadata": kobj.Obj{"resourceVersion": resourceVersion(app), "finalizers": finalizers}}); err != nil {
			return nil, err
		}
		res, err := kube("delete", argoApps, name, "--wait=false")
		if err != nil {
			return nil, err
		}
		suffix := " (resources kept)"
		if cascade != "none" {
			suffix = fmt.Sprintf(" (%s cascade: Argo CD deletes the managed resources)", cascade)
		}
		return done(strings.TrimSpace(res.Stdout) + suffix)
	}
	return nil, apierr.Bad("Unsupported Argo CD action")
}

// argoNumber reads a decoded number, or -1 when it is not one.
func argoNumber(v any) int64 {
	switch n := v.(type) {
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
	case float64:
		return int64(n)
	}
	return -1
}

func init() {
	server.RegisterRoutes(func(b *server.Backend, q *server.Request) (any, int, bool, error) {
		if q.Method != "POST" || q.Route != "/api/argocd" {
			return nil, 0, false, nil
		}
		result, err := run(q.Ctx, b, q.Body)
		return result, 200, true, err
	})
}
