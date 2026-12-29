package snapshot

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/server/servertest"
)

func TestLogTailArgs(t *testing.T) {
	args, err := logTailArgs(map[string]string{"context": "dev", "namespace": "shop", "pod": "web-1", "container": "app", "tail": "50", "previous": "true", "follow": "true", "since": "60", "timestamps": "true"})
	want := []string{"--context=dev", "--namespace=shop", "logs", "web-1", "--follow=false", "--tail=50", "--container=app", "--previous=true"}
	if err != nil || !reflect.DeepEqual(args, want) {
		t.Fatalf("%v %v", args, err)
	}
	for name, query := range map[string]map[string]string{
		"selector":       {"context": "dev", "namespace": "shop", "selector": "app=web", "container": "app"},
		"no container":   {"context": "dev", "namespace": "shop", "pod": "web-1"},
		"all containers": {"context": "dev", "namespace": "shop", "pod": "web-1", "container": "*"},
		"tail too large": {"context": "dev", "namespace": "shop", "pod": "web-1", "container": "app", "tail": "100000"},
		"tail zero":      {"context": "dev", "namespace": "shop", "pod": "web-1", "container": "app", "tail": "0"},
		"bad pod":        {"context": "dev", "namespace": "shop", "pod": "--all", "container": "app"},
		"bad previous":   {"context": "dev", "namespace": "shop", "pod": "web-1", "container": "app", "previous": "yes"},
		"no context":     {"namespace": "shop", "pod": "web-1", "container": "app"},
	} {
		if _, err := logTailArgs(query); err == nil {
			t.Errorf("%s: accepted %v", name, query)
		}
	}
}

func TestLogTailRoute(t *testing.T) {
	f := servertest.NewArgs(t, func(args []string, opts server.RunOptions) server.Result {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "logs crashing") && strings.Contains(joined, "--previous=true"):
			return server.Result{Stdout: "starting\npanic: connection refused\n"}
		case strings.Contains(joined, "logs fresh") && strings.Contains(joined, "--previous=true"):
			return server.Result{Stderr: `Error from server (BadRequest): previous terminated container "app" in pod "fresh" not found`, Code: 1}
		case strings.Contains(joined, "logs pulling"):
			return server.Result{Stderr: `Error from server (BadRequest): container "app" in pod "pulling" is waiting to start: trying and failing to pull image`, Code: 1}
		case strings.Contains(joined, "logs removed"):
			return server.Result{Stdout: "unable to retrieve container logs for containerd://c60c7bda\n"}
		case strings.Contains(joined, "logs broken"):
			return server.Result{Stderr: "error: You must be logged in to the server (Unauthorized)", Code: 1}
		}
		return server.Result{Stdout: "line 1\nline 2\n"}
	})
	res := f.Get("/api/logs/tail?context=dev&namespace=shop&pod=web-1&container=app&tail=2")
	if res.Status != 200 || res.Value["text"] != "line 1\nline 2\n" || res.Value["previous"] != false || res.Value["truncated"] != false {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
	if call := f.Last(); call.Opts.Timeout != logTailTimeout || call.Opts.MaxBytes != logReadBytes || !strings.Contains(strings.Join(call.Args, " "), "--follow=false --tail=2") {
		t.Fatalf("%+v", call)
	}
	res = f.Get("/api/logs/tail?context=dev&namespace=shop&pod=crashing&container=app&previous=true")
	if res.Status != 200 || !strings.Contains(res.Value["text"].(string), "panic") || res.Value["previous"] != true {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
	res = f.Get("/api/logs/tail?context=dev&namespace=shop&pod=fresh&container=app&previous=true")
	if res.Status != 200 || res.Value["text"] != "" || !strings.Contains(res.Value["unavailable"].(string), "previous terminated container") {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
	res = f.Get("/api/logs/tail?context=dev&namespace=shop&pod=pulling&container=app")
	if res.Status != 200 || !strings.Contains(res.Value["unavailable"].(string), "waiting to start") {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
	res = f.Get("/api/logs/tail?context=dev&namespace=shop&pod=removed&container=app&previous=true")
	if res.Status != 200 || res.Value["text"] != "" || !strings.Contains(res.Value["unavailable"].(string), "removed") {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
	if res = f.Get("/api/logs/tail?context=dev&namespace=shop&pod=broken&container=app"); res.Status != 502 {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
	if res = f.Get("/api/logs/tail?context=dev&namespace=shop&selector=app%3Dweb&container=app"); res.Status != 400 {
		t.Fatalf("%d %v", res.Status, res.Value)
	}
	if res = f.Do("POST", "/api/logs/tail?context=dev&namespace=shop&pod=web-1&container=app", map[string]any{}, nil); res.Status == 200 {
		t.Fatalf("POST accepted: %v", res.Value)
	}
}

// The API server takes the last lines first and then stops after limitBytes, so a byte limit on a long
// tail cuts its end: the fatal line of a crash was the one missing from the report.
func TestALongLogTailKeepsItsNewestLines(t *testing.T) {
	tail := func(lines, size int) string {
		var b strings.Builder
		for i := 1; i < lines; i++ {
			fmt.Fprintf(&b, "%04d %s\n", i, strings.Repeat("é", size/2))
		}
		return b.String() + "panic: the last line\n"
	}
	var log string
	f := servertest.NewArgs(t, func(args []string, _ server.RunOptions) server.Result {
		out := log
		for _, a := range args {
			if n, err := strconv.Atoi(strings.TrimPrefix(a, "--limit-bytes=")); err == nil && len(out) > n {
				out = out[:n]
			}
		}
		return server.Result{Stdout: out}
	})
	read := func() (string, bool) {
		res := f.Get("/api/logs/tail?context=dev&namespace=shop&pod=web-1&container=app&tail=100")
		if res.Status != 200 {
			t.Fatalf("%d %s", res.Status, res.Raw)
		}
		return res.Value["text"].(string), res.Value["truncated"].(bool)
	}
	log = tail(100, 6000)
	text, truncated := read()
	if !strings.HasSuffix(text, "\npanic: the last line\n") || !truncated || len(text) > logTailBytes || len(text) < logTailBytes-7000 {
		t.Errorf("a 600 KB tail: %d bytes ending %q, truncated %v", len(text), text[max(0, len(text)-40):], truncated)
	}
	if first, _, _ := strings.Cut(text, "\n"); len(first) != 6005 {
		t.Errorf("it starts in the middle of a line: %q", first[:min(20, len(first))])
	}
	log = tail(100, 600)
	if text, truncated = read(); text != log || truncated {
		t.Errorf("a short tail is cut: %d of %d bytes, truncated %v", len(text), len(log), truncated)
	}
	// Of one line longer than all that is kept, the beginning: its keys stay with their values, which is
	// what the report's redaction goes by.
	log = "before\n" + strings.Repeat("é", logTailBytes) + "\n"
	if text, truncated = read(); !strings.HasPrefix(text, "éé") || len(text) > logTailBytes || !truncated || !utf8.ValidString(text) || strings.ContainsRune(text, utf8.RuneError) {
		t.Errorf("one very long line: %d bytes, truncated %v", len(text), truncated)
	}
}
