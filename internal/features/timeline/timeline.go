// Package timeline serves the two change-timeline sources the live feeds do not carry:
// /api/timeline/config (ConfigMap and Secret write times, metadata only) and /api/timeline/helm
// (the revision history of every release in scope).
package timeline

import (
	"context"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/textutil"
	"github.com/HosHaggag/rubban/internal/validate"
)

// The change timeline (ui/timeline.js) builds most of its entries from the live feeds the UI already
// watches. Two sources are not in those feeds and are read here, both read-only:
//
//   - /api/timeline/config: when ConfigMaps and Secrets were created and last written, per writer. The
//     live layer strips metadata.managedFields from lists, so this asks the API server for metadata only
//     (PartialObjectMetadataList) and returns names and times. Secret values are never requested through
//     the live layer and never returned on any path.
//   - /api/timeline/helm: the revision history of every Helm release in scope, in one call.

const (
	timelineHelmReleases    = 40 // releases whose history is read, newest first
	timelineHelmRevisions   = 10 // revisions per release
	timelineHelmConcurrency = 6
)

// backend is what the two routes need from the server: raw API reads, the tool table and helm.
type backend interface {
	server.Cluster
	server.Tools
	server.Helm
}

func init() {
	server.RegisterRoutes(func(b *server.Backend, q *server.Request) (any, int, bool, error) {
		if q.Method != "GET" {
			return nil, 0, false, nil
		}
		switch q.Route {
		case "/api/timeline/config":
			v, err := routeTimelineConfig(b, q)
			return v, 200, true, err
		case "/api/timeline/helm":
			v, err := routeTimelineHelm(b, q)
			return v, 200, true, err
		}
		return nil, 0, false, nil
	})
}

// pathEscape escapes one URL path segment like encodeURIComponent.
func pathEscape(s string) string { return strings.ReplaceAll(url.PathEscape(s), "+", "%2B") }

// configWrite is one managedFields entry reduced to who wrote the object, how and when.
type configWrite struct {
	Time        string `json:"time"`
	Manager     string `json:"manager"`
	Operation   string `json:"operation"`
	Subresource string `json:"subresource,omitempty"`
}

// configEntry is what the timeline learns about one ConfigMap or Secret: never its data.
type configEntry struct {
	Kind      string        `json:"kind"`
	Namespace string        `json:"namespace"`
	Name      string        `json:"name"`
	UID       string        `json:"uid,omitempty"`
	Created   string        `json:"created,omitempty"`
	Owner     string        `json:"owner,omitempty"` // "Kind/name" of the controlling owner
	Writes    []configWrite `json:"writes"`
}

// configEntries reduces a (metadata-only or full) list to names, owners and write times.
func configEntries(kind string, list any) []configEntry {
	out := []configEntry{}
	for _, it := range kobj.ListOf(kobj.ObjOf(list)["items"]) {
		meta := kobj.ObjOf(kobj.ObjOf(it)["metadata"])
		name := kobj.StrOf(meta["name"])
		if name == "" {
			continue
		}
		entry := configEntry{Kind: kind, Namespace: kobj.StrOf(meta["namespace"]), Name: name, UID: kobj.StrOf(meta["uid"]), Created: kobj.StrOf(meta["creationTimestamp"]), Writes: []configWrite{}}
		for _, ref := range kobj.ListOf(meta["ownerReferences"]) {
			r := kobj.ObjOf(ref)
			if entry.Owner == "" || r["controller"] == true {
				entry.Owner = kobj.StrOf(r["kind"]) + "/" + kobj.StrOf(r["name"])
			}
		}
		for _, field := range kobj.ListOf(meta["managedFields"]) {
			f := kobj.ObjOf(field)
			if t := kobj.StrOf(f["time"]); t != "" {
				entry.Writes = append(entry.Writes, configWrite{Time: t, Manager: textutil.FirstChars(kobj.StrOf(f["manager"]), 120), Operation: kobj.StrOf(f["operation"]), Subresource: kobj.StrOf(f["subresource"])})
			}
		}
		sort.Slice(entry.Writes, func(i, j int) bool { return entry.Writes[i].Time < entry.Writes[j].Time })
		out = append(out, entry)
	}
	return out
}

func routeTimelineConfig(b server.Cluster, q *server.Request) (any, error) {
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, err
	}
	namespace, err := validate.Namespace(q.Q("namespace"), true)
	if err != nil {
		return nil, err
	}
	scope := ""
	if namespace != "" && namespace != "*" {
		scope = "/namespaces/" + pathEscape(namespace)
	}
	kinds := []struct{ kind, plural string }{{"ConfigMap", "configmaps"}, {"Secret", "secrets"}}
	lists := make([]any, len(kinds))
	errs := make([]error, len(kinds))
	var wg sync.WaitGroup
	for i, k := range kinds {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lists[i], errs[i] = metadataList(q.Ctx, b, kubeContext, "/api/v1"+scope+"/"+k.plural)
		}()
	}
	wg.Wait()
	items := []configEntry{}
	warnings := []string{}
	for i, k := range kinds {
		if errs[i] != nil {
			// A user who may not list Secrets still gets the ConfigMaps, and the reason.
			warnings = append(warnings, k.kind+"s: "+apierr.ShortError(errs[i]))
			continue
		}
		items = append(items, configEntries(k.kind, lists[i])...)
	}
	if len(warnings) == len(kinds) {
		return nil, errs[0]
	}
	return kobj.Obj{"items": items, "warnings": warnings}, nil
}

// metadataList lists an API collection as PartialObjectMetadata, so object bodies (Secret data
// included) never leave the API server. The kubectl fallback cannot ask for that and reads the full
// list, which configEntries reduces to metadata before anything is returned.
func metadataList(ctx context.Context, c server.Cluster, kubeContext, apiPath string) (any, error) {
	return c.RawGet(ctx, kubeContext, apiPath, server.RawOptions{Accept: server.MetadataOnlyAccept})
}

// helmRevision is one entry of `helm history`.
type helmRevision struct {
	Revision    int64  `json:"revision"`
	Updated     string `json:"updated"`
	Status      string `json:"status"`
	Chart       string `json:"chart"`
	AppVersion  string `json:"appVersion"`
	Description string `json:"description"`
}

type helmTimelineRelease struct {
	Name      string         `json:"name"`
	Namespace string         `json:"namespace"`
	Chart     string         `json:"chart"`
	Status    string         `json:"status"`
	Updated   string         `json:"updated"`
	History   []helmRevision `json:"history"`
	Error     string         `json:"error,omitempty"`
}

func routeTimelineHelm(b backend, q *server.Request) (any, error) {
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, err
	}
	nsArgs, err := validate.NamespaceArgs(q.Q("namespace"), true)
	if err != nil {
		return nil, err
	}
	empty := func(warning string) kobj.Obj {
		return kobj.Obj{"releases": []helmTimelineRelease{}, "warnings": []string{warning}, "truncated": false}
	}
	if _, err := b.RequireTool("helm"); err != nil {
		return empty("Helm is not installed, so Helm releases are not on the timeline."), nil
	}
	res, err := b.Helm(q.Ctx, append([]string{"list", "--all", "--output=json", "--kube-context=" + kubeContext}, nsArgs...), server.RunOptions{})
	if err != nil {
		return empty("Helm releases: " + apierr.ShortError(err)), nil
	}
	parsed, err := kobj.ParseJSON(res.Stdout, "Helm")
	if err != nil {
		return nil, err
	}
	releases := []helmTimelineRelease{}
	for _, it := range kobj.ListOf(parsed) {
		r := kobj.ObjOf(it)
		name, namespace := kobj.StrOf(r["name"]), kobj.StrOf(r["namespace"])
		if _, err := validate.Name(name, "release name"); err != nil {
			continue
		}
		if ns, err := validate.Namespace(namespace, false); err != nil || ns == "" {
			continue
		}
		releases = append(releases, helmTimelineRelease{Name: name, Namespace: namespace, Chart: kobj.StrOf(r["chart"]), Status: kobj.StrOf(r["status"]), Updated: kobj.StrOf(r["updated"]), History: []helmRevision{}})
	}
	// Newest first; Helm's "updated" text sorts by time within one zone, which is what one cluster's
	// list carries.
	sort.SliceStable(releases, func(i, j int) bool { return releases[i].Updated > releases[j].Updated })
	truncated := len(releases) > timelineHelmReleases
	if truncated {
		releases = releases[:timelineHelmReleases]
	}
	sem := make(chan struct{}, timelineHelmConcurrency)
	var wg sync.WaitGroup
	for i := range releases {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			rel := &releases[i]
			res, err := b.Helm(q.Ctx, []string{"history", rel.Name, "--kube-context=" + kubeContext, "--namespace=" + rel.Namespace, "--max=" + strconv.Itoa(timelineHelmRevisions), "--output=json"}, server.RunOptions{})
			if err != nil {
				rel.Error = apierr.ShortError(err)
				return
			}
			history, err := kobj.ParseJSON(res.Stdout, "Helm")
			if err != nil {
				rel.Error = apierr.ShortError(err)
				return
			}
			for _, h := range kobj.ListOf(history) {
				m := kobj.ObjOf(h)
				rel.History = append(rel.History, helmRevision{Revision: int64OfAny(m["revision"]), Updated: kobj.StrOf(m["updated"]), Status: kobj.StrOf(m["status"]), Chart: kobj.StrOf(m["chart"]), AppVersion: kobj.StrOf(m["app_version"]), Description: textutil.FirstChars(kobj.StrOf(m["description"]), 300)})
			}
		}()
	}
	wg.Wait()
	warnings := []string{}
	for _, rel := range releases {
		if rel.Error != "" {
			warnings = append(warnings, rel.Namespace+"/"+rel.Name+": "+rel.Error)
		}
	}
	if truncated {
		warnings = append(warnings, "Only the "+strconv.Itoa(timelineHelmReleases)+" most recently updated Helm releases are on the timeline.")
	}
	return kobj.Obj{"releases": releases, "warnings": warnings, "truncated": truncated}, nil
}

func int64OfAny(v any) int64 {
	switch n := v.(type) {
	case json.Number:
		i, _ := n.Int64()
		return i
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case string:
		var out int64
		for _, c := range strings.TrimSpace(n) {
			if c < '0' || c > '9' {
				return 0
			}
			out = out*10 + int64(c-'0')
		}
		return out
	}
	return 0
}
