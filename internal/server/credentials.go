package server

import (
	"context"
	"errors"
	"os/exec"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/validate"
)

// Credential health: when a context's credentials are expired or its exec plugin fails, the API says
// so (Problem.Code "credentials", the auth block of /api/contexts) and names the one command that
// fixes it. The sign-in command runs in Rubban's terminal dock from a fixed allowlist of presets.

// authFailure is the classification of an error message that points at credentials.
type authFailure struct {
	Kind    string `json:"kind"`   // exec-plugin or unauthorized
	Plugin  string `json:"plugin"` // gke-gcloud-auth-plugin, kubelogin, aws, aws-iam-authenticator, oidc-login or ""
	Message string `json:"message"`
}

var execFailedRE = regexp.MustCompile(`exec: executable (\S+) failed`)

// authRules are tried in order; the first match wins, so the specific patterns come before the
// generic ones.
var authRules = []struct {
	re     *regexp.Regexp
	kind   string
	plugin string
}{
	{regexp.MustCompile(`(?i)Reauthentication (is )?required|RefreshError`), "exec-plugin", "gke-gcloud-auth-plugin"},
	{regexp.MustCompile(`(?i)AADSTS\d{3,}|please run:? ?az login`), "exec-plugin", "kubelogin"},
	{regexp.MustCompile(`ExpiredToken|SSO session|aws sso login`), "exec-plugin", "aws"},
	{regexp.MustCompile(`invalid_grant`), "exec-plugin", ""},
	{regexp.MustCompile(`(?i)\boidc(-login)?: `), "exec-plugin", "oidc-login"},
	{execFailedRE, "exec-plugin", ""},
	{regexp.MustCompile(`getting credentials: `), "exec-plugin", ""},
	{regexp.MustCompile(`the server has asked for the client to provide credentials`), "unauthorized", ""},
	{regexp.MustCompile(`(?m)^\s*Unauthorized\s*$|\(Unauthorized\)|You must be logged in to the server`), "unauthorized", ""},
}

// promptedRE matches kubectl asking for a user name or password, which it does for a context whose
// user has no credentials at all; with stdin closed it then fails with a bare "error: EOF".
var promptedRE = regexp.MustCompile(`Please enter (Username|Password)`)

// noCredentials is the message for such a context, instead of "error: EOF".
func noCredentials(kubeContext string) string {
	who := "This context"
	if kubeContext != "" {
		who = "“" + kubeContext + "”"
	}
	return who + " has no credentials: its user in the kubeconfig has no token, client certificate or sign-in command, so kubectl asked for a user name and password. Add credentials to that user in the kubeconfig (or import a kubeconfig that has them), then retry."
}

// knownPlugins maps an exec command (without directory or .exe) to the plugin name the API reports.
var knownPlugins = map[string]string{
	"gke-gcloud-auth-plugin": "gke-gcloud-auth-plugin",
	"kubelogin":              "kubelogin",
	"aws":                    "aws",
	"aws-iam-authenticator":  "aws-iam-authenticator",
	"kubectl-oidc_login":     "oidc-login",
	"kubectl-oidc-login":     "oidc-login",
}

// commandBase is the lower-case file name of an executable without its extension.
func commandBase(command string) string {
	command = strings.ReplaceAll(command, `\`, "/")
	base := strings.ToLower(path.Base(command))
	for _, ext := range []string{".exe", ".cmd", ".bat"} {
		base = strings.TrimSuffix(base, ext)
	}
	return base
}

func classifyAuthFailure(message string) (authFailure, bool) {
	for _, rule := range authRules {
		if !rule.re.MatchString(message) {
			continue
		}
		failure := authFailure{Kind: rule.kind, Plugin: rule.plugin, Message: apierr.FirstLine(strings.TrimSpace(message))}
		if m := execFailedRE.FindStringSubmatch(message); m != nil {
			if plugin, ok := knownPlugins[commandBase(m[1])]; ok {
				failure.Plugin = plugin
			}
		}
		return failure, true
	}
	return authFailure{}, false
}

// authStatus is what the backend currently believes about one context's credentials.
type authStatus struct {
	Status  string // ok, expired
	Message string
	Plugin  string
	Since   time.Time
}

type authBook struct {
	mu       sync.Mutex
	state    map[string]authStatus
	sessions map[*watchSession]string // the open /api/watch sockets and their contexts
}

// tell sends a context's credential state to its open pages: they mark an expired context from their
// own failed requests too, but only the server sees a request work again. The caller holds mu.
func (a *authBook) tell(kubeContext string) {
	for s, name := range a.sessions {
		if name == kubeContext {
			s.send(a.message(kubeContext))
		}
	}
}

func (a *authBook) message(kubeContext string) kobj.Obj {
	st := a.state[kubeContext]
	return kobj.Obj{"type": "auth", "status": st.Status, "message": st.Message, "plugin": st.Plugin}
}

// followAuth tells a watch socket when its context's credentials expire or work again, beginning with
// an expiry that is known already.
func (b *Backend) followAuth(s *watchSession, kubeContext string) {
	b.auth.mu.Lock()
	defer b.auth.mu.Unlock()
	if b.auth.sessions == nil {
		b.auth.sessions = map[*watchSession]string{}
	}
	b.auth.sessions[s] = kubeContext
	if b.auth.state[kubeContext].Status == "expired" {
		s.send(b.auth.message(kubeContext))
	}
}

func (b *Backend) unfollowAuth(s *watchSession) {
	b.auth.mu.Lock()
	defer b.auth.mu.Unlock()
	delete(b.auth.sessions, s)
}

// noteAuthFailure records expired credentials for a context.
func (b *Backend) noteAuthFailure(kubeContext string, failure authFailure) {
	if kubeContext == "" {
		return
	}
	b.auth.mu.Lock()
	defer b.auth.mu.Unlock()
	if b.auth.state == nil {
		b.auth.state = map[string]authStatus{}
	}
	since := time.Now()
	old := b.auth.state[kubeContext]
	if old.Status == "expired" {
		since = old.Since
	}
	b.auth.state[kubeContext] = authStatus{Status: "expired", Message: failure.Message, Plugin: failure.Plugin, Since: since}
	if old.Status != "expired" {
		b.auth.tell(kubeContext)
	}
}

// ClearAuth marks a context's credentials as working: a request to its cluster was answered.
func (b *Backend) ClearAuth(kubeContext string) {
	if kubeContext == "" {
		return
	}
	b.auth.mu.Lock()
	defer b.auth.mu.Unlock()
	if b.auth.state == nil {
		b.auth.state = map[string]authStatus{}
	}
	old := b.auth.state[kubeContext].Status
	if old == "ok" {
		return
	}
	b.auth.state[kubeContext] = authStatus{Status: "ok", Since: time.Now()}
	if old == "expired" {
		b.auth.tell(kubeContext)
	}
}

func (b *Backend) authOf(kubeContext string) authStatus {
	b.auth.mu.Lock()
	defer b.auth.mu.Unlock()
	return b.auth.state[kubeContext]
}

// forgetAuth drops everything known about a context (an explicit recheck starts from "unknown").
func (b *Backend) forgetAuth(kubeContext string) {
	b.auth.mu.Lock()
	defer b.auth.mu.Unlock()
	delete(b.auth.state, kubeContext)
}

// TagCredentials marks a failed request's Problem with the credentials code when its message
// classifies, and remembers the request's context (when it names one) as expired.
func (b *Backend) TagCredentials(err error, kubeContext string) error {
	var p *apierr.Problem
	if !errors.As(err, &p) {
		return err
	}
	if p.Code == "" {
		failure, matched := classifyAuthFailure(p.Msg)
		if !matched {
			return err
		}
		p.Code, p.Plugin = "credentials", failure.Plugin
	}
	if p.Code == "credentials" {
		if p.Context == "" {
			p.Context = kubeContext
		}
		b.noteAuthFailure(kubeContext, authFailure{Kind: "exec-plugin", Plugin: p.Plugin, Message: apierr.FirstLine(p.Msg)})
	}
	return err
}

// contextOfArgs finds the --context= flag of a kubectl or helm command line.
func contextOfArgs(args []string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "--context="); ok {
			return v
		}
		if v, ok := strings.CutPrefix(a, "--kube-context="); ok {
			return v
		}
	}
	return ""
}

// --- remedies -------------------------------------------------------------------------------

// An AWS profile name from the kubeconfig; it must not start with a dash, or aws would read it as an option.
var profileRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$`)

// remedy is the sign-in command offered for a context.
type remedy struct {
	Preset  string
	Label   string
	Profile string
}

func (r remedy) view() kobj.Obj {
	out := kobj.Obj{"preset": r.Preset, "label": r.Label}
	if r.Profile != "" {
		out["profile"] = r.Profile
	}
	return out
}

var genericRemedy = remedy{Label: "Sign in with your identity provider, then retry"}

// remedyForUser reads the exec plugin of a kubeconfig user (users[].user). Only the command, its
// arguments and its environment names/values are looked at; tokens are never part of an exec config.
func remedyForUser(user kobj.Obj) remedy {
	exe := kobj.ObjOf(user["exec"])
	if exe == nil {
		return genericRemedy
	}
	command := commandBase(kobj.StrOf(exe["command"]))
	switch command {
	case "gke-gcloud-auth-plugin", "gcloud":
		return remedy{Preset: "gcloud-login", Label: "gcloud auth login"}
	case "kubelogin", "az":
		return remedy{Preset: "az-login", Label: "az login"}
	case "aws", "aws-iam-authenticator":
		profile := ""
		for _, item := range kobj.ListOf(exe["env"]) {
			e := kobj.ObjOf(item)
			if kobj.StrOf(e["name"]) == "AWS_PROFILE" {
				profile = kobj.StrOf(e["value"])
			}
		}
		if profile == "" {
			args := kobj.ListOf(exe["args"])
			for i, a := range args {
				if kobj.StrOf(a) == "--profile" && i+1 < len(args) {
					profile = kobj.StrOf(args[i+1])
				}
			}
		}
		if profile != "" && !profileRE.MatchString(profile) {
			profile = ""
		}
		label := "aws sso login"
		if profile != "" {
			label += " --profile " + profile
		}
		return remedy{Preset: "aws-sso-login", Label: label, Profile: profile}
	}
	return genericRemedy
}

// remediesOf maps every context of a `kubectl config view` document to its remedy.
func remediesOf(doc kobj.Obj) map[string]remedy {
	users := map[string]kobj.Obj{}
	for _, it := range kobj.ListOf(doc["users"]) {
		item := kobj.ObjOf(it)
		users[kobj.StrOf(item["name"])] = kobj.ObjOf(item["user"])
	}
	out := map[string]remedy{}
	for _, it := range kobj.ListOf(doc["contexts"]) {
		item := kobj.ObjOf(it)
		out[kobj.StrOf(item["name"])] = remedyForUser(users[kobj.StrOf(kobj.ObjOf(item["context"])["user"])])
	}
	return out
}

// remedyOfContext asks kubectl for the context's remedy.
func (b *Backend) remedyOfContext(ctx context.Context, kubeContext string) (remedy, error) {
	res, err := b.Kube(ctx, []string{"config", "view", "--output=json"}, RunOptions{})
	if err != nil {
		return remedy{}, err
	}
	doc, err := parseObject(res, "kubectl")
	if err != nil {
		return remedy{}, err
	}
	r, ok := remediesOf(doc)[kubeContext]
	if !ok {
		return remedy{}, apierr.Bad("Unknown context")
	}
	return r, nil
}

// authView is the auth block of /api/contexts.
func (b *Backend) authView(kubeContext string, r remedy) kobj.Obj {
	st := b.authOf(kubeContext)
	status := st.Status
	if status == "" {
		status = "unknown"
	}
	return kobj.Obj{"status": status, "message": st.Message, "plugin": st.Plugin, "remedy": r.view()}
}

// --- terminal presets -----------------------------------------------------------------------

// SignInPlan resolves a terminal run= preset to the command line it stands for. Only these presets
// exist; the AWS profile comes from the context's own kubeconfig, never from the client.
func (b *Backend) SignInPlan(ctx context.Context, preset, kubeContext string) (string, []string, error) {
	switch preset {
	case "gcloud-login":
		return lookSignInTool("gcloud", "auth", "login")
	case "az-login":
		return lookSignInTool("az", "login")
	case "aws-sso-login":
		r, err := b.remedyOfContext(ctx, kubeContext)
		if err != nil {
			return "", nil, err
		}
		if r.Preset != "aws-sso-login" {
			return "", nil, apierr.Bad("This cluster does not sign in with AWS")
		}
		args := []string{"sso", "login"}
		if r.Profile != "" {
			args = append(args, "--profile", r.Profile)
		}
		return lookSignInTool("aws", args...)
	}
	return "", nil, apierr.Bad("Unknown sign-in command")
}

// lookPath is replaced in tests.
var lookPath = exec.LookPath

// OverrideLookPath replaces the PATH lookup of the sign-in tools (gcloud, az, aws) and returns the
// function that restores the real one. It is for tests of the features that start a sign-in.
func OverrideLookPath(look func(name string) (string, error)) (restore func()) {
	old := lookPath
	lookPath = look
	return func() { lookPath = old }
}

func lookSignInTool(name string, args ...string) (string, []string, error) {
	p, err := lookPath(name)
	if err != nil {
		return "", nil, apierr.New(name+" was not found on your PATH; install it or sign in from your own terminal.", 400)
	}
	return p, args, nil
}

// --- routes ---------------------------------------------------------------------------------

func init() {
	RegisterRoutes(func(b *Backend, q *Request) (any, int, bool, error) {
		if q.Method != "POST" || q.Route != "/api/contexts/recheck" {
			return nil, 0, false, nil
		}
		kubeContext, err := validate.Text(q.Body["context"], "context")
		if err != nil {
			return nil, 0, true, err
		}
		b.forgetAuth(kubeContext)
		if b.live != nil {
			b.live.Invalidate(kubeContext)
		}
		return kobj.Obj{"ok": true}, 200, true, nil
	})
}
