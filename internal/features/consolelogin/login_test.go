package consolelogin

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
)

var product = &Login{
	UserEnv: []string{"APP_USER"}, PassEnv: []string{"APP_PASSWORD"}, User: "admin",
	Secrets: []SecretLogin{{Name: "{instance}-login", UserKey: "user", PassKey: "pass"}, {Name: "{service}", User: "root", PassKey: "root-password"}},
}

func target(instance string, container kobj.Obj) Target {
	s := service("app", "10.0.0.1", kobj.Obj{"app": "a"})
	if instance != "" {
		s["metadata"].(kobj.Obj)["labels"] = kobj.Obj{"app.kubernetes.io/instance": instance}
	}
	return Target{Service: s, Container: container}
}

func TestALoginIsLookedForInTheEnvironmentThenInTheProductsSecrets(t *testing.T) {
	envFrom := func(names ...string) kobj.Obj {
		list := []any{}
		for _, n := range names {
			list = append(list, kobj.Obj{"secretRef": kobj.Obj{"name": n}})
		}
		return kobj.Obj{"envFrom": list}
	}
	for name, c := range map[string]struct {
		target  Target
		secrets map[string]map[string]string
		where   Where
		want    string // user/password from the password's source
	}{
		"a Secret named after the release": {target("shop", nil), map[string]map[string]string{"shop-login": {"user": "ann", "pass": "x"}},
			Where{"Secret shop-login › user", "Secret shop-login › pass"}, "ann/x from Secret shop-login › pass"},
		"without the label the next name is tried": {target("", nil), map[string]map[string]string{"app": {"root-password": "y"}},
			Where{"the default user", "Secret app › root-password"}, "root/y from Secret app › root-password"},
		// A Secret of envFrom may hold anything. When it holds the variable, that is what the process uses.
		"envFrom wins when it has the variable": {target("shop", envFrom("unrelated", "app-env")), map[string]map[string]string{"unrelated": {"TOKEN": "t"}, "app-env": {"APP_PASSWORD": "z"}, "shop-login": {"user": "ann", "pass": "x"}},
			Where{"Secret shop-login › user", "Secret shop-login › pass"}, "admin/z from Secret app-env › APP_PASSWORD"},
		"an empty password is no login": {target("shop", nil), map[string]map[string]string{"shop-login": {"user": "ann", "pass": ""}},
			Where{"Secret shop-login › user", "Secret shop-login › pass"}, "This console has no saved login."},
	} {
		if got := product.Where(c.target); got == nil || *got != c.where {
			t.Errorf("%s: where %+v, want %+v", name, got, c.where)
		}
		b := &fakeCluster{secrets: c.secrets}
		got, err := product.Read(context.Background(), b, "dev", c.target)
		text := got.Username + "/" + got.Password + " from " + got.Source.Password
		if err != nil {
			text = err.Error()
		}
		if text != c.want {
			t.Errorf("%s: %s, want %s", name, text, c.want)
		}
	}
	if (&Login{PassEnv: []string{"X"}}).Where(target("shop", nil)) != nil {
		t.Error("no place is known, so there is nothing to say")
	}
}

func TestALoginInASecretThatIsMountedAsAVolume(t *testing.T) {
	login := &Login{Secrets: []SecretLogin{{Volume: "credentials", UserKey: "user", PassKey: "pass"}, {Name: "{service}", UserKey: "user", PassKey: "pass"}}}
	pod := func(volumes ...any) kobj.Obj { return kobj.Obj{"spec": kobj.Obj{"volumes": volumes}} }
	data := kobj.Obj{"name": "data", "emptyDir": kobj.Obj{}}
	for name, c := range map[string]struct {
		pod  kobj.Obj
		want string
	}{
		"the Secret the volume names":   {pod(data, kobj.Obj{"name": "credentials", "secret": kobj.Obj{"secretName": "chosen"}}), "Secret chosen › pass"},
		"a pod without the volume":      {pod(data), "Secret app › pass"},
		"a volume that holds no Secret": {pod(kobj.Obj{"name": "credentials", "configMap": kobj.Obj{"name": "chosen"}}), "Secret app › pass"},
		"no pod behind the Service":     {nil, "Secret app › pass"},
	} {
		at := target("shop", nil)
		at.Pod = c.pod
		if got := login.Where(at); got == nil || got.Password != c.want {
			t.Errorf("%s: %+v, want %s", name, got, c.want)
		}
	}
	at := target("shop", nil)
	at.Pod = pod(kobj.Obj{"name": "credentials", "secret": kobj.Obj{"secretName": "chosen"}})
	b := &fakeCluster{secrets: map[string]map[string]string{"chosen": {"user": "ann", "pass": "x"}, "app": {"user": "bob", "pass": "y"}}}
	if got, err := login.Read(context.Background(), b, "dev", at); err != nil || got.Username != "ann" || got.Password != "x" {
		t.Errorf("%+v %v", got, err)
	}
}

// denied refuses every Secret the way kubectl reports it.
type denied struct{ err error }

func (d denied) ReadSecretData(context.Context, string, string, string) (map[string]any, error) {
	return nil, d.err
}

func TestARefusalEndsTheSearchAndNamesTheSecret(t *testing.T) {
	kubectl := func(text string) error {
		return &server.RunError{Problem: apierr.New("kubectl exited with code 1: Error from server "+text, 502)}
	}
	for text, want := range map[string]int{`(Forbidden): secrets "shop-login" is forbidden`: 403, `(NotFound): secrets "shop-login" not found`: 404, `(Timeout): slow`: 502} {
		_, err := product.Read(context.Background(), denied{kubectl(text)}, "dev", target("shop", nil))
		if apierr.StatusOf(err) != want {
			t.Errorf("%s: %v", text, err)
		}
		if want == 403 && !strings.HasPrefix(err.Error(), "Secret shop-login in shop may not be read") {
			t.Errorf("%v", err)
		}
	}
}

func TestTheContainerBehindTheConsole(t *testing.T) {
	sidecar := kobj.Obj{"name": "sidecar", "ports": []any{kobj.Obj{"name": "metrics", "containerPort": 9000}}}
	web := kobj.Obj{"name": "web", "ports": []any{kobj.Obj{"name": "http", "containerPort": 3000}}}
	named := kobj.Obj{"name": "named", "env": []any{kobj.Obj{"name": "APP_PASSWORD", "value": "x"}}}
	pod := func(containers ...any) kobj.Obj { return kobj.Obj{"spec": kobj.Obj{"containers": containers}} }
	for name, c := range map[string]struct {
		login *Login
		pod   kobj.Obj
		port  any
		want  any
	}{
		"by the port's number":                   {product, pod(sidecar, web), 3000, "web"},
		"by the port's name":                     {product, pod(sidecar, web), "http", "web"},
		"the first when no port says it":         {product, pod(sidecar, web), nil, "sidecar"},
		"another one when only it has the login": {product, pod(sidecar, web, named), 3000, "named"},
		"without a login the port alone decides": {nil, pod(sidecar, web, named), 3000, "web"},
		"no pod":                                 {product, nil, 3000, nil},
	} {
		if got := c.login.ContainerBehind(c.pod, c.port)["name"]; !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
