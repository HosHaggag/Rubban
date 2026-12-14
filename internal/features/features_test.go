package features_test

import (
	"testing"

	_ "github.com/HosHaggag/rubban/internal/features"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

// Every moved feature must still be reachable through a Backend built the way the binary builds
// it: importing this package registers each one's routes. A route that answers 404 here is a
// package missing from the import list above.
func TestEveryFeatureRegistersItsRoutes(t *testing.T) {
	f := servertest.New(t, nil)
	for _, c := range []struct{ method, route string }{
		{"POST", "/api/access/check"},
		{"POST", "/api/argocd"},
		{"POST", "/api/compare"},
		{"POST", "/api/ai"},
		{"POST", "/api/prometheus"},
		{"GET", "/api/helm"},
		{"GET", "/api/metrics"},
		{"GET", "/api/prometheus/provider"},
		{"POST", "/api/rightsizing/history"},
		{"GET", "/api/search"},
		{"GET", "/api/forwards"},
		{"GET", "/api/rabbitmq"},
		{"GET", "/api/logs/tail"},
		{"GET", "/api/timeline/config"},
	} {
		var body any
		if c.method == "POST" {
			body = map[string]any{}
		}
		if res := f.Do(c.method, c.route, body, nil); res.Status == 404 {
			t.Errorf("%s %s is not registered", c.method, c.route)
		}
	}
}
