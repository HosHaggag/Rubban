package features_test

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	_ "github.com/HosHaggag/rubban/internal/features"
	"github.com/HosHaggag/rubban/internal/server/servertest"
	"github.com/coder/websocket"
)

// Every moved feature must still be reachable through a Backend built the way the binary builds
// it: importing this package registers each one's routes. A route that answers 404 here is a
// package missing from the import list above.
func TestEveryFeatureRegistersItsRoutes(t *testing.T) {
	f := servertest.New(t, nil)
	for _, c := range []struct{ method, route string }{
		{"POST", "/api/access/check"},
		{"GET", "/api/addons/catalog"},
		{"GET", "/api/addons"},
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
		{"GET", "/api/volumes"},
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

// The same for the WebSocket paths moved features claim with server.RegisterStream: an unclaimed
// path refuses the upgrade with 404. Each request is invalid, so nothing is started.
func TestEveryFeatureRegistersItsStreams(t *testing.T) {
	f := servertest.New(t, nil)
	for _, path := range []string{"/api/logs", "/api/terminal?cols=1"} {
		u, _ := url.Parse("ws" + strings.TrimPrefix(f.Conn.URL, "http") + path)
		q := u.Query()
		q.Set("token", f.Conn.Token)
		u.RawQuery = q.Encode()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		ws, res, err := websocket.Dial(ctx, u.String(), nil)
		cancel()
		if err != nil {
			status := 0
			if res != nil {
				status = res.StatusCode
			}
			t.Errorf("%s is not registered: %d %v", path, status, err)
			continue
		}
		ws.CloseNow()
	}
}
