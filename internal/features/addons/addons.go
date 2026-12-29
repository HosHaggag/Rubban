// Package addons is Rubban's built-in support for products that run in a cluster: a catalog that ships
// with Rubban (catalog.go), a scan that says which of them a cluster runs and what it found them by
// (detect.go), their web consoles and logins (consoles.go), and the few actions their kinds take
// (actions.go). GET /api/addons/catalog, /api/addons and /api/addons/consoles; POST
// /api/addons/console/credentials, /api/addons/console/open and /api/addons/action.
//
// The scan runs when a cluster is selected, so it is kept cheap: discovery, which the live layer has
// anyway, the metadata of Deployments, StatefulSets and DaemonSets, and the Services. It reads no pods,
// no Secrets and no Helm releases, and its answer is kept for five minutes.
package addons

import (
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/HosHaggag/rubban/internal/features/consolelogin"
)

// Addon is one product of the catalog.
type Addon struct {
	ID, Name, Category, Summary, Docs string

	Icon      string // a key of ICONS in ui/app.js; "" means "extensions"
	Page      string // a page the UI builds for it: "", "argocd", "rabbitmq" or "seaweedfs"
	Detect    Detect
	Resources []Resource
	Consoles  []Console
	Actions   []Action
}

// Detect says what a product is found by. Any one of them is enough.
type Detect struct {
	Resources []string        // found when any of these plural.group names is served
	Groups    []string        // found when any kind of one of these API groups is served
	Workloads []WorkloadMatch // Deployments, StatefulSets, DaemonSets, by metadata only
	Services  []ServiceMatch
	Pods      []PodMatch // looked at only when nothing above fits
}

// PodMatch matches a Service that says nothing by itself, by the pods behind it: one of its ports has
// one of these numbers (or leads to it), and a container has the product in its image or its name.
type PodMatch struct {
	Ports     []int
	Container string // a regular expression that matches the whole image or name
}

// WorkloadMatch matches a workload when every field that is set matches: each label has that value,
// and Name, a regular expression, matches the whole name. Only the labels in keptLabels can be asked for.
type WorkloadMatch struct {
	Labels map[string]string
	Name   string
}

// keptLabels are the labels of a workload the scan looks at; the rest of its metadata is dropped page
// by page.
var keptLabels = []string{
	"app.kubernetes.io/name", "app.kubernetes.io/instance", "app.kubernetes.io/component", "app.kubernetes.io/part-of", "app.kubernetes.io/version",
	"helm.sh/chart", "app",
}

// ServiceMatch matches a Service when every field that is set matches. Name and PortName are regular
// expressions matched against the whole string; Port is a port's number or numeric targetPort, and
// never enough by itself: anything can listen on 9090.
type ServiceMatch struct {
	Labels   map[string]string
	Name     string
	Port     int
	PortName string
}

// selector is the labels as a label selector, so that Services are asked for by label where the catalog
// knows one.
func (m ServiceMatch) selector() string {
	var parts []string
	for k, v := range m.Labels {
		parts = append(parts, k+"="+v)
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// Resource is a kind the add-on lists, or with AllOfGroup every kind of a group whose kinds are made
// by the user (Gatekeeper's constraints).
type Resource struct {
	Title, Name, Group string
	AllOfGroup         bool
}

// ID is the kind as plural.group, "" for a whole group.
func (r Resource) ID() string {
	if r.AllOfGroup {
		return ""
	}
	return r.Name + "." + r.Group
}

// Console is a web page of the product, reached through a port forward to its Service.
type Console struct {
	ID, Title string
	Service   ServiceMatch
	Also      []ServiceMatch      // other Services with the same page: a product's operator names them otherwise than its chart
	Scheme    string              // "http", "https" or "" (see schemeOf)
	Path      string              // where to start, "" means "/"
	Opens     string              // opensInside or opensInBrowser
	Login     *consolelogin.Login // nil: no login is known; inside Rubban it is also filled in
	ReadOnly  bool                // the proxy passes on GET and HEAD only
	Paths     []string            // path prefixes the proxy passes on, "/x$" for exactly /x; empty means all
	Note      string              // one plain sentence on the console bar
}

const (
	opensInside    = "inside"  // in Rubban's window, behind the console proxy
	opensInBrowser = "browser" // in the system browser, through a plain port forward
)

// services are the matches of the console, any one of which is enough.
func (c *Console) services() []ServiceMatch { return append([]ServiceMatch{c.Service}, c.Also...) }

// selectors are the label selectors the console's Services are asked for with: one for each set of
// labels its matches name, and only "", which is all of them, when a match names none.
func (c *Console) selectors() []string {
	var out []string
	for _, m := range c.services() {
		selector := m.selector()
		if selector == "" {
			return []string{""}
		}
		if !slices.Contains(out, selector) {
			out = append(out, selector)
		}
	}
	return out
}

// path is where the console starts.
func (c *Console) path() string {
	if c.Path == "" {
		return "/"
	}
	return c.Path
}

// signsIn reports whether Rubban fills in the console's sign-in page.
func (c *Console) signsIn() bool { return c.Opens == opensInside && c.Login != nil }

// Action is something a kind can be asked to do with one write.
type Action struct {
	ID, Label, Resource string // Resource is plural.group

	// When is "" for always, else a field of the object and the value it must have
	// ("spec.suspend=true"), or with a leading ! must not have. Fields are separated by dots; a name
	// that holds dots itself stands in brackets: "metadata.annotations[autoscaling.keda.sh/paused]=true".
	When   string
	Kind   string // actionMerge or actionCondition
	Patch  string // JSON; {now} is the time (RFC 3339), {epoch} Unix seconds
	Done   string // the toast: "Renewal requested."
	Danger bool
	Help   string
}

const (
	actionMerge     = "merge"     // Patch is a JSON merge patch
	actionCondition = "condition" // Patch is one entry of status.conditions
)

// body is what the action writes: its patch from the catalog with the time filled in.
func (a *Action) body(now time.Time) string {
	return strings.NewReplacer("{now}", now.UTC().Format(time.RFC3339), "{epoch}", strconv.FormatInt(now.Unix(), 10)).Replace(a.Patch)
}

// Categories in the order the Add-ons page shows them.
var Categories = []string{
	"GitOps and delivery", "Messaging and streaming", "Storage", "Databases", "Observability", "Networking and mesh",
	"Security and policy", "Certificates and secrets", "Autoscaling and scheduling", "Identity", "Backup", "Developer platform",
}

func addonByID(id string) *Addon {
	for i := range Catalog {
		if Catalog[i].ID == id {
			return &Catalog[i]
		}
	}
	return nil
}

func (a *Addon) console(id string) *Console {
	for i := range a.Consoles {
		if a.Consoles[i].ID == id {
			return &a.Consoles[i]
		}
	}
	return nil
}

func (a *Addon) action(id string) *Action {
	for i := range a.Actions {
		if a.Actions[i].ID == id {
			return &a.Actions[i]
		}
	}
	return nil
}

// matchers are the catalog's regular expressions, compiled once; the catalog test compiles them all.
var matchers = map[string]*regexp.Regexp{}

func init() {
	add := func(pattern string) {
		if pattern != "" && matchers[pattern] == nil {
			matchers[pattern] = regexp.MustCompile(`^(?:` + pattern + `)$`)
		}
	}
	for _, a := range Catalog {
		for _, w := range a.Detect.Workloads {
			add(w.Name)
		}
		for _, s := range a.Detect.Services {
			add(s.Name)
			add(s.PortName)
		}
		for _, p := range a.Detect.Pods {
			add(p.Container)
		}
		for _, c := range a.Consoles {
			for _, s := range c.services() {
				add(s.Name)
				add(s.PortName)
			}
		}
	}
}

// matches reports whether the whole string fits a pattern of the catalog; an empty pattern fits any.
func matches(pattern, s string) bool {
	return pattern == "" || matchers[pattern].MatchString(s)
}

// kinds builds a list of resources of one API group from pairs of plural and title.
func kinds(group string, pairs ...string) []Resource {
	out := make([]Resource, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, Resource{Name: pairs[i], Title: pairs[i+1], Group: group})
	}
	return out
}

func allKinds(lists ...[]Resource) []Resource {
	var out []Resource
	for _, l := range lists {
		out = append(out, l...)
	}
	return out
}

// patchActions builds the same action for several kinds; its id ends in the kind's plural.
func patchActions(a Action, resources ...string) []Action {
	out := make([]Action, 0, len(resources))
	for _, r := range resources {
		plural, _, _ := strings.Cut(r, ".")
		one := a
		one.ID, one.Resource, one.Kind = a.ID+"-"+plural, r, actionMerge
		out = append(out, one)
	}
	return out
}
