package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/live"
)

func TestClassifyAuthFailure(t *testing.T) {
	cases := []struct {
		message, kind, plugin string
	}{
		{"Unable to connect to the server: getting credentials: exec: executable gke-gcloud-auth-plugin failed with exit code 1", "exec-plugin", "gke-gcloud-auth-plugin"},
		{"getting credentials: exec: executable C:\\tools\\kubelogin.exe failed with exit code 1", "exec-plugin", "kubelogin"},
		{"exec: executable aws failed with exit code 255", "exec-plugin", "aws"},
		{"exec: executable aws-iam-authenticator failed", "exec-plugin", "aws-iam-authenticator"},
		{"exec: executable some-plugin failed with exit code 2", "exec-plugin", ""},
		{"getting credentials: something else", "exec-plugin", ""},
		{"error: You must be logged in to the server (Unauthorized)", "unauthorized", ""},
		{"Unauthorized", "unauthorized", ""},
		{"the server has asked for the client to provide credentials", "unauthorized", ""},
		{"oauth2: cannot fetch token: invalid_grant", "exec-plugin", ""},
		{"google.auth.exceptions.RefreshError: Reauthentication is required. Please run `gcloud auth login`", "exec-plugin", "gke-gcloud-auth-plugin"},
		{"AADSTS70043: The refresh token has expired", "exec-plugin", "kubelogin"},
		{"Please run: az login", "exec-plugin", "kubelogin"},
		{"The SSO session associated with this profile has expired. aws sso login", "exec-plugin", "aws"},
		{"An error occurred (ExpiredToken) when calling the GetCallerIdentity operation", "exec-plugin", "aws"},
		{"oidc: token expired", "exec-plugin", "oidc-login"},
	}
	for _, c := range cases {
		got, ok := classifyAuthFailure(c.message)
		if !ok || got.Kind != c.kind || got.Plugin != c.plugin {
			t.Errorf("%q: got %+v ok=%v, want %s/%s", c.message, got, ok, c.kind, c.plugin)
		}
	}
	for _, message := range []string{"", "pods is forbidden: User cannot list resource", "Cluster connection lost: connection refused", "the server could not find the requested resource", "unauthorized: authentication required",
		`Error from server (NotFound): secrets "oidc-client" not found`, `pods "oidc-proxy-7d9" not found`, `error: unknown field "spec.az login"`, `container "getting credentials" is not valid`} {
		if got, ok := classifyAuthFailure(message); ok {
			t.Errorf("%q must not classify, got %+v", message, got)
		}
	}
}

func TestRemedyFromExecConfig(t *testing.T) {
	user := func(command string, args []any, env map[string]string) kobj.Obj {
		var e []any
		for k, v := range env {
			e = append(e, kobj.Obj{"name": k, "value": v})
		}
		return kobj.Obj{"exec": kobj.Obj{"command": command, "args": args, "env": e}}
	}
	cases := []struct {
		name string
		user kobj.Obj
		want remedy
	}{
		{"gke", user("gke-gcloud-auth-plugin", nil, nil), remedy{Preset: "gcloud-login", Label: "gcloud auth login"}},
		{"gke on windows", user(`C:\Program Files\gke-gcloud-auth-plugin.exe`, nil, nil), remedy{Preset: "gcloud-login", Label: "gcloud auth login"}},
		{"kubelogin", user("kubelogin", []any{"get-token"}, nil), remedy{Preset: "az-login", Label: "az login"}},
		{"aws env profile", user("aws", []any{"eks", "get-token"}, map[string]string{"AWS_PROFILE": "prod-sso"}), remedy{Preset: "aws-sso-login", Label: "aws sso login --profile prod-sso", Profile: "prod-sso"}},
		{"aws args profile", user("aws", []any{"eks", "get-token", "--profile", "dev"}, nil), remedy{Preset: "aws-sso-login", Label: "aws sso login --profile dev", Profile: "dev"}},
		{"aws no profile", user("aws", []any{"eks"}, nil), remedy{Preset: "aws-sso-login", Label: "aws sso login"}},
		{"aws bad profile", user("aws", nil, map[string]string{"AWS_PROFILE": "x; rm -rf /"}), remedy{Preset: "aws-sso-login", Label: "aws sso login"}},
		// A profile from an imported kubeconfig that would read as another option of aws is dropped too.
		{"aws option as profile", user("aws", []any{"eks", "get-token", "--profile", "--debug"}, nil), remedy{Preset: "aws-sso-login", Label: "aws sso login"}},
		{"aws dash profile", user("aws", nil, map[string]string{"AWS_PROFILE": "-x"}), remedy{Preset: "aws-sso-login", Label: "aws sso login"}},
		{"other plugin", user("kubectl", []any{"oidc-login"}, nil), genericRemedy},
		{"no exec", kobj.Obj{"token": "REDACTED"}, genericRemedy},
		{"no user", nil, genericRemedy},
	}
	for _, c := range cases {
		if got := remedyForUser(c.user); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v want %+v", c.name, got, c.want)
		}
	}
}

func configWithUser(user kobj.Obj) Result {
	return out(map[string]any{
		"current-context": "prod",
		"contexts":        []any{map[string]any{"name": "prod", "context": map[string]any{"cluster": "c", "user": "u"}}},
		"users":           []any{map[string]any{"name": "u", "user": user}},
	}, 0)
}

func authOfContext(t *testing.T, f *fixture) map[string]any {
	t.Helper()
	res := f.get("/api/contexts")
	if res.Status != 200 {
		t.Fatalf("contexts: %d %v", res.Status, res.Value)
	}
	return res.Value["contexts"].([]any)[0].(map[string]any)["auth"].(map[string]any)
}

func TestContextsReportExpiredCredentialsAndRecheckClearsThem(t *testing.T) {
	f := newFixture(t, func(args []string, _ RunOptions) Result {
		if len(args) > 0 && args[0] == "config" {
			return configWithUser(map[string]any{"exec": map[string]any{"command": "gke-gcloud-auth-plugin", "apiVersion": "client.authentication.k8s.io/v1beta1"}})
		}
		return Result{Stderr: "Unable to connect to the server: getting credentials: exec: executable gke-gcloud-auth-plugin failed with exit code 1", Code: 1}
	})
	if got := authOfContext(t, f); got["status"] != "unknown" {
		t.Fatalf("before any request: %v", got)
	}
	res := f.get("/api/namespaces?context=prod")
	if res.Status != 502 || res.Value["code"] != "credentials" || res.Value["plugin"] != "gke-gcloud-auth-plugin" {
		t.Fatalf("namespaces: %d %v", res.Status, res.Value)
	}
	got := authOfContext(t, f)
	remedy := got["remedy"].(map[string]any)
	if got["status"] != "expired" || got["plugin"] != "gke-gcloud-auth-plugin" || !strings.Contains(got["message"].(string), "gke-gcloud-auth-plugin") ||
		remedy["preset"] != "gcloud-login" || remedy["label"] != "gcloud auth login" {
		t.Fatalf("after failure: %v", got)
	}
	if res := f.post("/api/contexts/recheck", map[string]any{"context": "prod"}); res.Status != 200 || res.Value["ok"] != true {
		t.Fatalf("recheck: %d %v", res.Status, res.Value)
	}
	if got := authOfContext(t, f); got["status"] != "unknown" || got["message"] != "" {
		t.Fatalf("after recheck: %v", got)
	}
	if res := f.post("/api/contexts/recheck", map[string]any{}); res.Status != 400 {
		t.Fatalf("recheck without context: %d", res.Status)
	}
}

func TestOrdinaryFailuresDoNotMarkCredentials(t *testing.T) {
	f := newFixture(t, func(args []string, _ RunOptions) Result {
		if len(args) > 0 && args[0] == "config" {
			return configWithUser(map[string]any{"token": "REDACTED"})
		}
		return Result{Stderr: `namespaces is forbidden: User "x" cannot list resource "namespaces"`, Code: 1}
	})
	res := f.get("/api/namespaces?context=prod")
	if res.Status != 502 || res.Value["code"] != nil {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
	got := authOfContext(t, f)
	if got["status"] != "unknown" || got["remedy"].(map[string]any)["preset"] != "" {
		t.Fatalf("%v", got)
	}
}

func TestTagCredentialsKeepsExistingCodeAndIgnoresOtherErrors(t *testing.T) {
	b := New(Options{DataDir: t.TempDir(), Runner: func(_ context.Context, _ string, _ []string, _ RunOptions) (Result, error) { return Result{}, nil }})
	t.Cleanup(func() { b.Close() })
	plain := errors.New("boom")
	if b.TagCredentials(plain, "prod") != plain || b.authOf("prod").Status != "" {
		t.Fatal("non-problem errors are untouched")
	}
	p := apierr.New("Unauthorized", 401)
	b.TagCredentials(p, "prod")
	if p.Code != "credentials" || b.authOf("prod").Status != "expired" {
		t.Fatalf("%+v %+v", p, b.authOf("prod"))
	}
	since := b.authOf("prod").Since
	b.TagCredentials(apierr.New("Unauthorized", 401), "prod")
	if !b.authOf("prod").Since.Equal(since) {
		t.Fatal("Since must be kept while the credentials stay expired")
	}
	b.ClearAuth("prod")
	if b.authOf("prod").Status != "ok" {
		t.Fatal("clearAuth")
	}
}

// The mark "credentials expired" follows the requests: a failing watch sets it, a list from what a watch
// still holds (Refresh while signed out) leaves it, and the first request that works, whoever made it,
// takes it away and tells the open pages.
func TestTheExpiredMarkFollowsRequestsNotCachedLists(t *testing.T) {
	// What kubectl proxy answers for every request while the exec credential plugin fails.
	const pluginFailure = `Get "https://203.0.113.7/api/v1/configmaps": getting credentials: exec: executable gke-gcloud-auth-plugin failed with exit code 1`
	var expired atomic.Bool
	h := newLVHarness(t, func(o *lvOptions) {
		o.config.MaxBackoff = 200 * time.Millisecond
		o.starter = func(h *lvHarness) live.ProxyStarter {
			return live.StarterFunc(func(context.Context, string) (live.Proxy, error) {
				target, _ := url.Parse(h.api.BaseURL())
				rp := httputil.NewSingleHostReverseProxy(target)
				rp.FlushInterval = -1
				front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if expired.Load() {
						http.Error(w, pluginFailure, 500)
						return
					}
					rp.ServeHTTP(w, r)
				}))
				t.Cleanup(func() { front.CloseClientConnections(); front.Close() })
				return &lvProxy{url: front.URL, done: make(chan struct{})}, nil
			})
		}
	})
	h.api.Put("ADDED", lvConfigMap("settings"))
	query := map[string]string{"resource": "configmaps", "namespace": "default"}
	page := h.watch(query)
	_, pos := page.next(0, lvState("live"))
	lvWait(t, "watch open", func() bool { return h.api.Watchers() == 1 })
	if got := h.b.CredentialStatus("fake"); got != "ok" {
		t.Fatalf("after a list the credentials are %q", got)
	}

	expired.Store(true)
	h.api.DropWatches()
	told, pos := page.next(pos, lvType("auth"))
	if told["status"] != "expired" || told["plugin"] != "gke-gcloud-auth-plugin" || h.b.CredentialStatus("fake") != "expired" {
		t.Fatalf("a watch that lost its credentials: %v, %q", told, h.b.CredentialStatus("fake"))
	}

	query["resync"] = "1"
	refreshed := h.watch(query)
	if told, _ := refreshed.next(0, lvType("auth")); told["status"] != "expired" {
		t.Fatalf("a page opened while signed out is told %v", told)
	}
	refreshed.next(0, lvType("synced")) // the list as the watch holds it
	time.Sleep(100 * time.Millisecond)
	if got := h.b.CredentialStatus("fake"); got != "expired" {
		t.Fatalf("a list from memory made the credentials %q", got)
	}

	expired.Store(false) // signed in again, in a terminal of the user's own
	if res := h.get("/api/resources?context=fake&resource=configmaps&namespace=default"); res.Status != 200 {
		t.Fatalf("list %d %s", res.Status, res.Raw)
	}
	if told, _ := page.next(pos, lvType("auth")); told["status"] != "ok" || h.b.CredentialStatus("fake") != "ok" {
		t.Fatalf("after a request that worked: %v, %q", told, h.b.CredentialStatus("fake"))
	}
}
