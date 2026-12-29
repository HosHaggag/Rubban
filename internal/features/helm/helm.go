// Package helm serves the Helm pages: releases, charts, one chart, one release, and the
// install, upgrade, rollback, uninstall and repository actions under /api/helm.
package helm

import (
	"errors"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/textutil"
	"github.com/HosHaggag/rubban/internal/validate"
	"gopkg.in/yaml.v3"
)

func init() {
	server.RegisterRoutes(func(b *server.Backend, q *server.Request) (any, int, bool, error) {
		var (
			v      any
			status = 200
			err    error
		)
		switch {
		case q.Method == "GET" && q.Route == "/api/helm":
			v, err = routeHelmList(b, q)
		case q.Method == "GET" && q.Route == "/api/helm/charts":
			v, err = routeHelmCharts(b, q)
		case q.Method == "GET" && q.Route == "/api/helm/chart":
			v, err = routeHelmChart(b, q)
		case q.Method == "GET" && q.Route == "/api/helm/release":
			v, err = routeHelmRelease(b, q)
		case q.Method == "POST" && q.Route == "/api/helm":
			v, err = helmMutation(b, q)
		default:
			return nil, 0, false, nil
		}
		return v, status, true, err
	})
}

var (
	noRepositoriesRE = regexp.MustCompile(`(?i)no repositories`)
	chartRefRE       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)
	manifestSplitRE  = regexp.MustCompile(`(?m)^---[ \t]*$`)
)

// Helm gives each hook of a chart five minutes (its --timeout, on Helm 3 and 4) and marks the release
// failed when one takes longer. Stopping helm from outside before it gets there leaves the release
// pending where helm cannot be asked to stop (Windows), and Helm then refuses the next upgrade. So the
// limit on a command that runs hooks leaves room for many of them: it only ends a helm that hangs.
const (
	repositoryLimit = 5 * time.Minute
	releaseLimit    = time.Hour
)

var helmActions = map[string]bool{"install": true, "upgrade": true, "uninstall": true, "repo-add": true, "repo-update": true, "repo-remove": true, "rollback": true}

func routeHelmList(h server.Helm, q *server.Request) (any, error) {
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, err
	}
	nsArgs, err := validate.NamespaceArgs(q.Q("namespace"), true)
	if err != nil {
		return nil, err
	}
	args := server.HelmListArgs(kubeContext, nsArgs)
	r := server.Settle(
		func() (server.Result, error) { return h.Helm(q.Ctx, args, server.RunOptions{}) },
		func() (server.Result, error) {
			return h.Helm(q.Ctx, []string{"repo", "list", "--output=json"}, server.RunOptions{AllowExit: []int{0, 1}})
		},
	)
	if r[0].Err != nil {
		return nil, r[0].Err
	}
	var repositories any = []any{}
	warnings := []string{}
	if r[1].Err != nil {
		warnings = append(warnings, apierr.ShortError(r[1].Err))
	} else if r[1].Res.Code == 0 {
		if repositories, err = kobj.ParseJSON(r[1].Res.Stdout, "Helm"); err != nil {
			return nil, err
		}
	}
	releases, err := kobj.ParseJSON(r[0].Res.Stdout, "Helm")
	if err != nil {
		return nil, err
	}
	for _, it := range kobj.ListOf(releases) {
		if release := kobj.ObjOf(it); release != nil {
			if t := server.HelmTime(kobj.StrOf(release["updated"])); !t.IsZero() {
				release["updated"] = t.Format(time.RFC3339)
			}
		}
	}
	return kobj.Obj{"releases": releases, "repositories": repositories, "warnings": warnings}, nil
}

// routeHelmCharts lists the latest version of every chart in the configured repositories, plus the
// repositories themselves.
func routeHelmCharts(h server.Helm, q *server.Request) (any, error) {
	allow := server.RunOptions{AllowExit: []int{0, 1}}
	r := server.Settle(
		func() (server.Result, error) {
			return h.Helm(q.Ctx, []string{"search", "repo", "--output=json"}, allow)
		},
		func() (server.Result, error) { return h.Helm(q.Ctx, []string{"repo", "list", "--output=json"}, allow) },
	)
	warnings := []string{}
	var parseErr error
	parse := func(s server.Settled) []any {
		if s.Err != nil {
			warnings = append(warnings, apierr.ShortError(s.Err))
			return []any{}
		}
		if s.Res.Code != 0 {
			text := strings.TrimSpace(s.Res.Stderr)
			if text == "" {
				text = strings.TrimSpace(s.Res.Stdout)
			}
			if text != "" && !noRepositoriesRE.MatchString(text) {
				warnings = append(warnings, textutil.FirstChars(text, 1000))
			}
			return []any{}
		}
		parsed, err := kobj.ParseJSON(s.Res.Stdout, "Helm")
		if err != nil {
			parseErr = err
			return []any{}
		}
		if list, ok := parsed.([]any); ok {
			return list
		}
		return []any{}
	}
	charts := parse(r[0])
	repositories := parse(r[1])
	if parseErr != nil {
		return nil, parseErr
	}
	return kobj.Obj{"charts": charts, "repositories": repositories, "warnings": warnings}, nil
}

func routeHelmChart(h server.Helm, q *server.Request) (any, error) {
	chart, err := validate.TextOpt(q.Q("chart"), "chart", true, 300)
	if err != nil {
		return nil, err
	}
	if !chartRefRE.MatchString(chart) {
		return nil, apierr.Bad("Use a repository/chart reference")
	}
	version := ""
	if textutil.Truthy(q.Q("version")) {
		if version, err = validate.TextOpt(q.Q("version"), "chart version", true, 128); err != nil {
			return nil, err
		}
	}
	var versionArgs []string
	if version != "" {
		versionArgs = []string{"--version=" + version}
	}
	limit := server.RunOptions{MaxBytes: 4 * 1024 * 1024}
	r := server.Settle(
		func() (server.Result, error) {
			return h.Helm(q.Ctx, append([]string{"show", "readme", chart}, versionArgs...), limit)
		},
		func() (server.Result, error) {
			return h.Helm(q.Ctx, append([]string{"show", "values", chart}, versionArgs...), limit)
		},
		func() (server.Result, error) {
			return h.Helm(q.Ctx, []string{"search", "repo", chart, "--versions", "--output=json"}, server.RunOptions{})
		},
	)
	list := []kobj.Obj{}
	if r[2].Err == nil {
		parsed, err := kobj.ParseJSON(r[2].Res.Stdout, "Helm")
		if err != nil {
			return nil, err
		}
		for _, it := range kobj.ListOf(parsed) {
			if item := kobj.ObjOf(it); item["name"] == chart {
				list = append(list, item)
			}
		}
	}
	if version == "" && len(list) > 0 {
		version, _ = list[0]["version"].(string)
	}
	versions := []any{}
	for i, item := range list {
		if i >= 200 {
			break
		}
		entry := kobj.Obj{}
		for key, from := range map[string]string{"version": "version", "appVersion": "app_version", "description": "description"} {
			if v, ok := item[from]; ok {
				entry[key] = v
			}
		}
		versions = append(versions, entry)
	}
	warnings := []string{}
	for _, s := range r {
		if s.Err != nil {
			warnings = append(warnings, apierr.ShortError(s.Err))
		}
	}
	text := func(s server.Settled) string {
		if s.Err != nil {
			return ""
		}
		return s.Res.Stdout
	}
	return kobj.Obj{"chart": chart, "version": version, "readme": text(r[0]), "values": text(r[1]), "versions": versions, "warnings": warnings}, nil
}

// manifestResources lists the objects in a rendered Helm manifest, skipping documents that do not parse.
func manifestResources(manifest string) []any {
	resources := []any{}
	for _, document := range manifestSplitRE.Split(manifest, -1) {
		var node yaml.Node
		if err := yaml.NewDecoder(strings.NewReader(document)).Decode(&node); err != nil || validate.CountAliases(&node) > 50 {
			continue
		}
		var decoded map[string]any
		if err := node.Decode(&decoded); err != nil {
			continue
		}
		meta := kobj.ObjOf(decoded["metadata"])
		kind, name := kobj.StrOf(decoded["kind"]), kobj.StrOf(meta["name"])
		if kind == "" || name == "" {
			continue
		}
		item := kobj.Obj{"kind": kind, "name": name, "namespace": kobj.StrOf(meta["namespace"])}
		if apiVersion, ok := decoded["apiVersion"]; ok {
			item["apiVersion"] = apiVersion
		}
		resources = append(resources, item)
	}
	return resources
}

func routeHelmRelease(h server.Helm, q *server.Request) (any, error) {
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, err
	}
	namespace, err := validate.Namespace(q.Q("namespace"), false)
	if err != nil {
		return nil, err
	}
	name, err := validate.Name(q.Q("name"), "release name")
	if err != nil {
		return nil, err
	}
	base := []string{"--kube-context=" + kubeContext, "--namespace=" + namespace}
	withBase := func(head []string, tail ...string) []string {
		return append(append(append(append([]string{}, head...), name), base...), tail...)
	}
	r := server.Settle(
		func() (server.Result, error) {
			return h.Helm(q.Ctx, withBase([]string{"get", "values"}, "--output=yaml"), server.RunOptions{})
		},
		func() (server.Result, error) {
			return h.Helm(q.Ctx, withBase([]string{"get", "values"}, "--all", "--output=yaml"), server.RunOptions{})
		},
		func() (server.Result, error) {
			return h.Helm(q.Ctx, withBase([]string{"get", "notes"}), server.RunOptions{AllowExit: []int{0, 1}})
		},
		func() (server.Result, error) {
			return h.Helm(q.Ctx, withBase([]string{"get", "manifest"}), server.RunOptions{MaxBytes: 16 * 1024 * 1024})
		},
		func() (server.Result, error) {
			return h.Helm(q.Ctx, withBase([]string{"history"}, "--max=50", "--output=json"), server.RunOptions{})
		},
	)
	resources := []any{}
	if r[3].Err == nil {
		resources = manifestResources(r[3].Res.Stdout)
	}
	if r[4].Err != nil {
		return nil, r[4].Err
	}
	text := func(s server.Settled) string {
		if s.Err != nil {
			return ""
		}
		return s.Res.Stdout
	}
	history, err := kobj.ParseJSON(r[4].Res.Stdout, "Helm")
	if err != nil {
		return nil, err
	}
	return kobj.Obj{"name": name, "namespace": namespace, "values": text(r[0]), "allValues": text(r[1]), "notes": text(r[2]), "resources": resources, "history": history}, nil
}

// validHelmValues checks that every YAML document in the values text parses.
func validHelmValues(text string) bool {
	dec := yaml.NewDecoder(strings.NewReader(text))
	for {
		var node yaml.Node
		err := dec.Decode(&node)
		if errors.Is(err, io.EOF) {
			return true
		}
		if err != nil || validate.CountAliases(&node) > 100 {
			return false
		}
		var decoded any
		if err := node.Decode(&decoded); err != nil {
			return false
		}
	}
}

// webURL parses a repository URL the way new URL() does for the http and https schemes.
func webURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, false
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	if port := u.Port(); (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		u.Host = strings.TrimSuffix(u.Host, ":"+port)
	}
	if u.Path == "" && (u.Scheme == "http" || u.Scheme == "https") {
		u.Path = "/"
	}
	return u, true
}

func helmMutation(h server.Helm, q *server.Request) (any, error) {
	body := q.Body
	action, _ := body["action"].(string)
	if !helmActions[action] {
		return nil, apierr.Bad("Unsupported Helm action")
	}
	var args []string
	var input string
	limit := repositoryLimit
	switch action {
	case "repo-add":
		repo, err := validate.Name(body["repo"], "repository name")
		if err != nil {
			return nil, err
		}
		text, err := validate.TextOpt(body["url"], "repository URL", true, 2048)
		if err != nil {
			return nil, err
		}
		u, ok := webURL(text)
		if !ok {
			return nil, apierr.Bad("Invalid repository URL")
		}
		password, _ := u.User.Password()
		if (u.Scheme != "http" && u.Scheme != "https") || (u.User != nil && (u.User.Username() != "" || password != "")) || u.Fragment != "" {
			return nil, apierr.Bad("Use an HTTP(S) repository URL without credentials")
		}
		args = []string{"repo", "add", repo, u.String()}
	case "repo-remove":
		repo, err := validate.Name(body["repo"], "repository name")
		if err != nil {
			return nil, err
		}
		args = []string{"repo", "remove", repo}
	case "repo-update":
		args = []string{"repo", "update"}
		if textutil.Truthy(body["repo"]) {
			repo, err := validate.Name(body["repo"], "repository name")
			if err != nil {
				return nil, err
			}
			args = append(args, repo)
		}
	default:
		limit = releaseLimit
		kubeContext, err := validate.Text(body["context"], "context")
		if err != nil {
			return nil, err
		}
		namespace, err := validate.Namespace(body["namespace"], false)
		if err != nil {
			return nil, err
		}
		name, err := validate.Name(body["name"], "release name")
		if err != nil {
			return nil, err
		}
		args = []string{action, name}
		install := action == "install" || action == "upgrade"
		if install {
			chart, err := validate.Chart(body["chart"])
			if err != nil {
				return nil, err
			}
			args = append(args, chart)
		}
		if action == "rollback" {
			revision, err := validate.Integer(body["revision"], "revision", 1, 1000000, nil)
			if err != nil {
				return nil, err
			}
			args = append(args, strconv.FormatInt(revision, 10))
		}
		nsArgs, err := validate.NamespaceArgs(namespace, false)
		if err != nil {
			return nil, err
		}
		args = append(append(args, "--kube-context="+kubeContext), nsArgs...)
		if install && textutil.Truthy(body["version"]) {
			version, err := validate.TextOpt(body["version"], "chart version", true, 128)
			if err != nil {
				return nil, err
			}
			args = append(args, "--version="+version)
		}
		if values, present := body["values"]; present && install {
			text, ok := values.(string)
			if !ok || len(text) > 1024*1024 {
				return nil, apierr.Bad("Values must be YAML text up to 1 MiB")
			}
			if !validHelmValues(text) {
				return nil, apierr.Bad("Invalid Helm values YAML")
			}
			if action == "upgrade" {
				// Without it Helm keeps the release's current values when the ones it is given are empty.
				args = append(args, "--reset-values")
			}
			args = append(args, "--values=-")
			input = text
		}
	}
	res, err := h.Helm(q.Ctx, args, server.RunOptions{Input: input, Timeout: limit})
	if err != nil {
		if limit == releaseLimit && apierr.StatusOf(err) == 504 {
			return nil, apierr.New("Helm was still working after an hour and was stopped. The release may be left pending, and Helm then refuses to upgrade it (“another operation is in progress”) until you roll it back, or uninstall it if this was its first install.", 504)
		}
		return nil, err
	}
	return kobj.Obj{"output": res.Stdout + res.Stderr}, nil
}
