package addons

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/server/servertest"
	"github.com/HosHaggag/rubban/internal/validate"
)

var (
	idRE     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`) // what the preferences accept as an add-on
	simpleRE = regexp.MustCompile(`^[a-z0-9.*+|-]+$`)          // what patternInWords can put into words
	groupRE  = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)
	pluralRE = regexp.MustCompile(`^[a-z0-9]+$`)
	whenRE   = regexp.MustCompile(`^!?[A-Za-z][A-Za-z0-9]*(\.[A-Za-z0-9]+|\[[^\]=]+\])+=[^=]+$`)
)

func checkService(t *testing.T, where string, m ServiceMatch) {
	t.Helper()
	if m.Port != 0 && m.Name == "" && m.PortName == "" && len(m.Labels) == 0 {
		t.Errorf("%s: a port number alone matches anything that listens on it", where)
	}
	if m.Name == "" && m.PortName == "" && len(m.Labels) == 0 {
		t.Errorf("%s: matches every Service", where)
	}
}

// The catalog is data written by hand; this is what keeps a slip in it from reaching the user.
func TestTheCatalogIsConsistent(t *testing.T) {
	ids := map[string]bool{}
	category := 0
	for _, a := range Catalog {
		if !idRE.MatchString(a.ID) || ids[a.ID] {
			t.Errorf("%q: not a valid id, or used twice", a.ID)
		}
		ids[a.ID] = true
		if at := slices.Index(Categories, a.Category); at < 0 || at < category {
			t.Errorf("%s: category %q is not in the list, or the catalog leaves the order of the categories", a.ID, a.Category)
		} else {
			category = at
		}
		if a.Name == "" || !strings.HasSuffix(a.Summary, ".") || len(a.Summary) > 100 || !strings.HasPrefix(a.Docs, "https://") {
			t.Errorf("%s: name, summary or docs: %q %q %q", a.ID, a.Name, a.Summary, a.Docs)
		}
		if !slices.Contains([]string{"", "argocd", "rabbitmq", "seaweedfs"}, a.Page) {
			t.Errorf("%s: the UI has no page %q", a.ID, a.Page)
		}
		d := a.Detect
		if len(d.Groups)+len(d.Resources)+len(d.Workloads)+len(d.Services) == 0 {
			t.Errorf("%s: nothing to find it by", a.ID)
		}
		for _, g := range d.Groups {
			if !groupRE.MatchString(g) || g == "argoproj.io" {
				t.Errorf("%s: group %q", a.ID, g)
			}
		}
		for _, w := range d.Workloads {
			if len(w.Labels) == 0 && w.Name == "" {
				t.Errorf("%s: matches every workload", a.ID)
			}
			for label := range w.Labels {
				if !slices.Contains(keptLabels, label) {
					t.Errorf("%s: the scan does not keep the label %s of workloads", a.ID, label)
				}
			}
		}
		for _, s := range d.Services {
			checkService(t, a.ID, s)
			for _, pattern := range []string{s.Name, s.PortName} {
				if pattern != "" && !simpleRE.MatchString(pattern) {
					t.Errorf("%s: %q cannot be put into words", a.ID, pattern)
				}
			}
		}
		for _, p := range d.Pods {
			if len(p.Ports) == 0 || !simpleRE.MatchString(p.Container) {
				t.Errorf("%s: pods %+v", a.ID, p)
			}
		}
		for _, line := range a.looksFor() {
			if strings.ContainsAny(line, `*+?()\|`) || strings.HasSuffix(line, " ") {
				t.Errorf("%s: %q is not in words", a.ID, line)
			}
		}
		served := map[string]bool{}
		for _, r := range a.Resources {
			if r.Title == "" || !groupRE.MatchString(r.Group) || (r.AllOfGroup == (r.Name != "")) || (r.Name != "" && !pluralRE.MatchString(r.Name)) || served[r.ID()] {
				t.Errorf("%s: resource %+v", a.ID, r)
			}
			if _, err := validate.Resource(r.ID()); err != nil && !r.AllOfGroup {
				t.Errorf("%s: %s: %v", a.ID, r.ID(), err)
			}
			served[r.ID()] = true
		}
		consoles := map[string]bool{}
		for _, c := range a.Consoles {
			where := a.ID + "/" + c.ID
			if !idRE.MatchString(c.ID) || consoles[c.ID] || c.Title == "" || (c.Opens != opensInside && c.Opens != opensInBrowser) || !slices.Contains([]string{"", "http", "https"}, c.Scheme) || !strings.HasPrefix(c.path(), "/") {
				t.Errorf("%s: %+v", where, c)
			}
			consoles[c.ID] = true
			for _, s := range c.services() {
				checkService(t, where, s)
				if s.Port == 0 && s.PortName == "" {
					t.Errorf("%s: no port says where the console is", where)
				}
			}
			if c.Note != "" && !strings.HasSuffix(c.Note, ".") {
				t.Errorf("%s: the note is a sentence: %q", where, c.Note)
			}
			for _, p := range c.Paths {
				if !strings.HasPrefix(p, "/") || strings.Contains(strings.TrimSuffix(p, "$"), "$") {
					t.Errorf("%s: path %q", where, p)
				}
			}
			if c.signsIn() {
				form := c.Login.Form
				if form.User == "" || form.Password == "" || form.SignedIn == "" || form.Failed == "" {
					t.Errorf("%s: Rubban signs in, so the form's fields and how success and refusal look must be known: %+v", where, form)
				}
			}
			if c.Opens == opensInBrowser && (c.ReadOnly || len(c.Paths) > 0) {
				t.Errorf("%s: nothing stands between the browser and the console to hold back a path", where)
			}
			if l := c.Login; l != nil {
				if len(l.Secrets) == 0 && len(l.PassEnv) == 0 {
					t.Errorf("%s: a login from nowhere", where)
				}
				for _, s := range l.Secrets {
					if (s.Name == "") == (s.Volume == "") || s.PassKey == "" || (s.UserKey == "") == (s.User == "") {
						t.Errorf("%s: login %+v", where, s)
					}
				}
			}
		}
		actions := map[string]bool{}
		for _, x := range a.Actions {
			where := a.ID + "/" + x.ID
			if !regexp.MustCompile(`^[a-z0-9-]+$`).MatchString(x.ID) || actions[x.ID] || x.Label == "" || !strings.HasSuffix(x.Done, ".") || !strings.HasSuffix(x.Help, ".") {
				t.Errorf("%s: %+v", where, x)
			}
			actions[x.ID] = true
			if !served[x.Resource] {
				t.Errorf("%s: %s is not a kind this add-on lists", where, x.Resource)
			}
			if x.When != "" && !whenRE.MatchString(x.When) {
				t.Errorf("%s: when %q", where, x.When)
			}
			if x.Danger {
				t.Errorf("%s: no action of this catalog asks for the production guard; that is the owner's decision", where)
			}
			var patch map[string]any
			body := x.body(time.Now())
			if err := json.Unmarshal([]byte(body), &patch); err != nil || len(patch) == 0 || strings.Contains(body, "{now}") || strings.Contains(body, "{epoch}") {
				t.Errorf("%s: patch %s: %v", where, body, err)
			}
			switch x.Kind {
			case actionMerge:
			case actionCondition:
				if patch["type"] == nil || patch["status"] == nil || patch["reason"] == nil {
					t.Errorf("%s: not a condition: %v", where, patch)
				}
			default:
				t.Errorf("%s: kind %q", where, x.Kind)
			}
		}
	}
	// What the specification of the first version names.
	for _, id := range strings.Fields(`argocd rabbitmq seaweedfs prometheus-operator cert-manager external-secrets grafana istio keycloak gatekeeper opentelemetry
		loki tempo alloy flux argo-rollouts argo-workflows keda kyverno velero trivy-operator cloudnative-pg strimzi longhorn rook-ceph eck minio harbor cilium traefik
		linkerd knative tekton crossplane vault sealed-secrets karpenter nats opencost jaeger`) {
		if !ids[id] {
			t.Errorf("%s is missing", id)
		}
	}
}

// An icon is a key of ICONS in the page's code; an unknown one would draw the Overview icon.
func TestCatalogIconsExistInTheUI(t *testing.T) {
	files, _ := filepath.Glob("../../../ui/*.js")
	icons := ""
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, rest, ok := strings.Cut(string(data), "const ICONS = {"); ok {
			icons, _, _ = strings.Cut(rest, "\n};")
		}
	}
	if icons == "" {
		t.Fatal("ICONS was not found in ui/*.js")
	}
	for _, a := range Catalog {
		if !strings.Contains(icons, "\n  "+a.Icon+": ") && a.Icon != "" {
			t.Errorf("%s: icon %q", a.ID, a.Icon)
		}
	}
}

func TestPatternsAreWrittenOutForPeople(t *testing.T) {
	for pattern, want := range map[string]string{"swfs-.*": "swfs-…", "management|http-stats": "management or http-stats", ".*rabbit.*": "…rabbit…", "velero": "velero"} {
		if got := patternInWords(pattern); got != want {
			t.Errorf("%s: %q", pattern, got)
		}
	}
	if got := addonByID("cert-manager").looksFor(); !reflect.DeepEqual(got, []string{"API group cert-manager.io", "Workloads labelled app.kubernetes.io/name=cert-manager"}) {
		t.Errorf("%q", got)
	}
	if got := addonByID("rabbitmq").looksFor(); !reflect.DeepEqual(got[len(got)-2:], []string{"Services named …rabbit…, with a port named management or http-stats", "Services on port 15672, in front of a container named …rabbitmq…"}) {
		t.Errorf("%q", got)
	}
}

func TestTheCatalogRouteKeepsPatchesAndFormsToItself(t *testing.T) {
	f := servertest.New(t, nil)
	r := f.Get("/api/addons/catalog")
	if r.Status != 200 || len(f.Commands()) != 0 {
		t.Fatalf("%d, ran %v", r.Status, f.Commands())
	}
	items := r.Value["items"].([]any)
	if len(items) != len(Catalog) || items[0].(map[string]any)["id"] != "argocd" {
		t.Fatalf("%d items", len(items))
	}
	byID := map[string]map[string]any{}
	for _, item := range items {
		m := item.(map[string]any)
		byID[m["id"].(string)] = m
	}
	compact := func(v any) string { data, _ := json.Marshal(v); return string(data) }
	sw := byID["seaweedfs"]
	if got := compact(sw["consoles"].([]any)[0]); got != `{"id":"admin","note":"","opens":"inside","path":"/","scheme":"","signsIn":true,"title":"Admin dashboard"}` {
		t.Errorf("%s", got)
	}
	if got := compact(byID["cert-manager"]["actions"]); got != `[{"danger":false,"done":"Renewal requested.","help":"Issue this certificate again now, before it is due.","id":"renew","label":"Renew now","resource":"certificates.cert-manager.io","when":""}]` {
		t.Errorf("%s", got)
	}
	if got := compact(byID["gatekeeper"]["resources"].([]any)[1]); got != `{"allOfGroup":true,"group":"constraints.gatekeeper.sh","name":"","resource":"","title":"Constraints"}` {
		t.Errorf("%s", got)
	}
	if got := compact(byID["velero"]["resources"].([]any)[0]); got != `{"allOfGroup":false,"group":"velero.io","name":"backups","resource":"backups.velero.io","title":"Backups"}` {
		t.Errorf("%s", got)
	}
	for _, key := range []string{"id", "name", "category", "summary", "docs", "page", "icon", "looksFor", "resources", "consoles", "actions"} {
		if sw[key] == nil {
			t.Errorf("no %s in %s", key, compact(sw))
		}
	}
	// A console in the browser may know its login; Rubban does not type it in.
	if byID["rook-ceph"]["consoles"].([]any)[0].(map[string]any)["signsIn"] != false {
		t.Error("a console in the browser signs in")
	}
	for _, hidden := range []string{"ManuallyTriggered", "force-sync", "WEED_ADMIN_PASSWORD", "#password"} {
		if strings.Contains(string(r.Raw), hidden) {
			t.Errorf("the catalog answer carries %q", hidden)
		}
	}
}
