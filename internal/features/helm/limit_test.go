package helm

import (
	"context"
	"strings"
	"testing"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/server"
)

type stoppedHelm struct{}

func (stoppedHelm) Helm(context.Context, []string, server.RunOptions) (server.Result, error) {
	return server.Result{}, apierr.New("Command timed out after 3600000 ms", 504)
}

// A helm that had to be stopped leaves a release that refuses the next upgrade: the message says so and
// what to do, not how many milliseconds it was.
func TestAStoppedHelmSaysWhatItMayHaveLeftBehind(t *testing.T) {
	_, err := helmMutation(stoppedHelm{}, &server.Request{Ctx: context.Background(), Body: map[string]any{"action": "upgrade", "context": "dev", "namespace": "apps", "name": "web", "chart": "stable/web"}})
	if apierr.StatusOf(err) != 504 || !strings.Contains(err.Error(), "may be left pending") || !strings.Contains(err.Error(), "roll it back") {
		t.Fatalf("%v", err)
	}
	_, err = helmMutation(stoppedHelm{}, &server.Request{Ctx: context.Background(), Body: map[string]any{"action": "repo-update"}})
	if err == nil || strings.Contains(err.Error(), "release") {
		t.Fatalf("a repository update has no release: %v", err)
	}
}
