// Package snapshot serves the bounded log reads of the incident snapshot: GET /api/logs/tail.
package snapshot

import (
	"errors"
	"strings"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/features/logs"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/validate"
)

// Bounded log reads for the incident snapshot (/api/logs/tail): the last N lines of one container,
// or of its previous run, as one JSON answer instead of a WebSocket stream. kubectl runs with
// --follow=false, a byte cap and a timeout, so a chatty container cannot hold the request open.
//
// The newest logTailBytes are kept, and cut here: kubectl's --limit-bytes would keep the oldest of the
// tail, because the API server takes the last lines first and then stops after so many bytes. A line of a
// container log is at most 16 KiB on the node, so the 500 lines a report asks for stay below logReadBytes.

const (
	logTailBytes   = 512 * 1024
	logReadBytes   = 16 * 1024 * 1024
	logTailTimeout = 20 * time.Second
)

func init() {
	server.RegisterRoutes(func(b *server.Backend, q *server.Request) (any, int, bool, error) {
		if q.Method != "GET" || q.Route != "/api/logs/tail" {
			return nil, 0, false, nil
		}
		v, err := routeLogTail(b, q)
		return v, 200, true, err
	})
}

// logTailArgs builds the kubectl command for one container's bounded tail.
func logTailArgs(query map[string]string) ([]string, error) {
	if query["selector"] != "" {
		return nil, apierr.Bad("A log tail reads one pod; selectors are not supported")
	}
	if query["container"] == "" || query["container"] == "*" {
		return nil, apierr.Bad("Name the container to read")
	}
	var tail any
	if v, ok := query["tail"]; ok {
		tail = v
	}
	if _, err := validate.Integer(tail, "tail lines", 1, 5000, validate.Fallback(100)); err != nil {
		return nil, err
	}
	params := map[string]string{}
	for k, v := range query {
		params[k] = v
	}
	params["follow"] = "false"
	delete(params, "since")
	delete(params, "timestamps")
	return logs.Args(params)
}

// newestLines drops lines from the top until the rest is at most limit bytes, and reports whether it
// dropped any. Of a last line that is longer than limit on its own, the beginning is kept.
func newestLines(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	at := len(text) - limit
	if i := strings.IndexByte(text[at-1:], '\n'); i >= 0 && at+i < len(text) {
		return text[at+i:], true
	}
	last := text[strings.LastIndexByte(text[:len(text)-1], '\n')+1:]
	return strings.ToValidUTF8(last[:min(limit, len(last))], ""), true
}

func routeLogTail(kubectl server.Kubectl, q *server.Request) (any, error) {
	args, err := logTailArgs(q.Query)
	if err != nil {
		return nil, err
	}
	previous := q.Query["previous"] == "true"
	res, err := kubectl.Kube(q.Ctx, args, server.RunOptions{Timeout: logTailTimeout, MaxBytes: logReadBytes})
	if err != nil {
		// A container that has not started yet, or has no previous run, has no logs to read: that is an
		// answer for the report, not a failure.
		var re *server.RunError
		if errors.As(err, &re) {
			if detail := strings.TrimSpace(re.Result.Stderr); logsUnavailable(detail) {
				return kobj.Obj{"text": "", "unavailable": apierr.FirstLine(detail), "previous": previous}, nil
			}
		}
		return nil, err
	}
	// The kubelet answers with this single line, as log text, when the container is already gone.
	if line := strings.TrimSpace(res.Stdout); strings.HasPrefix(line, "unable to retrieve container logs for ") && !strings.Contains(line, "\n") {
		return kobj.Obj{"text": "", "unavailable": "the container was removed before its logs could be read", "previous": previous}, nil
	}
	text, truncated := newestLines(res.Stdout, logTailBytes)
	return kobj.Obj{"text": text, "truncated": truncated, "previous": previous}, nil
}

// logsUnavailable reports kubectl's answer for a container without logs: no previous run yet, or a
// container still waiting to start (image pull, configuration error, scheduling).
func logsUnavailable(message string) bool {
	return (strings.Contains(message, "previous terminated container") && strings.Contains(message, "not found")) ||
		strings.Contains(message, "is waiting to start") || strings.Contains(message, "ContainerCreating") ||
		strings.Contains(message, "PodInitializing")
}
