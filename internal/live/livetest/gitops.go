package livetest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// GitOps namespaces: Helm releases live in PlatformNamespace, Argo CD and its Applications in
// ArgoNamespace.
const (
	PlatformNamespace = "platform"
	ArgoNamespace     = "argocd"
	// ChartsPath is the chart repository the server serves when SeedGitOps ran:
	// <base>/_fakeapi/charts/index.yaml and one .tgz per chart version. `helm repo add` takes it, so
	// Upgrade and Install work without the internet. Requests to it are not recorded.
	ChartsPath = "/_fakeapi/charts/"
)

// HelmRevision is one stored revision of a release (a Secret sh.helm.release.v1.<name>.v<n>).
type HelmRevision struct {
	Chart, Version, AppVersion, Status, Description string
	Age                                             time.Duration
}

// HelmRelease is a release SeedGitOps stores, oldest revision first.
type HelmRelease struct {
	Name, Namespace string
	Revisions       []HelmRevision
}

// ArgoApp is an Application SeedGitOps stores.
type ArgoApp struct {
	Name, Namespace, Path, Revision, Sync, Health string
	Automated                                     bool
	History                                       int // entries in status.history
	OperationFailed                               string
}

// HelmReleases and ArgoApps are what SeedGitOps stores on a production-like server; the staging
// variant differs as GitOpsStagingDrift says.
var HelmReleases = []HelmRelease{
	{"ingress-nginx", PlatformNamespace, []HelmRevision{
		{"ingress-nginx", "4.11.1", "1.11.1", "superseded", "Install complete", 40 * 24 * time.Hour},
		{"ingress-nginx", "4.11.2", "1.11.2", "superseded", "Upgrade complete", 20 * 24 * time.Hour},
		{"ingress-nginx", "4.11.3", "1.11.3", "deployed", "Upgrade complete", 3 * 24 * time.Hour},
	}},
	{"cert-manager", PlatformNamespace, []HelmRevision{
		{"cert-manager", "1.16.1", "v1.16.1", "deployed", "Install complete", 30 * 24 * time.Hour},
	}},
	{"payments-api", PlatformNamespace, []HelmRevision{
		{"payments-api", "2.3.0", "2.3.0", "superseded", "Install complete", 10 * 24 * time.Hour},
		{"payments-api", "2.4.0", "2.4.0", "failed", `Upgrade "payments-api" failed: context deadline exceeded`, 2 * time.Hour},
	}},
}

var ArgoApps = []ArgoApp{
	{Name: "guestbook", Namespace: "ns-00", Path: "apps/guestbook", Revision: "main", Sync: "Synced", Health: "Healthy", Automated: true, History: 2},
	{Name: "storefront", Namespace: "ns-01", Path: "apps/storefront", Revision: "v1.8.0", Sync: "OutOfSync", Health: "Degraded", History: 3},
	{Name: "billing", Namespace: "ns-02", Path: "apps/billing", Revision: "main", Sync: "Unknown", Health: "Missing", History: 2,
		OperationFailed: "ComparisonError: rpc error: code = Unknown desc = authentication required"},
}

// GitOpsStagingDrift is what the staging variant changes: ingress-nginx one revision ahead on
// chart 4.12.0, no cert-manager, storefront on revision v1.9.0-rc.1, and an extra Application
// preview-env.
const GitOpsStagingDrift = "ingress-nginx 4.12.0 (revision 4), no cert-manager, storefront v1.9.0-rc.1, extra Application preview-env"

// ChartVersions are the charts the repository at ChartsPath serves.
var ChartVersions = map[string][]string{
	"ingress-nginx": {"4.11.1", "4.11.2", "4.11.3", "4.12.0"},
	"cert-manager":  {"1.16.1", "1.17.0"},
	"payments-api":  {"2.3.0", "2.4.0", "2.4.1"},
}

func gitopsData(staging bool) ([]HelmRelease, []ArgoApp) {
	releases := []HelmRelease{}
	for _, r := range HelmReleases {
		r.Revisions = append([]HelmRevision(nil), r.Revisions...)
		if staging && r.Name == "cert-manager" {
			continue
		}
		if staging && r.Name == "ingress-nginx" {
			r.Revisions[len(r.Revisions)-1].Status = "superseded"
			r.Revisions = append(r.Revisions, HelmRevision{"ingress-nginx", "4.12.0", "1.12.0", "deployed", "Upgrade complete", 26 * time.Hour})
		}
		releases = append(releases, r)
	}
	apps := append([]ArgoApp(nil), ArgoApps...)
	if staging {
		for i := range apps {
			if apps[i].Name == "storefront" {
				apps[i].Revision = "v1.9.0-rc.1"
			}
		}
		apps = append(apps, ArgoApp{Name: "preview-env", Namespace: "ns-03", Path: "apps/preview", Revision: "feature/checkout", Sync: "Synced", Health: "Progressing", Automated: true, History: 1})
	}
	return releases, apps
}

// SeedGitOps adds what Rubban's Helm and Argo CD views read: Helm release Secrets in the platform
// namespace (with the ConfigMap each release manages), the three Argo CD CRDs, an AppProject and
// Applications in the argocd namespace, and a chart repository at ChartsPath. staging applies
// GitOpsStagingDrift. Call after SeedCluster.
func SeedGitOps(s *Server, now time.Time, staging bool) {
	s.Register("applications", "Application", "argoproj.io", "v1alpha1", "Namespaced", []any{"get", "list", "watch", "create", "update", "patch", "delete"}, "app", "apps")
	s.Register("applicationsets", "ApplicationSet", "argoproj.io", "v1alpha1", "Namespaced", nil, "appset")
	s.Register("appprojects", "AppProject", "argoproj.io", "v1alpha1", "Namespaced", nil, "appproj")
	s.mu.Lock()
	s.charts = true
	s.mu.Unlock()
	ts := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339) }
	for _, ns := range []string{PlatformNamespace, ArgoNamespace} {
		s.seed(Object{"kind": "Namespace", "apiVersion": "v1", "metadata": Object{"name": ns, "uid": "uid-ns-" + ns, "creationTimestamp": "2026-10-01T08:00:00Z"}, "status": Object{"phase": "Active"}})
	}
	releases, apps := gitopsData(staging)
	for _, r := range releases {
		for i, rev := range r.Revisions {
			n := i + 1
			s.seed(Object{"kind": "Secret", "apiVersion": "v1", "type": "helm.sh/release.v1",
				"metadata": Object{"name": fmt.Sprintf("sh.helm.release.v1.%s.v%d", r.Name, n), "namespace": r.Namespace,
					"uid": fmt.Sprintf("uid-helm-%s-%d", r.Name, n), "creationTimestamp": ts(rev.Age),
					"labels": Object{"name": r.Name, "owner": "helm", "status": rev.Status, "version": fmt.Sprint(n)}},
				"data": Object{"release": helmReleaseData(r, n, rev, ts)}})
		}
		last := r.Revisions[len(r.Revisions)-1]
		s.seed(Object{"kind": "ConfigMap", "apiVersion": "v1",
			"metadata": Object{"name": r.Name + "-config", "namespace": r.Namespace, "uid": "uid-helm-cm-" + r.Name, "creationTimestamp": ts(r.Revisions[0].Age),
				"labels":      Object{"app.kubernetes.io/managed-by": "Helm", "app.kubernetes.io/instance": r.Name, "helm.sh/chart": last.Chart + "-" + last.Version},
				"annotations": Object{"meta.helm.sh/release-name": r.Name, "meta.helm.sh/release-namespace": r.Namespace}},
			"data": Object{"version": last.Version}})
	}
	for _, crd := range []struct{ plural, kind string }{{"applications", "Application"}, {"applicationsets", "ApplicationSet"}, {"appprojects", "AppProject"}} {
		s.seed(Object{"kind": "CustomResourceDefinition", "apiVersion": "apiextensions.k8s.io/v1",
			"metadata": Object{"name": crd.plural + ".argoproj.io", "uid": "uid-crd-" + crd.plural, "creationTimestamp": "2026-10-01T08:00:00Z"},
			"spec": Object{"group": "argoproj.io", "scope": "Namespaced", "names": Object{"plural": crd.plural, "kind": crd.kind},
				"versions": []any{Object{"name": "v1alpha1", "served": true, "storage": true}}}})
	}
	s.seed(Object{"kind": "AppProject", "apiVersion": "argoproj.io/v1alpha1",
		"metadata": Object{"name": "default", "namespace": ArgoNamespace, "uid": "uid-appproj-default", "creationTimestamp": "2026-10-01T08:00:00Z"},
		"spec":     Object{"description": "Default project", "sourceRepos": []any{"*"}, "destinations": []any{Object{"server": "*", "namespace": "*"}}}})
	for _, a := range apps {
		s.seed(argoApplication(a, ts))
	}
}

func argoApplication(a ArgoApp, ts func(time.Duration) string) Object {
	source := Object{"repoURL": "https://git.example.com/platform/deploy.git", "path": a.Path, "targetRevision": a.Revision}
	commit := func(i int) string {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s-%d", a.Name, i)))
		return hex.EncodeToString(sum[:20])
	}
	history := []any{}
	for i := 1; i <= a.History; i++ {
		age := time.Duration(a.History-i+1) * 24 * time.Hour
		history = append(history, Object{"id": i, "revision": commit(i), "deployedAt": ts(age), "deployStartedAt": ts(age + time.Minute), "source": source})
	}
	spec := Object{"project": "default", "source": source, "destination": Object{"server": "https://kubernetes.default.svc", "namespace": a.Namespace}}
	if a.Automated {
		spec["syncPolicy"] = Object{"automated": Object{"prune": true, "selfHeal": true}}
	}
	operation := Object{"phase": "Succeeded", "message": "successfully synced (all tasks run)", "startedAt": ts(25 * time.Hour), "finishedAt": ts(25*time.Hour - time.Minute),
		"operation": Object{"initiatedBy": Object{"automated": a.Automated}, "sync": Object{"revision": commit(a.History)}}, "syncResult": Object{"revision": commit(a.History), "source": source}}
	status := Object{"sync": Object{"status": a.Sync, "revision": commit(a.History), "comparedTo": Object{"source": source}},
		"health": Object{"status": a.Health}, "history": history, "reconciledAt": ts(2 * time.Minute), "sourceType": "Directory",
		"resources":      []any{Object{"group": "apps", "version": "v1", "kind": "Deployment", "namespace": a.Namespace, "name": a.Name, "status": a.Sync, "health": Object{"status": a.Health}}},
		"summary":        Object{"images": []any{"registry.example.com/" + a.Name + ":" + strings.TrimPrefix(a.Revision, "v")}},
		"operationState": operation}
	if a.OperationFailed != "" {
		operation["phase"] = "Error"
		operation["message"] = a.OperationFailed
		status["conditions"] = []any{Object{"type": "ComparisonError", "message": a.OperationFailed, "lastTransitionTime": ts(10 * time.Minute)}}
	}
	return Object{"kind": "Application", "apiVersion": "argoproj.io/v1alpha1",
		"metadata": Object{"name": a.Name, "namespace": ArgoNamespace, "uid": "uid-app-" + a.Name, "creationTimestamp": "2026-10-15T08:00:00Z",
			"finalizers": []any{"resources-finalizer.argocd.argoproj.io"}},
		"spec": spec, "status": status}
}

// helmManifest is what the chart's one template renders: the ConfigMap <release>-config.
func helmManifest(chart, release, namespace, version string) string {
	return fmt.Sprintf("---\n# Source: %s/templates/configmap.yaml\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: %s-config\n  namespace: %s\ndata:\n  version: %q\n", chart, release, namespace, version)
}

// helmReleaseData encodes a revision the way Helm's Secret driver stores it: JSON, gzip, base64
// (the driver's own), and the Secret's base64 on top.
func helmReleaseData(r HelmRelease, n int, rev HelmRevision, ts func(time.Duration) string) string {
	release := map[string]any{
		"name": r.Name, "namespace": r.Namespace, "version": n,
		"info": map[string]any{"first_deployed": ts(r.Revisions[0].Age), "last_deployed": ts(rev.Age), "deleted": "", "description": rev.Description, "status": rev.Status,
			"notes": fmt.Sprintf("%s %s is installed in %s.", r.Name, rev.Version, r.Namespace)},
		"chart": map[string]any{"metadata": map[string]any{"apiVersion": "v2", "name": rev.Chart, "version": rev.Version, "appVersion": rev.AppVersion, "description": "A chart for " + rev.Chart, "type": "application"},
			"templates": []any{}, "values": map[string]any{"replicaCount": 1, "image": map[string]any{"tag": rev.AppVersion}}},
		"config":   map[string]any{"replicaCount": 2},
		"manifest": helmManifest(rev.Chart, r.Name, r.Namespace, rev.Version),
	}
	data, _ := json.Marshal(release)
	var zipped bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	_, _ = zw.Write(data)
	_ = zw.Close()
	inner := base64.StdEncoding.EncodeToString(zipped.Bytes())
	return base64.StdEncoding.EncodeToString([]byte(inner))
}

// DecodeHelmRelease reverses helmReleaseData (the Secret's data.release value) for tests.
func DecodeHelmRelease(value string) (map[string]any, error) {
	inner, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil, err
	}
	zipped, err := base64.StdEncoding.DecodeString(string(inner))
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(bytes.NewReader(zipped))
	if err != nil {
		return nil, err
	}
	var out map[string]any
	err = json.NewDecoder(zr).Decode(&out)
	return out, err
}

// chartArchive builds <name>-<version>.tgz: Chart.yaml, values.yaml and the ConfigMap template.
func chartArchive(name, version string) []byte {
	files := []struct{ path, body string }{
		{"Chart.yaml", fmt.Sprintf("apiVersion: v2\nname: %s\nversion: %s\nappVersion: %q\ndescription: A chart for %s\ntype: application\n", name, version, version, name)},
		{"values.yaml", "replicaCount: 1\n"},
		{"templates/configmap.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-config\n  namespace: {{ .Release.Namespace }}\ndata:\n  version: {{ .Chart.Version | quote }}\n"},
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, f := range files {
		_ = tw.WriteHeader(&tar.Header{Name: name + "/" + f.path, Mode: 0o644, Size: int64(len(f.body)), ModTime: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(f.body))
	}
	_ = tw.Close()
	_ = zw.Close()
	return buf.Bytes()
}

// serveCharts answers the chart repository: index.yaml and the archives it lists.
func (s *Server) serveCharts(w http.ResponseWriter, r *http.Request) {
	file := strings.TrimPrefix(r.URL.Path, ChartsPath)
	if file == "index.yaml" {
		names := make([]string, 0, len(ChartVersions))
		for name := range ChartVersions {
			names = append(names, name)
		}
		sort.Strings(names)
		var b strings.Builder
		b.WriteString("apiVersion: v1\nentries:\n")
		for _, name := range names {
			fmt.Fprintf(&b, "  %s:\n", name)
			versions := ChartVersions[name]
			for i := len(versions) - 1; i >= 0; i-- {
				v := versions[i]
				sum := sha256.Sum256(chartArchive(name, v))
				fmt.Fprintf(&b, "  - apiVersion: v2\n    name: %s\n    version: %s\n    appVersion: %q\n    description: A chart for %s\n    created: \"2026-10-01T00:00:00Z\"\n    digest: %s\n    urls:\n    - %s%s-%s.tgz\n",
					name, v, v, name, hex.EncodeToString(sum[:]), s.URL+ChartsPath, name, v)
			}
		}
		b.WriteString("generated: \"2026-10-01T00:00:00Z\"\n")
		w.Header().Set("Content-Type", "application/x-yaml")
		_, _ = w.Write([]byte(b.String()))
		return
	}
	for name, versions := range ChartVersions {
		for _, v := range versions {
			if file == name+"-"+v+".tgz" {
				w.Header().Set("Content-Type", "application/gzip")
				_, _ = w.Write(chartArchive(name, v))
				return
			}
		}
	}
	http.NotFound(w, r)
}

// ArgoOperationDelay is how long the fake's stand-in for the Argo CD controller takes to finish an
// operation (sync, rollback) written to an Application.
var ArgoOperationDelay = 1500 * time.Millisecond

// completeArgoOperation plays the Argo CD controller for an operation written to an Application:
// after ArgoOperationDelay the operation is gone, status.operationState says Succeeded, and unless
// it was a dry run the application is Synced at the operation's revision with a new history entry.
// So a sync, then a rollback, then another sync work one after another, as on a real cluster.
func (s *Server) completeArgoOperation(namespace, name string) {
	time.Sleep(ArgoOperationDelay)
	s.mu.Lock()
	current, ok := s.store["Application/"+namespace+"/"+name]
	if ok {
		current = deepCopy(current)
	}
	s.mu.Unlock()
	if !ok || current["operation"] == nil {
		return
	}
	op, _ := current["operation"].(Object)
	delete(current, "operation")
	status, _ := current["status"].(Object)
	if status == nil {
		status = Object{}
		current["status"] = status
	}
	now := time.Now().UTC().Format(time.RFC3339)
	sync, _ := op["sync"].(Object)
	syncStatus, _ := status["sync"].(Object)
	revision, _ := sync["revision"].(string)
	if revision == "" && syncStatus != nil {
		revision, _ = syncStatus["revision"].(string)
	}
	status["operationState"] = Object{"phase": "Succeeded", "message": "successfully synced (all tasks run)", "startedAt": now, "finishedAt": now, "operation": op, "syncResult": Object{"revision": revision}}
	if dry, _ := sync["dryRun"].(bool); !dry {
		if syncStatus == nil {
			syncStatus = Object{}
			status["sync"] = syncStatus
		}
		syncStatus["status"] = "Synced"
		syncStatus["revision"] = revision
		history, _ := status["history"].([]any)
		next := int64(0)
		for _, h := range history { // numbers are float64 after deepCopy
			if id, ok := h.(Object)["id"].(float64); ok && int64(id) > next {
				next = int64(id)
			}
		}
		spec, _ := current["spec"].(Object)
		status["history"] = append(history, Object{"id": next + 1, "revision": revision, "deployedAt": now, "deployStartedAt": now, "source": spec["source"]})
	}
	s.Put("MODIFIED", current)
}
