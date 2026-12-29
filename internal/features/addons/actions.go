package addons

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/validate"
)

// actor is what running an action needs from the server.
type actor interface {
	server.Cluster
	server.Served
	server.Kubectl
}

// Permission is what the actions of one add-on need: a verb on a kind, or on its status.
type Permission struct{ Addon, Feature, Verb, Resource, Subresource, Group string }

// ActionPermissions says, for each add-on that has actions, what its first action needs. The others
// need the same on the kinds they are for.
func ActionPermissions() []Permission {
	var out []Permission
	for _, a := range Catalog {
		if len(a.Actions) == 0 {
			continue
		}
		var labels []string
		for _, x := range a.Actions {
			if !slices.Contains(labels, x.Label) {
				labels = append(labels, x.Label)
			}
		}
		first := a.Actions[0]
		p := Permission{Addon: a.ID, Feature: a.Name + ": " + strings.Join(labels, ", "), Verb: "patch"}
		p.Resource, p.Group, _ = strings.Cut(first.Resource, ".")
		if first.Kind == actionCondition {
			p.Verb, p.Subresource = "update", "status"
		}
		out = append(out, p)
	}
	return out
}

// run does one action to one object. The object is the request's; what is written is the catalog's.
func (a *Action) run(ctx context.Context, b actor, kubeContext, namespace, name string) error {
	namespaced, err := b.ServedNamespaced(ctx, kubeContext, a.Resource)
	if err != nil {
		return err
	}
	switch {
	case namespaced && namespace == "":
		return apierr.Bad("This action needs the namespace of the object.")
	case !namespaced && namespace != "":
		return apierr.Bad("This kind has no namespace.")
	}
	target, err := validate.ContextArgs(kubeContext)
	if err != nil {
		return err
	}
	if namespace != "" {
		target = append(target, "--namespace="+namespace)
	}
	if a.Kind == actionCondition {
		return a.setCondition(ctx, b, target, kubeContext, namespace, name)
	}
	_, err = b.Kube(ctx, append(target, "patch", a.Resource, name, "--type=merge", "--patch="+a.body(time.Now())), server.RunOptions{})
	return err
}

// setCondition writes one entry of status.conditions the way the product's own command does: read the
// object, set the condition, write the status back. The object goes back with the resourceVersion it
// was read with, so a change the controller made in between is refused instead of undone; it is then
// read and tried once more.
func (a *Action) setCondition(ctx context.Context, b actor, target []string, kubeContext, namespace, name string) error {
	for attempt := 0; ; attempt++ {
		object, err := b.GetObject(ctx, kubeContext, a.Resource, namespace, name)
		if err != nil {
			return err
		}
		now := time.Now()
		var condition kobj.Obj
		if err := json.Unmarshal([]byte(a.body(now)), &condition); err != nil {
			return err
		}
		input, err := json.Marshal(withCondition(object, condition, now))
		if err != nil {
			return err
		}
		_, err = b.Kube(ctx, append(append([]string{}, target...), "replace", "--subresource=status", "--filename=-"), server.RunOptions{Input: string(input)})
		var run *server.RunError
		if !errors.As(err, &run) {
			return err
		}
		switch text := run.Result.Stderr; {
		case strings.Contains(text, "unknown flag: --subresource"):
			return apierr.Bad("This action needs kubectl 1.24 or newer.")
		case !strings.Contains(text, "(Conflict)"):
			return err
		case attempt > 0:
			return apierr.New(fmt.Sprintf("%s changed while this was written, twice in a row. Try again.", name), 409)
		}
	}
}

// withCondition returns the object with one condition set. lastTransitionTime moves only when the
// status of the condition changes, as in every condition of Kubernetes.
func withCondition(object, condition kobj.Obj, now time.Time) kobj.Obj {
	out := kobj.ObjOf(kobj.DeepCopy(object))
	next := kobj.Obj{"lastTransitionTime": now.UTC().Format(time.RFC3339)}
	if generation := kobj.ObjOf(out["metadata"])["generation"]; generation != nil {
		next["observedGeneration"] = generation
	}
	for k, v := range condition {
		next[k] = v
	}
	status := kobj.ObjOf(out["status"])
	if status == nil {
		status = kobj.Obj{}
		out["status"] = status
	}
	conditions := kobj.ListOf(status["conditions"])
	for i, item := range conditions {
		old := kobj.ObjOf(item)
		if old["type"] != next["type"] {
			continue
		}
		if old["status"] == next["status"] && old["lastTransitionTime"] != nil {
			next["lastTransitionTime"] = old["lastTransitionTime"]
		}
		conditions[i] = next
		return out
	}
	status["conditions"] = append(conditions, next)
	return out
}

func routeAction(b actor, q *server.Request) (any, error) {
	kubeContext, err := validate.Text(q.Body["context"], "context")
	if err != nil {
		return nil, err
	}
	namespace, err := validate.Namespace(q.Body["namespace"], false)
	if err != nil {
		return nil, err
	}
	name, err := validate.Name(q.Body["name"], "name")
	if err != nil {
		return nil, err
	}
	a := addonByID(kobj.StrOf(q.Body["addon"]))
	if a == nil {
		return nil, apierr.New("Rubban has no add-on of this name.", 404)
	}
	action := a.action(kobj.StrOf(q.Body["action"]))
	if action == nil {
		return nil, apierr.New(a.Name+" has no action of this name.", 404)
	}
	if err := action.run(q.Ctx, b, kubeContext, namespace, name); err != nil {
		return nil, err
	}
	return kobj.Obj{"ok": true, "done": action.Done}, nil
}
