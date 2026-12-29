package addons

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/live/livetest"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

// Every action of the catalog, as the command it runs. {now} and {epoch} stand for the time.
func TestEveryActionRunsTheCommandOfItsCatalogEntry(t *testing.T) {
	want := map[string]string{
		"external-secrets/sync":         `patch externalsecrets.external-secrets.io web --type=merge --patch={"metadata":{"annotations":{"force-sync":"{epoch}"}}}`,
		"external-secrets/sync-cluster": `patch clusterexternalsecrets.external-secrets.io web --type=merge --patch={"metadata":{"annotations":{"external-secrets.io/force-sync":"{epoch}"}}}`,
		"cert-manager/renew":            `replace --subresource=status --filename=-`,
	}
	for _, id := range []string{"keda.sh/scaledobjects", "keda.sh/scaledjobs"} {
		group, plural, _ := strings.Cut(id, "/")
		want["keda/pause-"+plural] = `patch ` + plural + "." + group + ` web --type=merge --patch={"metadata":{"annotations":{"autoscaling.keda.sh/paused":"true"}}}`
		want["keda/resume-"+plural] = `patch ` + plural + "." + group + ` web --type=merge --patch={"metadata":{"annotations":{"autoscaling.keda.sh/paused":null,"autoscaling.keda.sh/paused-replicas":null}}}`
	}
	for _, kind := range fluxKinds {
		plural, _, _ := strings.Cut(kind, ".")
		want["flux/reconcile-"+plural] = `patch ` + kind + ` web --type=merge --patch={"metadata":{"annotations":{"reconcile.fluxcd.io/requestedAt":"{now}"}}}`
		want["flux/suspend-"+plural] = `patch ` + kind + ` web --type=merge --patch={"spec":{"suspend":true}}`
		want["flux/resume-"+plural] = `patch ` + kind + ` web --type=merge --patch={"spec":{"suspend":false}}`
	}
	api := cluster(t)
	for _, a := range Catalog {
		for _, x := range a.Actions {
			plural, group, _ := strings.Cut(x.Resource, ".")
			scope := "Namespaced"
			if strings.HasPrefix(plural, "cluster") {
				scope = "Cluster"
			}
			api.Register(plural, plural, group, "v1", scope, nil)
		}
	}
	add(api, "certificates", "shop", "web", nil, kobj.Obj{"status": kobj.Obj{}})
	f := servertest.NewLive(t, api, func(servertest.Call) server.Result { return servertest.Out("done", 0) })
	stamp := regexp.MustCompile(`"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ"`)
	epoch := regexp.MustCompile(`"\d{10}"`)
	for _, a := range Catalog {
		for _, x := range a.Actions {
			id := a.ID + "/" + x.ID
			body := map[string]any{"context": "dev", "addon": a.ID, "action": x.ID, "namespace": "shop", "name": "web"}
			flags := "--context=dev --namespace=shop "
			if strings.HasPrefix(x.Resource, "cluster") {
				if r := f.Post("/api/addons/action", body); r.Status != 400 {
					t.Errorf("%s: a namespace for a kind that has none: %d %s", id, r.Status, r.Raw)
				}
				body["namespace"], flags = "", "--context=dev "
			} else if r := f.Post("/api/addons/action", with(body, "namespace", "")); r.Status != 400 {
				t.Errorf("%s: no namespace: %d %s", id, r.Status, r.Raw)
			}
			before := len(f.Commands())
			r := f.Post("/api/addons/action", body)
			if r.Status != 200 || !reflect.DeepEqual(r.Value, map[string]any{"ok": true, "done": x.Done}) {
				t.Errorf("%s: %d %s", id, r.Status, r.Raw)
				continue
			}
			ran := f.Commands()[before:]
			if len(ran) != 1 {
				t.Errorf("%s: ran %v", id, ran)
				continue
			}
			got := epoch.ReplaceAllString(stamp.ReplaceAllString(strings.Join(ran[0].Args, " "), `"{now}"`), `"{epoch}"`)
			if got != flags+want[id] {
				t.Errorf("%s:\n got %s\nwant %s", id, got, flags+want[id])
			}
			delete(want, id)
		}
	}
	for id := range want {
		t.Errorf("%s is not in the catalog", id)
	}
}

// certificates is a cluster with one Certificate, and a kubectl that writes its status there, refusing
// a stale resourceVersion as the API server does.
func certificates(t *testing.T, conditions []any, meddle func(api *livetest.Server, attempt int)) (*servertest.Fixture, *livetest.Server) {
	t.Helper()
	api := cluster(t)
	api.Register("certificates", "Certificate", "cert-manager.io", "v1", "Namespaced", nil)
	certificate := func(note string) livetest.Object {
		return livetest.Object{"kind": "Certificate", "metadata": livetest.Object{"name": "web", "namespace": "shop", "generation": 3},
			"spec": livetest.Object{"secretName": "web-tls"}, "status": livetest.Object{"conditions": conditions, "note": note}}
	}
	api.Put("ADDED", certificate(""))
	var mu sync.Mutex
	attempts := 0
	return servertest.NewLive(t, api, func(c servertest.Call) server.Result {
		mu.Lock()
		defer mu.Unlock()
		attempts++
		if meddle != nil {
			meddle(api, attempts)
		}
		var written livetest.Object
		if err := json.Unmarshal([]byte(c.Opts.Input), &written); err != nil {
			return servertest.Fail("error: " + err.Error())
		}
		_, now := getCertificate(t, api)
		if kobj.ObjOf(written["metadata"])["resourceVersion"] != kobj.ObjOf(now["metadata"])["resourceVersion"] {
			return servertest.Fail(`Error from server (Conflict): error when replacing "STDIN": Operation cannot be fulfilled on certificates.cert-manager.io "web": the object has been modified; please apply your changes to the latest version and try again`)
		}
		api.Put("MODIFIED", written)
		return servertest.Out(`certificate.cert-manager.io/web replaced`, 0)
	}), api
}

func getCertificate(t *testing.T, api *livetest.Server) (map[string]any, kobj.Obj) {
	t.Helper()
	f := servertest.NewLive(t, api, nil)
	r := f.Get("/api/resource?context=dev&resource=certificates.cert-manager.io&namespace=shop&name=web")
	if r.Status != 200 {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	byType := map[string]any{}
	for _, item := range kobj.ListOf(kobj.ObjOf(r.Value["status"])["conditions"]) {
		byType[kobj.StrOf(kobj.ObjOf(item)["type"])] = item
	}
	return byType, r.Value
}

var renew = map[string]any{"context": "dev", "addon": "cert-manager", "action": "renew", "namespace": "shop", "name": "web"}

func TestRenewSetsOneConditionAndLeavesTheOthers(t *testing.T) {
	ready := kobj.Obj{"type": "Ready", "status": "True", "reason": "Ready", "lastTransitionTime": "2026-11-01T08:00:00Z", "observedGeneration": 3}
	f, api := certificates(t, []any{ready}, nil)
	r := f.Post("/api/addons/action", renew)
	if r.Status != 200 || r.Value["done"] != "Renewal requested." {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	conditions, object := getCertificate(t, api)
	issuing := kobj.ObjOf(conditions["Issuing"])
	if issuing["status"] != "True" || issuing["reason"] != "ManuallyTriggered" || issuing["message"] != "Certificate re-issuance manually triggered" || fmt.Sprint(issuing["observedGeneration"]) != "3" {
		t.Fatalf("%v", issuing)
	}
	if at, err := time.Parse(time.RFC3339, kobj.StrOf(issuing["lastTransitionTime"])); err != nil || time.Since(at) > time.Minute {
		t.Fatalf("lastTransitionTime %v", issuing["lastTransitionTime"])
	}
	if len(conditions) != 2 || kobj.ObjOf(conditions["Ready"])["lastTransitionTime"] != "2026-11-01T08:00:00Z" || kobj.ObjOf(object["spec"])["secretName"] != "web-tls" {
		t.Fatalf("%v", object)
	}
}

func TestAConditionThatIsAlreadySetKeepsTheTimeItChanged(t *testing.T) {
	old := kobj.Obj{"type": "Issuing", "status": "True", "reason": "Renewing", "lastTransitionTime": "2026-11-01T08:00:00Z"}
	f, api := certificates(t, []any{old}, nil)
	f.Post("/api/addons/action", renew)
	conditions, _ := getCertificate(t, api)
	if got := kobj.ObjOf(conditions["Issuing"]); len(conditions) != 1 || got["reason"] != "ManuallyTriggered" || got["lastTransitionTime"] != "2026-11-01T08:00:00Z" {
		t.Fatalf("%v", conditions)
	}
	object := withCondition(kobj.Obj{"status": kobj.Obj{"conditions": []any{kobj.Obj{"type": "Issuing", "status": "False", "lastTransitionTime": "2026-11-01T08:00:00Z"}}}},
		kobj.Obj{"type": "Issuing", "status": "True"}, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if got := kobj.ObjOf(kobj.ListOf(kobj.ObjOf(object["status"])["conditions"])[0]); got["lastTransitionTime"] != "2026-12-01T00:00:00Z" {
		t.Fatalf("a change of the status moves the time: %v", got)
	}
}

func TestAChangeMadeInBetweenIsReadAgainOnce(t *testing.T) {
	touch := func(api *livetest.Server, what string) {
		api.Put("MODIFIED", livetest.Object{"kind": "Certificate", "metadata": livetest.Object{"name": "web", "namespace": "shop", "generation": 4},
			"status": livetest.Object{"conditions": []any{livetest.Object{"type": "Ready", "status": "False", "reason": what}}}})
	}
	f, api := certificates(t, nil, func(api *livetest.Server, attempt int) {
		if attempt == 1 {
			touch(api, "DoesNotExist")
		}
	})
	if r := f.Post("/api/addons/action", renew); r.Status != 200 {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	conditions, _ := getCertificate(t, api)
	if kobj.ObjOf(conditions["Ready"])["reason"] != "DoesNotExist" || kobj.ObjOf(conditions["Issuing"])["status"] != "True" {
		t.Fatalf("the controller's change was undone: %v", conditions)
	}
	f, _ = certificates(t, nil, func(api *livetest.Server, attempt int) { touch(api, fmt.Sprint(attempt)) })
	if r := f.Post("/api/addons/action", renew); r.Status != 409 || len(f.Commands()) != 2 {
		t.Fatalf("changed every time: %d %s after %d tries", r.Status, r.Raw, len(f.Commands()))
	}
}

func TestAnActionReportsWhatKubectlSays(t *testing.T) {
	api := cluster(t)
	api.Register("certificates", "Certificate", "cert-manager.io", "v1", "Namespaced", nil)
	add(api, "Certificate", "shop", "web", nil, nil)
	answer := servertest.Fail("error: unknown flag: --subresource\nSee 'kubectl replace --help' for usage.")
	f := servertest.NewLive(t, api, func(servertest.Call) server.Result { return answer })
	if r := f.Post("/api/addons/action", renew); r.Status != 400 || r.Value["error"] != "This action needs kubectl 1.24 or newer." {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	answer = servertest.Fail(`Error from server (Forbidden): certificates.cert-manager.io "web" is forbidden: User "ann" cannot update resource "certificates/status"`)
	if r := f.Post("/api/addons/action", renew); r.Status != 502 || !strings.Contains(r.Value["error"].(string), `User "ann" cannot update resource "certificates/status"`) {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	ran := len(f.Commands())
	for name, c := range map[string]struct {
		body   map[string]any
		status int
	}{
		"no such object":           {with(renew, "name", "missing"), 404},
		"a kind that is not there": {map[string]any{"context": "dev", "addon": "external-secrets", "action": "sync", "namespace": "shop", "name": "web"}, 404},
		"no such add-on":           {with(renew, "addon", "x"), 404},
		"no such action":           {with(renew, "action", "delete"), 404},
		"a name for a flag":        {with(renew, "name", "--all"), 400},
		"no context":               {with(renew, "context", nil), 400},
	} {
		if r := f.Post("/api/addons/action", c.body); r.Status != c.status {
			t.Errorf("%s: %d %s", name, r.Status, r.Raw)
		}
	}
	if len(f.Commands()) != ran {
		t.Errorf("a refused request ran %v", f.Commands()[ran:])
	}
}
