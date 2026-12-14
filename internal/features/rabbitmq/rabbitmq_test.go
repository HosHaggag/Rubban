package rabbitmq

import (
	"encoding/base64"
	"reflect"
	"strings"
	"testing"

	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

func rabbitTestPod(containers []any, labels kobj.Obj, volumes []any) kobj.Obj {
	return kobj.Obj{"metadata": kobj.Obj{"name": "mq-0", "labels": labels}, "spec": kobj.Obj{"containers": containers, "volumes": volumes}}
}

func TestRabbitManagementPortsAreFoundByNumberOrName(t *testing.T) {
	svc := func(ports ...any) kobj.Obj { return kobj.Obj{"spec": kobj.Obj{"ports": ports}} }
	cases := []struct {
		service kobj.Obj
		want    *rabbitMgmtPort
	}{
		{svc(kobj.Obj{"name": "amqp", "port": 5672.0}, kobj.Obj{"name": "management", "port": 15672.0}), &rabbitMgmtPort{15672, "management", "http"}},
		{svc(kobj.Obj{"name": "http-stats", "port": 8080.0, "targetPort": "stats"}), &rabbitMgmtPort{8080, "http-stats", "http"}},
		{svc(kobj.Obj{"name": "web", "port": 80.0, "targetPort": "management"}), &rabbitMgmtPort{80, "web", "http"}},
		{svc(kobj.Obj{"name": "management-tls", "port": 15671.0}), &rabbitMgmtPort{15671, "management-tls", "https"}},
		{svc(kobj.Obj{"name": "amqp", "port": 5672.0}), nil},
	}
	for i, c := range cases {
		if got := rabbitManagementPort(c.service); !reflect.DeepEqual(got, c.want) {
			t.Errorf("case %d: %+v, want %+v", i, got, c.want)
		}
	}
}

func TestRabbitInitialLoginSources(t *testing.T) {
	operator := rabbitCredentialPlan(rabbitTestPod([]any{kobj.Obj{"name": "rabbitmq", "image": "rabbitmq:3.13"}}, kobj.Obj{"app.kubernetes.io/part-of": "rabbitmq", "app.kubernetes.io/name": "orders"}, nil))
	if operator.Kind != "Cluster Operator" || !reflect.DeepEqual(*operator.Password, rabbitSource{Type: "secret", Secret: "orders-default-user", Key: "password"}) {
		t.Fatalf("operator %+v", operator)
	}

	bitnami := rabbitCredentialPlan(rabbitTestPod([]any{kobj.Obj{"name": "rabbitmq", "image": "docker.io/bitnami/rabbitmq:3.12", "env": []any{
		kobj.Obj{"name": "RABBITMQ_USERNAME", "value": "app"},
		kobj.Obj{"name": "RABBITMQ_PASSWORD", "valueFrom": kobj.Obj{"secretKeyRef": kobj.Obj{"name": "mq", "key": "rabbitmq-password"}}},
	}}}, kobj.Obj{}, nil))
	if bitnami.Kind != "Bitnami" || !reflect.DeepEqual(*bitnami.Username, rabbitSource{Type: "literal", Via: "RABBITMQ_USERNAME"}) {
		t.Fatalf("bitnami %+v", bitnami)
	}
	if got := rabbitDescribeSource(bitnami.Password); got != "Secret mq › rabbitmq-password" {
		t.Fatalf("describe %q", got)
	}
	// Literal values are never part of the plan used for lists.
	if strings.Contains(strings.ReplaceAll(rabbitDescribeSource(bitnami.Username), "RABBITMQ_USERNAME", ""), "app") {
		t.Fatal("literal leaked into the description")
	}

	bitnamiDefaults := rabbitCredentialPlan(rabbitTestPod([]any{kobj.Obj{"name": "rabbitmq", "image": "bitnami/rabbitmq:4.0", "env": []any{
		kobj.Obj{"name": "RABBITMQ_PASSWORD", "valueFrom": kobj.Obj{"secretKeyRef": kobj.Obj{"name": "mq", "key": "rabbitmq-password"}}},
	}}}, kobj.Obj{}, nil))
	if !reflect.DeepEqual(*bitnamiDefaults.Username, rabbitSource{Type: "default", Value: "user"}) {
		t.Fatalf("bitnami default user %+v", bitnamiDefaults.Username)
	}

	fileBased := rabbitCredentialPlan(rabbitTestPod([]any{kobj.Obj{"name": "rabbitmq", "image": "bitnami/rabbitmq:4.0",
		"env":          []any{kobj.Obj{"name": "RABBITMQ_PASSWORD_FILE", "value": "/opt/bitnami/rabbitmq/secrets/rabbitmq-password"}},
		"volumeMounts": []any{kobj.Obj{"name": "creds", "mountPath": "/opt/bitnami/rabbitmq/secrets"}},
	}}, kobj.Obj{}, []any{kobj.Obj{"name": "creds", "secret": kobj.Obj{"secretName": "mq-files"}}}))
	if !reflect.DeepEqual(*fileBased.Password, rabbitSource{Type: "secret", Secret: "mq-files", Key: "rabbitmq-password", Via: "RABBITMQ_PASSWORD_FILE"}) {
		t.Fatalf("file based %+v", fileBased.Password)
	}
	// items remap the file name to the Secret key.
	remapped := rabbitCredentialPlan(rabbitTestPod([]any{kobj.Obj{"name": "rabbitmq", "image": "rabbitmq:4",
		"env":          []any{kobj.Obj{"name": "RABBITMQ_DEFAULT_PASS_FILE", "value": "/secrets/pw"}},
		"volumeMounts": []any{kobj.Obj{"name": "creds", "mountPath": "/secrets/"}},
	}}, kobj.Obj{}, []any{kobj.Obj{"name": "creds", "secret": kobj.Obj{"secretName": "mq-files", "items": []any{kobj.Obj{"key": "password", "path": "pw"}}}}}))
	if remapped.Password.Key != "password" || remapped.Password.Secret != "mq-files" {
		t.Fatalf("remapped %+v", remapped.Password)
	}
	// A literal with a variable substitution is not a value.
	substituted := rabbitCredentialPlan(rabbitTestPod([]any{kobj.Obj{"name": "rabbitmq", "image": "rabbitmq:4", "env": []any{kobj.Obj{"name": "RABBITMQ_DEFAULT_USER", "value": "$(USER)"}}}}, kobj.Obj{}, nil))
	if substituted.Username.Type != "default" {
		t.Fatalf("substitution %+v", substituted.Username)
	}

	envFrom := rabbitCredentialPlan(rabbitTestPod([]any{kobj.Obj{"name": "broker", "image": "rabbitmq:4.1-management", "envFrom": []any{kobj.Obj{"secretRef": kobj.Obj{"name": "broker-env"}, "prefix": ""}}}}, kobj.Obj{}, nil))
	if envFrom.Password.Type != "secret-envfrom" || !reflect.DeepEqual(envFrom.Password.Alternatives, []string{"RABBITMQ_DEFAULT_PASS", "RABBITMQ_PASSWORD"}) || envFrom.Password.Fallback != "guest" {
		t.Fatalf("envFrom %+v", envFrom.Password)
	}

	plain := rabbitCredentialPlan(rabbitTestPod([]any{kobj.Obj{"name": "broker", "image": "rabbitmq:4.1-management"}}, kobj.Obj{}, nil))
	if !reflect.DeepEqual([]rabbitSource{*plain.Username, *plain.Password}, []rabbitSource{{Type: "default", Value: "guest"}, {Type: "default", Value: "guest"}}) {
		t.Fatalf("plain %+v %+v", plain.Username, plain.Password)
	}
	if got := rabbitDescribeSource(plain.Password); got != "RabbitMQ default (guest)" {
		t.Fatalf("describe %q", got)
	}
	if got := rabbitDescribeSource(&rabbitSource{Type: "default", Value: "user"}); got != "chart default (user)" {
		t.Fatalf("describe %q", got)
	}
	if rabbitCredentialPlan(nil).Kind != "RabbitMQ image" {
		t.Fatal("nil pod plan")
	}
}

func TestRabbitDiscoveryListsConsolesWithoutCredentialValues(t *testing.T) {
	services := kobj.Obj{"items": []any{
		kobj.Obj{"metadata": kobj.Obj{"name": "orders", "namespace": "mq"}, "spec": kobj.Obj{"selector": kobj.Obj{"app": "orders"}, "ports": []any{kobj.Obj{"name": "amqp", "port": 5672}, kobj.Obj{"name": "management", "port": 15672}}}},
		kobj.Obj{"metadata": kobj.Obj{"name": "orders-headless", "namespace": "mq"}, "spec": kobj.Obj{"clusterIP": "None", "selector": kobj.Obj{"app": "orders"}, "ports": []any{kobj.Obj{"name": "http-stats", "port": 15672}}}},
		kobj.Obj{"metadata": kobj.Obj{"name": "web", "namespace": "mq"}, "spec": kobj.Obj{"selector": kobj.Obj{"app": "web"}, "ports": []any{kobj.Obj{"name": "management", "port": 15672}}}},
	}}
	mqPod := kobj.Obj{"metadata": kobj.Obj{"name": "orders-0", "namespace": "mq", "labels": kobj.Obj{"app": "orders"}}, "spec": kobj.Obj{"containers": []any{kobj.Obj{"name": "rabbitmq", "image": "rabbitmq:3.13-management", "env": []any{
		kobj.Obj{"name": "RABBITMQ_DEFAULT_USER", "value": "ops"},
		kobj.Obj{"name": "RABBITMQ_DEFAULT_PASS", "valueFrom": kobj.Obj{"secretKeyRef": kobj.Obj{"name": "orders-login", "key": "pass"}}},
	}}}}, "status": kobj.Obj{"phase": "Running", "conditions": []any{kobj.Obj{"type": "Ready", "status": "True"}}}}
	webPod := kobj.Obj{"metadata": kobj.Obj{"name": "web-0", "namespace": "mq", "labels": kobj.Obj{"app": "web"}}, "spec": kobj.Obj{"containers": []any{kobj.Obj{"name": "nginx", "image": "nginx:1.27"}}}, "status": kobj.Obj{"phase": "Running"}}
	f := servertest.NewArgs(t, func(args []string, _ server.RunOptions) server.Result {
		has := func(a string) bool {
			for _, x := range args {
				if x == a {
					return true
				}
			}
			return false
		}
		switch {
		case args[0] == "get" && args[1] == "services":
			return servertest.Out(services, 0)
		case args[0] == "get" && args[1] == "pods":
			if has("--selector=app=web") {
				return servertest.Out(kobj.Obj{"items": []any{webPod}}, 0)
			}
			return servertest.Out(kobj.Obj{"items": []any{mqPod}}, 0)
		case has("secret") && has("orders-login"):
			return servertest.Out(kobj.Obj{"data": kobj.Obj{"pass": base64.StdEncoding.EncodeToString([]byte("s3cret/+"))}}, 0)
		}
		return servertest.Out(kobj.Obj{"items": []any{}}, 0)
	})
	list := f.Get("/api/rabbitmq?context=dev&namespace=*")
	if list.Status != 200 {
		t.Fatalf("list %d %v", list.Status, list.Value)
	}
	items := list.Value["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items %v", items)
	}
	item := items[0].(map[string]any)
	got := []any{item["id"], item["port"], item["kind"], item["login"].(map[string]any)["password"]}
	if !reflect.DeepEqual(got, []any{"mq/orders", 15672.0, "RabbitMQ image", "Secret orders-login › pass"}) {
		t.Fatalf("item %v", got)
	}
	if item["headless"] != false || item["scheme"] != "http" || item["version"] != "3.13-management" || item["amqpPort"] != 5672.0 || item["pod"] != "orders-0" ||
		!reflect.DeepEqual(item["pods"], map[string]any{"ready": 1.0, "total": 1.0}) {
		t.Fatalf("item fields %v", item)
	}
	for _, secret := range []string{"ops", "s3cret"} {
		if strings.Contains(string(list.Raw), secret) {
			t.Fatalf("list leaked %q: %s", secret, list.Raw)
		}
	}

	creds := f.Post("/api/rabbitmq/credentials", map[string]any{"context": "dev", "namespace": "mq", "service": "orders"})
	if creds.Status != 200 || creds.Value["username"] != "ops" || creds.Value["password"] != "s3cret/+" {
		t.Fatalf("credentials %d %v", creds.Status, creds.Value)
	}
	if !reflect.DeepEqual(creds.Value["source"], map[string]any{"username": "RABBITMQ_DEFAULT_USER on the container", "password": "Secret orders-login › pass"}) {
		t.Fatalf("source %v", creds.Value["source"])
	}
	if r := f.Post("/api/rabbitmq/credentials", map[string]any{"context": "dev", "namespace": "mq", "service": "web"}); r.Status != 404 {
		t.Fatalf("non-rabbit service %d", r.Status)
	}
	if r := f.Post("/api/rabbitmq/credentials", map[string]any{"context": "dev", "namespace": "mq", "service": "-x"}); r.Status != 400 {
		t.Fatalf("bad service %d", r.Status)
	}
	if r := f.Get("/api/rabbitmq?namespace=mq"); r.Status != 400 {
		t.Fatalf("missing context %d", r.Status)
	}
	if empty := servertest.New(t, nil).Get("/api/rabbitmq?context=dev"); empty.Status != 200 || string(empty.Raw) != `{"items":[]}` {
		t.Fatalf("empty %d %s", empty.Status, empty.Raw)
	}
}

func TestRabbitEnvFromFallsBackToDefaultWhenKeyIsMissing(t *testing.T) {
	services := kobj.Obj{"items": []any{kobj.Obj{"metadata": kobj.Obj{"name": "mq", "namespace": "mq"}, "spec": kobj.Obj{"selector": kobj.Obj{"app": "mq"}, "ports": []any{kobj.Obj{"name": "management", "port": 15672}}}}}}
	pod := kobj.Obj{"metadata": kobj.Obj{"name": "mq-0", "namespace": "mq"}, "spec": kobj.Obj{"containers": []any{kobj.Obj{"name": "broker", "image": "rabbitmq:4.1", "envFrom": []any{kobj.Obj{"secretRef": kobj.Obj{"name": "broker-env"}}}}}}, "status": kobj.Obj{"phase": "Running"}}
	f := servertest.NewArgs(t, func(args []string, _ server.RunOptions) server.Result {
		switch {
		case args[0] == "get" && args[1] == "services":
			return servertest.Out(services, 0)
		case args[0] == "get" && args[1] == "pods":
			return servertest.Out(kobj.Obj{"items": []any{pod}}, 0)
		}
		return servertest.Out(kobj.Obj{"data": kobj.Obj{"RABBITMQ_PASSWORD": base64.StdEncoding.EncodeToString([]byte("from-env"))}}, 0)
	})
	creds := f.Post("/api/rabbitmq/credentials", map[string]any{"context": "dev", "namespace": "mq", "service": "mq"})
	if creds.Status != 200 || creds.Value["username"] != "guest" || creds.Value["password"] != "from-env" {
		t.Fatalf("credentials %d %v", creds.Status, creds.Value)
	}
}
