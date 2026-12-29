package addons

import (
	"fmt"
	"strings"
	"sync"

	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
)

func init() {
	server.RegisterRoutes(func(b *server.Backend, q *server.Request) (any, int, bool, error) {
		var v any
		var err error
		switch q.Method + " " + q.Route {
		case "GET /api/addons/catalog":
			v = catalogView()
		case "GET /api/addons":
			v, err = routeScan(b, q)
		case "GET /api/addons/consoles":
			v, err = routeConsoles(b, q)
		case "POST /api/addons/console/credentials":
			v, err = routeCredentials(b, q)
		case "POST /api/addons/console/open":
			v, err = routeOpen(b, q)
		case "POST /api/addons/action":
			v, err = routeAction(b, q)
		case "GET /api/addons/seaweedfs":
			v, err = routeSeaweed(b, q)
		default:
			return nil, 0, false, nil
		}
		return v, 200, true, err
	})
}

// --- the catalog -----------------------------------------------------------------------------

type addonView struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Category  string         `json:"category"`
	Summary   string         `json:"summary"`
	Docs      string         `json:"docs"`
	Page      string         `json:"page"`
	Icon      string         `json:"icon"`
	LooksFor  []string       `json:"looksFor"`
	Resources []resourceView `json:"resources"`
	Consoles  []consoleView  `json:"consoles"`
	Actions   []actionView   `json:"actions"`
}

type resourceView struct {
	Title      string `json:"title"`
	Resource   string `json:"resource"` // plural.group, "" for a whole group
	Name       string `json:"name"`
	Group      string `json:"group"`
	AllOfGroup bool   `json:"allOfGroup"`
}

type consoleView struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Opens   string `json:"opens"`
	SignsIn bool   `json:"signsIn"`
	Scheme  string `json:"scheme"`
	Path    string `json:"path"`
	Note    string `json:"note"`
}

type actionView struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Resource string `json:"resource"`
	When     string `json:"when"`
	Done     string `json:"done"`
	Danger   bool   `json:"danger"`
	Help     string `json:"help"`
}

// catalogView is the catalog as the page reads it, once at its start. It says what each add-on is found
// by in words; the patches and the sign-in forms stay here.
var catalogView = sync.OnceValue(func() any {
	items := make([]addonView, 0, len(Catalog))
	for i := range Catalog {
		a := &Catalog[i]
		view := addonView{ID: a.ID, Name: a.Name, Category: a.Category, Summary: a.Summary, Docs: a.Docs, Page: a.Page, Icon: a.Icon,
			LooksFor: a.looksFor(), Resources: []resourceView{}, Consoles: []consoleView{}, Actions: []actionView{}}
		if view.Icon == "" {
			view.Icon = "extensions"
		}
		for _, r := range a.Resources {
			view.Resources = append(view.Resources, resourceView{r.Title, r.ID(), r.Name, r.Group, r.AllOfGroup})
		}
		for j := range a.Consoles {
			c := &a.Consoles[j]
			view.Consoles = append(view.Consoles, consoleView{c.ID, c.Title, c.Opens, c.signsIn(), c.Scheme, c.path(), c.Note})
		}
		for _, x := range a.Actions {
			view.Actions = append(view.Actions, actionView{x.ID, x.Label, x.Resource, x.When, x.Done, x.Danger, x.Help})
		}
		items = append(items, view)
	}
	return kobj.Obj{"items": items}
})

// looksFor says in words what an add-on is found by, for the page of one that was not found.
func (a *Addon) looksFor() []string {
	var out []string
	for _, group := range a.Detect.Groups {
		out = append(out, "API group "+group)
	}
	for _, id := range a.Detect.Resources {
		out = append(out, "Kind "+id)
	}
	for _, w := range a.Detect.Workloads {
		out = append(out, "Workloads"+inWords(w.Labels, w.Name, ""))
	}
	for _, s := range a.Detect.Services {
		out = append(out, "Services"+inWords(s.Labels, s.Name, s.PortName))
	}
	for _, p := range a.Detect.Pods {
		out = append(out, fmt.Sprintf("Services on port %d, in front of a container named %s", p.Ports[0], patternInWords(p.Container)))
	}
	return out
}

func inWords(labels map[string]string, name, portName string) string {
	var parts []string
	if len(labels) > 0 {
		parts = append(parts, "labelled "+ServiceMatch{Labels: labels}.selector())
	}
	if name != "" {
		parts = append(parts, "named "+patternInWords(name))
	}
	if portName != "" {
		parts = append(parts, "with a port named "+patternInWords(portName))
	}
	return " " + strings.Join(parts, ", ")
}

// patternInWords writes the simple patterns the Detect part of the catalog uses for people:
// "swfs-.*" is "swfs-…", "management|http-stats" is "management or http-stats".
func patternInWords(pattern string) string {
	return strings.Join(strings.Split(strings.NewReplacer(".*", "…", ".+", "…").Replace(pattern), "|"), " or ")
}
