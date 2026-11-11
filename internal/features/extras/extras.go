// Package extras serves the direct Prometheus queries (/api/prometheus) and the local AI
// assistant (/api/ai).
package extras

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/textutil"
)

// Direct Prometheus queries (/api/prometheus) and the local AI assistant (/api/ai). Errors here are
// plain errors, so they answer 500 and are logged, as the Node extras did.

// backend is what the two routes need from the server: the preferences and the command runner.
type backend interface {
	server.Preferences
	server.Runner
}

func init() {
	server.RegisterRoutes(func(b *server.Backend, q *server.Request) (any, int, bool, error) {
		switch {
		case q.Method == "POST" && q.Route == "/api/prometheus":
			v, err := routePrometheusDirect(b, q)
			return v, 200, true, err
		case q.Method == "POST" && q.Route == "/api/ai":
			v, err := routeAI(b, q)
			return v, 200, true, err
		}
		return nil, 0, false, nil
	})
}

const serviceResponseLimit = 12 * 1024 * 1024

var shortTextRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:@/+ -]{0,253}$`)

func shortText(v any, label string) (string, error) {
	s, ok := v.(string)
	if !ok || !shortTextRE.MatchString(s) {
		return "", fmt.Errorf("Invalid %s", label)
	}
	return s, nil
}

// validateServiceURL accepts an http(s) URL without embedded credentials or a fragment.
func validateServiceURL(input string) (*url.URL, error) {
	u, err := url.Parse(input)
	if err != nil || u.Scheme == "" {
		return nil, errors.New("Invalid URL")
	}
	password, _ := u.User.Password()
	if (u.Scheme != "http" && u.Scheme != "https") || (u.User != nil && (u.User.Username() != "" || password != "")) || u.Fragment != "" {
		return nil, errors.New("Use an HTTP(S) service URL without embedded credentials.")
	}
	if u.Host == "" {
		return nil, errors.New("Invalid URL")
	}
	return u, nil
}

// serviceClient never follows redirects.
var serviceClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("unexpected redirect") }}

// jsonFetch reads a JSON document from a user-configured service: 15 s, 12 MiB, no redirects.
func jsonFetch(ctx context.Context, target string) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	res, err := serviceClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, serviceResponseLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > serviceResponseLimit {
		return nil, errors.New("Service response exceeds 12 MiB.")
	}
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("Service returned non-JSON response (HTTP %d).", res.StatusCode)
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		fields, _ := doc.(map[string]any)
		for _, key := range []string{"error", "message"} {
			if textutil.Truthy(fields[key]) {
				return nil, errors.New(textutil.JSString(fields[key]))
			}
		}
		return nil, fmt.Errorf("Service returned HTTP %d", res.StatusCode)
	}
	return json.RawMessage(data), nil
}

func routePrometheusDirect(b server.Preferences, q *server.Request) (any, error) {
	prefs, err := b.ReadPreferences()
	if err != nil {
		return nil, err
	}
	endpoint, _ := prefs["prometheusUrl"].(string)
	if endpoint == "" {
		return nil, errors.New("Configure your Prometheus endpoint in Settings first.")
	}
	u, err := validateServiceURL(endpoint)
	if err != nil {
		return nil, err
	}
	query := ""
	if textutil.Truthy(q.Body["query"]) {
		query = textutil.JSString(q.Body["query"])
	}
	if query == "" || textutil.JSLength(query) > 16000 {
		return nil, errors.New("A PromQL query of at most 16,000 characters is required.")
	}
	path := strings.TrimSuffix(u.Path, "/") + "/api/v1/query"
	if textutil.Truthy(q.Body["start"]) {
		path = strings.TrimSuffix(u.Path, "/") + "/api/v1/query_range"
	}
	params := u.Query()
	params.Set("query", query)
	if textutil.Truthy(q.Body["start"]) {
		step := "60"
		if textutil.Truthy(q.Body["step"]) {
			step = textutil.JSString(q.Body["step"])
		}
		params.Set("start", textutil.JSString(q.Body["start"]))
		params.Set("end", jsStringOrUndefined(q.Body, "end"))
		params.Set("step", step)
	}
	u.Path, u.RawPath, u.RawQuery = path, "", params.Encode()
	return jsonFetch(q.Ctx, u.String())
}

func jsStringOrUndefined(body map[string]any, key string) string {
	if v, ok := body[key]; ok {
		return textutil.JSString(v)
	}
	return "undefined"
}

var aiArgs = map[string][]string{
	"codex":    {"exec", "--skip-git-repo-check", "--sandbox", "read-only", "-"},
	"claude":   {"-p"},
	"gemini":   {},
	"opencode": {"run"},
}

// windowsWrapperUnsafeRE matches characters cmd.exe would interpret inside a .cmd or .bat wrapper call.
var windowsWrapperUnsafeRE = regexp.MustCompile(`[\r\n%!&|<>^"]`)

func routeAI(b backend, q *server.Request) (any, error) {
	prefs, err := b.ReadPreferences()
	if err != nil {
		return nil, err
	}
	var command any = q.Body["command"]
	if !textutil.Truthy(command) {
		command = prefs["aiCommand"]
	}
	if !textutil.Truthy(command) {
		command = "codex"
	}
	name, _ := command.(string)
	args, supported := aiArgs[name]
	if !supported {
		return nil, errors.New("Select a supported installed AI CLI.")
	}
	prompt := ""
	if textutil.Truthy(q.Body["prompt"]) {
		prompt = textutil.JSTrim(textutil.JSString(q.Body["prompt"]))
	}
	if prompt == "" || textutil.JSLength(prompt) > 32000 {
		return nil, errors.New("Enter a prompt of at most 32,000 characters.")
	}
	contextLine := ""
	if textutil.Truthy(q.Body["context"]) {
		text, err := shortText(q.Body["context"], "context")
		if err != nil {
			return nil, err
		}
		contextLine = "Selected Kubernetes context: " + text + ".\n"
	}
	input := "You are helping with Kubernetes. This request comes from Rubban. Do not change any resource or execute mutations without asking the user. Do not read or print credentials or secret values.\n" + contextLine + "\n" + prompt + "\n"
	res, err := runExternal(q.Ctx, b, name, args, server.RunOptions{Input: input, Timeout: 180 * time.Second, MaxBytes: 2 * 1024 * 1024})
	if err != nil {
		return nil, err
	}
	output := res.Stdout
	if output == "" {
		output = res.Stderr
	}
	return kobj.Obj{"output": output}, nil
}

// runExternal runs a CLI found on PATH. On Windows a .cmd or .bat wrapper is refused when any argument
// could be reinterpreted by cmd.exe.
func runExternal(ctx context.Context, r server.Runner, name string, args []string, opts server.RunOptions) (server.Result, error) {
	command := server.FindExecutable(name, "")
	if command == "" {
		return server.Result{}, fmt.Errorf("%s CLI is not installed or is not on PATH. Install it and authenticate with your own account.", name)
	}
	if runtime.GOOS == "windows" {
		if ext := strings.ToLower(command[max(0, len(command)-4):]); ext == ".cmd" || ext == ".bat" {
			for _, arg := range append([]string{command}, args...) {
				if windowsWrapperUnsafeRE.MatchString(arg) {
					return server.Result{}, errors.New("This value cannot be passed to a Windows command wrapper.")
				}
			}
		}
	}
	return r.Run(ctx, command, args, opts)
}
