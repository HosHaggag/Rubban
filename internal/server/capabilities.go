package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"

	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/logging"
	"github.com/coder/websocket"
)

// The capability interfaces are the slices of *Backend that feature packages ask for. A feature
// takes the narrowest one that covers what it calls, so its tests can use a fake with three
// methods instead of a whole Backend. *Backend satisfies all of them; the assertions at the end
// keep that true.

// Kubectl runs kubectl for a feature.
type Kubectl interface {
	Kube(ctx context.Context, args []string, opts RunOptions) (Result, error)
}

// Helm runs helm for a feature.
type Helm interface {
	Helm(ctx context.Context, args []string, opts RunOptions) (Result, error)
}

// Runner runs an arbitrary configured command with the server's limits and failure classification.
type Runner interface {
	Run(ctx context.Context, command string, args []string, opts RunOptions) (Result, error)
}

// Cluster reads objects and raw API paths from a cluster, through the live layer when it is on.
type Cluster interface {
	ListObjects(ctx context.Context, kubeContext, resource, namespace string, o ListOptions) (kobj.Obj, error)
	GetObject(ctx context.Context, kubeContext, resource, namespace, name string) (kobj.Obj, error)
	RawGet(ctx context.Context, kubeContext, apiPath string, o RawOptions) (any, error)
}

// TextReader reads an API path whose answer is not JSON, such as a pod's metrics page behind the API
// server's proxy.
type TextReader interface {
	RawText(ctx context.Context, kubeContext, apiPath string, o RawOptions) (string, error)
}

// Watches gives what a watch of the live layer already holds, so that a feature that reads a whole
// resource need not list it again.
type Watches interface {
	Watched(ctx context.Context, kubeContext, resource string) (list kobj.Obj, ok bool)
}

// Secrets reads the data of one Secret; nothing else ever returns Secret values.
type Secrets interface {
	ReadSecretData(ctx context.Context, kubeContext, namespace, name string) (map[string]any, error)
}

// Preferences reads the saved preferences.
type Preferences interface {
	ReadPreferences() (map[string]any, error)
}

// Tools resolves configured executables and the environment they run with.
type Tools interface {
	RequireTool(name string) (string, error)
	KubeEnv() []string
}

// Credentials tracks which contexts need to sign in again and how.
type Credentials interface {
	TagCredentials(err error, kubeContext string) error
	ClearAuth(kubeContext string)
	SignInPlan(ctx context.Context, preset, kubeContext string) (string, []string, error)
}

// WebSockets upgrades an authorised request to a socket.
type WebSockets interface {
	AcceptWS(w http.ResponseWriter, r *http.Request) (*websocket.Conn, error)
}

// Lifecycle lets long-running work notice Close and be cancelled by it.
type Lifecycle interface {
	IsClosed() bool
	TrackRun(cancel context.CancelFunc) func()
}

// Identities tells a long-lived session when its context name came to mean another server, and
// when it means the first one again.
type Identities interface {
	ServerAt(kubeContext string) (string, <-chan struct{})
	FollowServer(ctx context.Context, kubeContext string, report func(moved bool))
	ServerNow(ctx context.Context, kubeContext string) string
}

// ArgoCDPresence answers whether a cluster has Argo CD installed.
type ArgoCDPresence interface {
	HasArgoCD(ctx context.Context, kubeContext string) bool
}

// Served answers which kinds a cluster serves, from its discovery (kept for a few minutes;
// ForgetServed drops it).
type Served interface {
	ServedResources(ctx context.Context, kubeContext string) (map[string]bool, error)
	ServedNamespaced(ctx context.Context, kubeContext, resource string) (bool, error)
	ForgetServed(kubeContext string)
}

// LiveAPI sends one request through the live layer (the kubectl-proxy transport), for features
// that need a verb other than GET or the HTTP status of the answer. LiveReady reports whether
// the layer is on; without it LiveSend answers 503.
type LiveAPI interface {
	LiveReady() bool
	LiveSend(ctx context.Context, kubeContext, method, apiPath string, body any, o RawOptions) (json.RawMessage, int, error)
}

// Discovery lists API resources through kubectl when the live layer cannot.
type Discovery interface {
	DiscoverViaKubectl(ctx context.Context, base []string) (any, int, error)
}

// Processes tracks child processes so Close ends them.
type Processes interface {
	TrackProcess(proc *os.Process) func()
}

// Children starts long-running commands whose output is read as it arrives.
type Children interface {
	SpawnChild(command string, args, env []string, hooks ChildHooks) (ChildProc, error)
}

// Host is where a Backend runs: its data folder, logger and listening port.
type Host interface {
	DataDir() string
	Logger() *logging.Logger
	Port() int
}

var (
	_ Processes      = (*Backend)(nil)
	_ Children       = (*Backend)(nil)
	_ Host           = (*Backend)(nil)
	_ Kubectl        = (*Backend)(nil)
	_ Helm           = (*Backend)(nil)
	_ Runner         = (*Backend)(nil)
	_ Cluster        = (*Backend)(nil)
	_ TextReader     = (*Backend)(nil)
	_ Watches        = (*Backend)(nil)
	_ Secrets        = (*Backend)(nil)
	_ Preferences    = (*Backend)(nil)
	_ Tools          = (*Backend)(nil)
	_ Credentials    = (*Backend)(nil)
	_ WebSockets     = (*Backend)(nil)
	_ Lifecycle      = (*Backend)(nil)
	_ ArgoCDPresence = (*Backend)(nil)
	_ Served         = (*Backend)(nil)
	_ Discovery      = (*Backend)(nil)
	_ LiveAPI        = (*Backend)(nil)
)
