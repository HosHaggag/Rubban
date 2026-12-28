package consolelogin

import (
	"context"
	"encoding/base64"
	"reflect"
	"strings"
	"testing"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
)

// fakeCluster answers the reads this package makes.
type fakeCluster struct {
	server.Cluster
	pods    []any
	secrets map[string]map[string]string
	read    []string // the Secrets read
}

func (f *fakeCluster) ListObjects(_ context.Context, _, resource, _ string, _ server.ListOptions) (kobj.Obj, error) {
	if resource != "pods" {
		return nil, apierr.Bad("unexpected " + resource)
	}
	return kobj.Obj{"items": f.pods}, nil
}

func (f *fakeCluster) ReadSecretData(_ context.Context, _, _, name string) (map[string]any, error) {
	f.read = append(f.read, name)
	values, ok := f.secrets[name]
	if !ok {
		return nil, apierr.New(`secrets "`+name+`" not found`, 404)
	}
	out := map[string]any{}
	for k, v := range values {
		out[k] = base64.StdEncoding.EncodeToString([]byte(v))
	}
	return out, nil
}

func service(name, clusterIP string, selector kobj.Obj) kobj.Obj {
	return kobj.Obj{"metadata": kobj.Obj{"name": name, "namespace": "shop"}, "spec": kobj.Obj{"clusterIP": clusterIP, "selector": selector}}
}

func TestOneConsolePerSetOfPods(t *testing.T) {
	app := kobj.Obj{"app": "a", "Tier": "web"}
	regular := Endpoint{Service: service("a", "10.0.0.1", app), Scheme: "http"}
	headless := Endpoint{Service: service("a-headless", "None", app), Scheme: "http"}
	tls := Endpoint{Service: service("a-tls", "10.0.0.2", app), Scheme: "https"}
	other := Endpoint{Service: service("b", "10.0.0.3", kobj.Obj{"app": "b"}), Scheme: "https"}
	bare := Endpoint{Service: service("c", "10.0.0.4", nil), Scheme: "http"}
	var got []string
	for _, e := range OnePerSelector([]Endpoint{headless, tls, other, regular, bare}) {
		got = append(got, kobj.StrOf(kobj.ObjOf(e.Service["metadata"])["name"]))
	}
	if !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("kept %v: the regular Service before its headless twin, http before https", got)
	}
	if regular.Selector() != "app=a,Tier=web" || bare.Selector() != "" {
		t.Fatalf("selector %q %q", regular.Selector(), bare.Selector())
	}
}

func TestPodsBehindAServicePrefersAReadyOne(t *testing.T) {
	pod := func(name, phase, ready string) kobj.Obj {
		return kobj.Obj{"metadata": kobj.Obj{"name": name}, "status": kobj.Obj{"phase": phase, "conditions": []any{kobj.Obj{"type": "Ready", "status": ready}}}}
	}
	b := &fakeCluster{pods: []any{pod("a-0", "Pending", "False"), pod("a-1", "Running", "False"), pod("a-2", "Running", "True")}}
	e := Endpoint{Service: service("a", "10.0.0.1", kobj.Obj{"app": "a"})}
	pods := PodsBehind(context.Background(), b, "dev", e)
	if pods.Ready != 1 || pods.Total != 3 || kobj.StrOf(kobj.ObjOf(pods.Pod["metadata"])["name"]) != "a-2" {
		t.Fatalf("pods %+v", pods)
	}
	b.pods = b.pods[:2]
	if pods = PodsBehind(context.Background(), b, "dev", e); pods.Ready != 0 || kobj.StrOf(kobj.ObjOf(pods.Pod["metadata"])["name"]) != "a-0" {
		t.Fatalf("none ready: the first one, %+v", pods)
	}
	if pods = PodsBehind(context.Background(), b, "dev", Endpoint{Service: service("a", "10.0.0.1", nil)}); pods.Total != 0 || pods.Pod != nil {
		t.Fatalf("a Service without a selector has no pods to ask for: %+v", pods)
	}
}

func TestSourcesAreDescribedWithoutTheirValueAndResolvedOnRequest(t *testing.T) {
	container := kobj.Obj{"env": []any{
		kobj.Obj{"name": "ADMIN_USER", "value": "operator"},
		kobj.Obj{"name": "ADMIN_PASSWORD", "valueFrom": kobj.Obj{"secretKeyRef": kobj.Obj{"name": "admin", "key": "password"}}},
		kobj.Obj{"name": "EXPANDED", "value": "$(OTHER)"},
	}, "envFrom": []any{kobj.Obj{"prefix": "X_", "secretRef": kobj.Obj{"name": "more"}}}}
	b := &fakeCluster{secrets: map[string]map[string]string{"admin": {"password": "p+/w"}, "more": {"X_TOKEN": "t"}}}
	resolve := func(s *Source) string {
		t.Helper()
		value, err := Resolve(context.Background(), b, "dev", "shop", s)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	user := FromEnv(nil, container, []string{"ADMIN_USER"})
	if user.Describe() != "ADMIN_USER on the container" || user.Value != "" {
		t.Fatalf("a literal is not read until it is asked for: %+v", user)
	}
	user.ReadLiteral(container)
	if resolve(user) != "operator" || len(b.read) != 0 {
		t.Fatalf("literal %+v, read %v", user, b.read)
	}
	password := FromEnv(nil, container, []string{"MISSING", "ADMIN_PASSWORD"})
	if password.Describe() != "Secret admin › password" || resolve(password) != "p+/w" {
		t.Fatalf("secret %+v", password)
	}
	// $(…) is not a value, and nothing else names the variable but the Secret of envFrom.
	if s := FromEnv(nil, container, []string{"EXPANDED", "TOKEN"}); s.Type != "secret-envfrom" || resolve(s) != "t" {
		t.Fatalf("envFrom %+v", s)
	}
	if s := FromEnv(nil, container, []string{"NOWHERE"}); resolve(s) != "" {
		t.Fatalf("envFrom without the key %+v", s)
	}
	if _, err := Resolve(context.Background(), b, "dev", "shop", &Source{Type: "secret", Secret: "admin", Key: "user"}); apierr.StatusOf(err) != 404 || !strings.Contains(err.Error(), "Secret admin has no user key") {
		t.Fatalf("missing key: %v", err)
	}
	if (*Source)(nil).Describe() != "unknown" || resolve(nil) != "" {
		t.Fatal("no source")
	}
}
