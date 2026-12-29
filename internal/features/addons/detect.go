package addons

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/features/consolelogin"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
)

const (
	pageSize = 500
	maxPages = 40 // of one kind: 20,000 workloads
)

// readTimeout bounds one reading: the served kinds, the Services, one kind of workload (a variable
// for the tests).
var readTimeout = 10 * time.Second

// Scanner is what the scan needs from the server.
type Scanner interface {
	server.Cluster
	server.Served
	server.LiveAPI
	server.Lifecycle
}

// workload is what is kept of a Deployment, StatefulSet or DaemonSet.
type workload struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	labels    map[string]string
}

// finding is what the scan knows of an add-on it found.
type finding struct {
	Evidence   []string       `json:"evidence"`
	Namespaces []string       `json:"namespaces"`
	Version    string         `json:"version"`
	Workloads  []workload     `json:"workloads"`
	Consoles   map[string]int `json:"consoles"` // console id -> instances, as the console list groups them
}

// --- the readings ----------------------------------------------------------------------------

var (
	workloadKinds = []struct{ kind, plural, title string }{
		{"Deployment", "deployments", "Deployments"}, {"StatefulSet", "statefulsets", "StatefulSets"}, {"DaemonSet", "daemonsets", "DaemonSets"},
	}
	errSlow = errors.New("no answer in time")
)

// reading is one source of the scan and what became of it.
type reading struct {
	title   string // "Services", "Deployments" …; "" for the served kinds
	do      func(ctx context.Context, namespace string) error
	err     error
	refused bool // all namespaces may not be listed; err is then how the one namespace went
}

// scanCluster makes the readings side by side, looks again in the one namespace where all of them are
// refused, and matches the catalog against what came back. What could not be read is a note and the
// rest counts; credentials that no longer work, and a cluster that answered nothing at all, are an error.
func scanCluster(ctx context.Context, b Scanner, kubeContext, namespace string) (*scan, error) {
	var served map[string]bool
	var services []kobj.Obj
	workloads := make([][]workload, len(workloadKinds))
	more := make([]bool, len(workloadKinds))
	readings := []*reading{
		{do: func(ctx context.Context, _ string) (err error) {
			served, err = b.ServedResources(ctx, kubeContext)
			return err
		}},
		{title: "Services", do: func(ctx context.Context, namespace string) error {
			list, err := b.ListObjects(ctx, kubeContext, "services", namespace, server.ListOptions{})
			for _, item := range kobj.ListOf(list["items"]) {
				if s := kobj.ObjOf(item); s != nil {
					services = append(services, s)
				}
			}
			return err
		}},
	}
	live := b.LiveReady() // without it a list of workloads comes whole, not as metadata
	if live {
		for i, k := range workloadKinds {
			readings = append(readings, &reading{title: k.title, do: func(ctx context.Context, namespace string) (err error) {
				workloads[i], more[i], err = readWorkloads(ctx, b, kubeContext, k.kind, k.plural, namespace)
				return err
			}})
		}
	}
	var wg sync.WaitGroup
	for _, r := range readings {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.read(ctx, "*")
			if r.title != "" && refused(r.err) {
				r.refused = true
				if namespace != "" && namespace != "*" {
					r.read(ctx, namespace)
				}
			}
		}()
	}
	wg.Wait()

	result := &scan{}
	if err := result.report(readings, namespace); err != nil {
		return nil, err
	}
	for i, k := range workloadKinds {
		if more[i] {
			result.note("This cluster has more than %d %s. The ones after that were not looked at.", maxPages*pageSize, k.title)
		}
	}
	if !live {
		result.note("Workloads were not read, because this session has no live connection to the cluster. Add-ons known by their workloads only may be missing.")
	}
	result.Found = match(served, slices.Concat(workloads...), services)
	for i := range Catalog {
		if a := &Catalog[i]; result.Found[a.ID] == nil && len(a.Detect.Pods) > 0 {
			if f := result.findByPods(ctx, b, kubeContext, a, services); f != nil {
				result.Found[a.ID] = f
			}
		}
	}
	sort.Strings(result.Notes)
	return result, nil
}

// findByPods looks for an add-on in the pods behind the Services that have its port, nil when none runs
// it. One reading that fails is a note, unless another one finds it.
func (s *scan) findByPods(ctx context.Context, b server.Cluster, kubeContext string, a *Addon, services []kobj.Obj) *finding {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	f := &finding{Workloads: []workload{}, Consoles: map[string]int{}}
	failed, unread := "", false
	for _, m := range a.Detect.Pods {
		var candidates []consolelogin.Endpoint
		for _, service := range services {
			if e := (consolelogin.Endpoint{Service: service}); m.hasPort(service) && e.Selector() != "" {
				candidates = append(candidates, e)
			}
		}
		for _, e := range consolelogin.OnePerSelector(candidates) {
			meta := kobj.ObjOf(e.Service["metadata"])
			name, namespace := kobj.StrOf(meta["name"]), kobj.StrOf(meta["namespace"])
			list, err := b.ListObjects(ctx, kubeContext, "pods", namespace, server.ListOptions{LabelSelector: e.Selector()})
			if err != nil {
				if ctx.Err() != nil {
					err = errSlow
				}
				unread = unread || !refused(err)
				if failed == "" {
					failed = fmt.Sprintf("The pods behind Service %s in %s could not be read, so %s may be missing: %s", name, namespace, a.Name, s.reason(err, int(readTimeout.Seconds())))
				}
				continue
			}
			if slices.ContainsFunc(kobj.ListOf(list["items"]), func(pod any) bool { return m.runsIn(kobj.ObjOf(pod)) }) {
				f.Evidence = append(f.Evidence, fmt.Sprintf("Service %s in %s", name, namespace))
				f.Namespaces = append(f.Namespaces, namespace)
			}
		}
	}
	if len(f.Evidence) == 0 {
		if failed != "" {
			s.note("%s", failed)
			s.retry = true
			s.Unread = s.Unread || unread
		}
		return nil
	}
	f.Evidence = evidence(5, f.Evidence)
	slices.Sort(f.Namespaces)
	f.Namespaces = slices.Compact(f.Namespaces)
	return f
}

func (r *reading) read(ctx context.Context, namespace string) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	if r.err = r.do(ctx, namespace); r.err != nil && ctx.Err() != nil {
		r.err = errSlow
	}
}

func (s *scan) note(format string, args ...any) {
	s.Partial = true
	s.Notes = append(s.Notes, fmt.Sprintf(format, args...))
}

// report writes down what could not be read.
func (s *scan) report(readings []*reading, namespace string) error {
	s.Notes, s.everywhere = []string{}, true
	var slow, notAllowed []string
	var failed error
	answered, elsewhere := false, false
	seconds := int(readTimeout.Seconds())
	for _, r := range readings {
		if isCredentials(r.err) {
			return r.err
		}
		switch {
		case r.refused: // a refusal is an answer
			answered, elsewhere = true, elsewhere || r.err == nil
			notAllowed = append(notAllowed, r.title)
		case r.err == nil:
			answered = true
		case r.err == errSlow && r.title != "":
			slow = append(slow, r.title)
		case r.title == "":
			s.note("The kinds this cluster serves could not be read, so add-ons known by their kinds may be missing: %s", s.reason(r.err, seconds))
		default:
			s.note("%s could not be read, so add-ons known by their %s may be missing: %s", r.title, r.title, s.reason(r.err, seconds))
		}
		if r.err != nil {
			s.retry = true
			s.Unread = s.Unread || !refused(r.err)
			if failed == nil || failed == errSlow {
				failed = r.err
			}
		}
	}
	if !answered {
		if failed == errSlow {
			return apierr.New(fmt.Sprintf("The cluster did not answer in %d seconds.", seconds), 504)
		}
		return failed
	}
	if len(slow) == 1 {
		s.note("%s did not answer in %d s, so add-ons known by their %s may be missing.", slow[0], seconds, slow[0])
	} else if len(slow) > 1 {
		s.note("%s did not answer in %d s, so add-ons known by them may be missing.", listed(slow), seconds)
	}
	if len(notAllowed) == 0 {
		return nil
	}
	s.everywhere, s.retry = false, true
	services := slices.Contains(notAllowed, "Services")
	if notAllowed = slices.DeleteFunc(notAllowed, func(what string) bool { return what == "Services" }); len(notAllowed) == len(workloadKinds) {
		notAllowed = []string{"workloads"}
	}
	if services {
		notAllowed = append(notAllowed, "Services")
	}
	if elsewhere {
		s.Scope = namespace
		s.note("Rubban may not list %s in all namespaces with this sign-in, so it looked in namespace %s and at the kinds the cluster serves. A product that runs elsewhere is not listed: add it from Everything else.", listed(notAllowed), namespace)
	} else {
		s.note("Rubban may not list %s with this sign-in, so it looked at the kinds the cluster serves. A product without kinds of its own is not listed: add it from Everything else.", listed(notAllowed))
	}
	return nil
}

func (s *scan) reason(err error, seconds int) string {
	if err == errSlow {
		return fmt.Sprintf("no answer in %d s", seconds)
	}
	return apierr.FirstLine(apierr.ShortError(err))
}

// listed joins names the way a sentence does: "a", "a and b", "a, b and c".
func listed(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// refused reports an RBAC refusal: a 403 through the live layer, or kubectl's "(Forbidden)".
func refused(err error) bool {
	return err != nil && (apierr.StatusOf(err) == 403 || strings.Contains(err.Error(), "(Forbidden)"))
}

func isCredentials(err error) bool {
	var p *apierr.Problem
	return errors.As(err, &p) && p.Code == "credentials"
}

// readWorkloads lists one kind page by page, as metadata only, and keeps of each page what matching
// needs before it asks for the next. more says that it stopped before the last page. The pages read
// before an error are returned with it: a product seen on them runs, whatever the rest holds.
func readWorkloads(ctx context.Context, b server.Cluster, kubeContext, kind, plural, namespace string) (out []workload, more bool, err error) {
	path := "/apis/apps/v1/"
	if namespace != "*" {
		path += "namespaces/" + url.PathEscape(namespace) + "/"
	}
	path += fmt.Sprintf("%s?limit=%d", plural, pageSize)
	next := ""
	for range maxPages {
		page := path
		if next != "" {
			page += "&continue=" + url.QueryEscape(next)
		}
		v, err := b.RawGet(ctx, kubeContext, page, server.RawOptions{Accept: server.MetadataOnlyAccept, TimeoutMs: int(readTimeout / time.Millisecond)})
		if err != nil {
			return out, false, err
		}
		list := kobj.ObjOf(v)
		for _, item := range kobj.ListOf(list["items"]) {
			meta := kobj.ObjOf(kobj.ObjOf(item)["metadata"])
			out = append(out, workload{Kind: kind, Namespace: kobj.StrOf(meta["namespace"]), Name: kobj.StrOf(meta["name"]), labels: labelsOf(meta)})
		}
		if next = kobj.StrOf(kobj.ObjOf(list["metadata"])["continue"]); next == "" {
			return out, false, nil
		}
	}
	return out, true, nil
}

// labelsOf keeps the labels of an object that matching looks at.
func labelsOf(meta kobj.Obj) map[string]string {
	out := map[string]string{}
	for _, key := range keptLabels {
		if value := kobj.StrOf(kobj.ObjOf(meta["labels"])[key]); value != "" {
			out[key] = value
		}
	}
	return out
}

// --- matching --------------------------------------------------------------------------------

func (m WorkloadMatch) matches(w workload) bool {
	for k, v := range m.Labels {
		if w.labels[k] != v {
			return false
		}
	}
	return matches(m.Name, w.Name)
}

// hasPort reports whether a Service has one of the ports; runsIn whether a pod has the container.
func (m PodMatch) hasPort(service kobj.Obj) bool {
	return slices.ContainsFunc(kobj.ListOf(kobj.ObjOf(service["spec"])["ports"]), func(item any) bool {
		p := kobj.ObjOf(item)
		return slices.ContainsFunc(m.Ports, func(n int) bool { return consolelogin.IsInt(p["port"], n) || consolelogin.IsInt(p["targetPort"], n) })
	})
}

func (m PodMatch) runsIn(pod kobj.Obj) bool {
	return slices.ContainsFunc(kobj.ListOf(kobj.ObjOf(pod["spec"])["containers"]), func(item any) bool {
		c := kobj.ObjOf(item)
		return matches(m.Container, kobj.StrOf(c["image"])) || matches(m.Container, kobj.StrOf(c["name"]))
	})
}

// matches reports whether a Service fits, and which of its ports does (nil when the match asks for
// none).
func (m ServiceMatch) matches(service kobj.Obj) (port kobj.Obj, ok bool) {
	meta := kobj.ObjOf(service["metadata"])
	for k, v := range m.Labels {
		if kobj.StrOf(kobj.ObjOf(meta["labels"])[k]) != v {
			return nil, false
		}
	}
	if !matches(m.Name, kobj.StrOf(meta["name"])) {
		return nil, false
	}
	if m.Port == 0 && m.PortName == "" {
		return nil, true
	}
	for _, item := range kobj.ListOf(kobj.ObjOf(service["spec"])["ports"]) {
		p := kobj.ObjOf(item)
		if p == nil || !matches(m.PortName, kobj.StrOf(p["name"])) {
			continue
		}
		if m.Port != 0 && !consolelogin.IsInt(p["port"], m.Port) && !consolelogin.IsInt(p["targetPort"], m.Port) {
			continue
		}
		// A product that serves both sends the browser from http to https.
		if port == nil || (schemeOf(port) == "http" && schemeOf(p) == "https") {
			port = p
		}
	}
	return port, port != nil
}

// schemeOf is what a Service port speaks: https when it is 443, or when its name or its appProtocol
// says so.
func schemeOf(port kobj.Obj) string {
	name := strings.ToLower(kobj.StrOf(port["name"]))
	if consolelogin.IsInt(port["port"], 443) || strings.Contains(name, "https") || strings.Contains(name, "tls") || strings.EqualFold(kobj.StrOf(port["appProtocol"]), "https") {
		return "https"
	}
	return "http"
}

// match looks for every add-on of the catalog in what the cluster runs.
func match(served map[string]bool, workloads []workload, services []kobj.Obj) map[string]*finding {
	groups := map[string]int{} // API group -> kinds served
	for id := range served {
		if _, group, ok := strings.Cut(id, "."); ok {
			groups[group]++
		}
	}
	slices.SortFunc(workloads, func(a, b workload) int {
		return slices.Compare([]string{a.Namespace, a.Name, a.Kind}, []string{b.Namespace, b.Name, b.Kind})
	})
	found := map[string]*finding{}
	for i := range Catalog {
		if f := Catalog[i].find(served, groups, workloads, services); f != nil {
			found[Catalog[i].ID] = f
		}
	}
	return found
}

// find is what the scan says about one add-on, nil when there is no sign of it.
func (a *Addon) find(served map[string]bool, groups map[string]int, workloads []workload, services []kobj.Obj) *finding {
	var kinds, runs, answers []string // the evidence, the strongest first
	for _, group := range a.Detect.Groups {
		if n := groups[group]; n == 1 {
			kinds = append(kinds, "API group "+group+", 1 kind")
		} else if n > 1 {
			kinds = append(kinds, fmt.Sprintf("API group %s, %d kinds", group, n))
		}
	}
	for _, id := range a.Detect.Resources {
		if served[id] {
			kinds = append(kinds, "Kind "+id)
		}
	}
	f := &finding{Workloads: []workload{}, Consoles: map[string]int{}}
	namespaces := map[string]bool{}
	for _, w := range workloads {
		if !slices.ContainsFunc(a.Detect.Workloads, func(m WorkloadMatch) bool { return m.matches(w) }) {
			continue
		}
		f.Workloads = append(f.Workloads, w)
		namespaces[w.Namespace] = true
		runs = append(runs, fmt.Sprintf("%s %s in %s", w.Kind, w.Name, w.Namespace))
		if f.Version == "" {
			f.Version = w.version()
		}
	}
	for _, service := range services {
		if !slices.ContainsFunc(a.Detect.Services, func(m ServiceMatch) bool { _, ok := m.matches(service); return ok }) {
			continue
		}
		meta := kobj.ObjOf(service["metadata"])
		namespaces[kobj.StrOf(meta["namespace"])] = true
		answers = append(answers, fmt.Sprintf("Service %s in %s", kobj.StrOf(meta["name"]), kobj.StrOf(meta["namespace"])))
	}
	f.Evidence = evidence(5, kinds, runs, answers)
	if len(f.Evidence) == 0 {
		return nil
	}
	f.Namespaces = make([]string, 0, len(namespaces))
	for ns := range namespaces {
		f.Namespaces = append(f.Namespaces, ns)
	}
	sort.Strings(f.Namespaces)
	for i := range a.Consoles {
		if n := len(a.Consoles[i].endpoints(services)); n > 0 {
			f.Consoles[a.Consoles[i].ID] = n
		}
	}
	return f
}

// evidence takes at most n lines from the lists, the earlier lists first, and sorts them.
func evidence(n int, lists ...[]string) []string {
	var out []string
	for _, list := range lists {
		sort.Strings(list)
		out = append(out, list...)
	}
	out = out[:min(len(out), n)]
	sort.Strings(out)
	return out
}

var chartVersionRE = regexp.MustCompile(`-(v?\d+\.\d+.*)$`)

// version is the app.kubernetes.io/version label, else the version at the end of helm.sh/chart
// ("seaweedfs-4.59.0"), else "".
func (w workload) version() string {
	if v := w.labels["app.kubernetes.io/version"]; v != "" {
		return v
	}
	if m := chartVersionRE.FindStringSubmatch(w.labels["helm.sh/chart"]); m != nil {
		return m[1]
	}
	return ""
}

// endpoint is a Service as the console sees it, when it serves the console at all.
func (c *Console) endpoint(service kobj.Obj) (e consolelogin.Endpoint, targetPort any, ok bool) {
	var port kobj.Obj
	for _, m := range c.services() {
		if port, ok = m.matches(service); ok {
			break
		}
	}
	if port == nil {
		return e, nil, false
	}
	e = consolelogin.Endpoint{Service: service, PortName: kobj.StrOf(port["name"]), Scheme: c.Scheme}
	e.Port, _ = consolelogin.Int(port["port"])
	if e.Scheme == "" {
		e.Scheme = schemeOf(port)
	}
	if targetPort = port["targetPort"]; targetPort == nil {
		targetPort = port["port"]
	}
	return e, targetPort, true
}

// endpoints lists the Services that serve a console, one for each set of pods and the regular one
// before its headless twin. A headless Service also gives way to a regular one that selects some of
// its pods: the Prometheus Operator puts prometheus-operated in front of every Prometheus of a
// namespace, and its chart one more Service in front of each.
func (c *Console) endpoints(services []kobj.Obj) []consolelogin.Endpoint {
	var all []consolelogin.Endpoint
	for _, service := range services {
		if e, _, ok := c.endpoint(service); ok {
			all = append(all, e)
		}
	}
	all = consolelogin.OnePerSelector(all)
	return slices.DeleteFunc(slices.Clone(all), func(e consolelogin.Endpoint) bool {
		return e.Headless() && slices.ContainsFunc(all, func(other consolelogin.Endpoint) bool { return !other.Headless() && selectsPartOf(other, e) })
	})
}

// selectsPartOf reports whether every pod a selects is one b selects too, by their selectors.
func selectsPartOf(a, b consolelogin.Endpoint) bool {
	of := func(e consolelogin.Endpoint) (string, kobj.Obj) {
		return kobj.StrOf(kobj.ObjOf(e.Service["metadata"])["namespace"]), kobj.ObjOf(kobj.ObjOf(e.Service["spec"])["selector"])
	}
	nsA, narrow := of(a)
	nsB, wide := of(b)
	if nsA != nsB || len(wide) == 0 {
		return false
	}
	for k, v := range wide {
		if narrow[k] != v {
			return false
		}
	}
	return true
}
