# Splitting `internal/server`

`internal/server` started as one package of about 19,000 lines (11,500 of code, 7,900 of tests).
It is being split in two phases. This file records what phase 1 did and what phase 2 should do,
so the second half can be done feature by feature, in any order, without rediscovering the
dependencies.

## Phase 1 (done): the helpers every file used

The pure helpers that had no business in a server package are now leaf packages. None of them
imports `internal/server`, and none keeps state.

| Package | What moved there | Was |
|---|---|---|
| `internal/apierr` | `Problem`, `New`, `Bad`, `StatusOf`, `ShortError`, `FirstLine` | `validate.go` (`problem`, `bad`, `statusOf`, `shortError`, `firstLine`; `errf` is gone, it was `fmt.Errorf`) |
| `internal/validate` | `Text`, `TextOpt`, `Name`, `Resource`, `Namespace`, `Selector`, `YAML`, `Chart`, `ContextArgs`, `NamespaceArgs`, `Integer`, `Fallback`, `CountAliases`, `SelectorRE` | `validate.go` (`validate*`, `contextArgs`, `namespaceArgs`, `integer`, `fb`, `countAliases`, `selectorRE`) |
| `internal/kobj` | `Obj`, `ObjOf`, `StrOf`, `ListOf`, `Names`, `RedactSecret`, `RedactSecretList`, `DeepCopy`, `LastApplied`, `ParseJSON`, `ParseObject` | `routes_core.go` (`obj`, `objOf`, `strOf`, `listOf`, `namesOf`, `redactSecret*`, `lastApplied`) and `compare.go` (`deepCopy`) |
| `internal/textutil` | `Truthy`, `JSString`, `NumOf`, `JSONUnit`, `CompactJSON`, `EncodeURIComponent`, `FormEncode`, `JSLength`, `JSTrim`, `FirstChars` | `actions_util.go` |
| `internal/procutil` | `Configure`, `Kill`, `CreateNoWindow` (Windows), `RandomHex`, `WriteFileAtomic` | `process_unix.go`, `process_windows.go`, `prefs.go` |
| `internal/yamlutil` | `ObjectYAML` | `yamlutil.go` |

`parseJSON` and `parseObject` stay in the server as one-line wrappers because they take a
command `Result`. `runner.go` stays because it reads the credential book (`credentials.go`) to
classify failures; it moves with the core in phase 2, not before.

The registration seam is exported, which phase 2 needs and nothing else uses yet:

- `Request` with the fields `Ctx`, `Method`, `Route`, `Query`, `Body`, `HTTP` and the accessor
  `Q(key)`.
- `RouteHandler` and `RegisterRoutes` in `routes_more.go`.

## Phase 2 (to do): one package per feature

### The rule

A feature package imports `internal/server`; `internal/server` never imports a feature. Each
feature registers its routes from `init()` with `server.RegisterRoutes`, exactly as the files do
today, so the dispatch code does not change. Because nothing in the binary would otherwise import
the feature packages, a small aggregator package `internal/features` imports them all for their
side effects:

```go
package features

import (
	_ "github.com/HosHaggag/rubban/internal/features/argocd"
	_ "github.com/HosHaggag/rubban/internal/features/helm"
	// ...
)
```

`cmd/rubban`, `internal/app` and any `internal/server` test that drives a feature route import
`internal/features`. Tests that belong to a feature move with it and import `server` for the
fixture; the fixture helpers in `server_test.go` (`newFixture`, `out`, `get`, `post`, `last`)
therefore need an exported form, for example an `internal/server/servertest` package, before
the first feature moves.

### What each feature needs from the Backend

Measured on the phase-1 tree: the Backend methods and fields each file group calls that are
defined outside the group. Everything a feature needs beyond its own files is in this table, so
the interface a feature package asks for is the row, not the whole Backend.

| Feature (files) | Backend methods used | Backend fields used | Suggested interface |
|---|---|---|---|
| argocd (`argocd.go`) | `kube` | – | `Kubectl` |
| helm (`routes_helm.go`) | `helm` | – | `Helm` |
| prometheus (`routes_prometheus.go`, `rightsizing.go`, `routes_metrics.go`) | `rawGet`, `listObjects`, `readPreferences`, `xstate` | – | `Cluster` + `Preferences`; `xstate` becomes the package's own cache keyed by `*Backend` (it already is a `sync.Map`) |
| rabbitmq (`rabbitmq.go`) | `listObjects`, `readSecretData`, `fwdOpenEmbedded` | – | `Cluster` + `Secrets` + a `Forwards` interface exported by the forwards package |
| search (`search.go`, `commands.go`) | `listObjects`, `hasArgoCD` | `search` (the index) | `Cluster` + `ArgoCDPresence`; the index moves out of the Backend struct into the package, keyed by `*Backend` |
| timeline (`timeline.go`) | `helm`, `rawGet`, `requireTool` | – | `Helm` + `Cluster` + `Tools` |
| compare (`compare.go`) | `getObject`, `tagCredentials` | – | `Cluster` + `Credentials` |
| accesscheck (`access_check.go`) | `kube`, `readPreferences`, `discoverViaKubectl` | `accessMemo` | `Kubectl` + `Preferences` + `Discovery`; the memo moves into the package |
| snapshot (`snapshot.go`) | `kube` | – | `Kubectl` |
| extras (`extras.go`) | `run`, `readPreferences` | – | `Runner` + `Preferences` |
| apply_preview (`apply_preview.go`) | `kube` | – | `Kubectl` (core candidate: it is part of apply) |
| forwards (`forwards.go`, `embedproxy.go`) | `isClosed`, `kubeEnv`, `requireTool`, `trackRun` | `dataDir`, `logger`, `port`, `procs` | `Lifecycle` + `Tools` + `Processes` + `Paths` |
| terminal (`terminal.go`, `pty_*.go`, `ws_terminal.go`) | `acceptWS`, `isClosed`, `kube`, `kubeEnv`, `requireTool`, `signInPlan` | `dataDir`, `procs`, `term` | `WebSockets` + `Kubectl` + `Tools` + `Credentials`; `term` state moves into the package |
| logs (`ws_logs.go`, `ws_logs_multi.go`) | `acceptWS`, `kubeEnv`, `listObjects`, `requireTool`, `spawnChild`, `tagCredentials` | `childSpawn`, `logPoll`, `logRestartDelay`, `opts`, `procs` | `WebSockets` + `Cluster` + `Tools` + `Processes`; the three test hooks become options of the package |
| watch (`ws_watch.go`) | `acceptWS`, `clearAuth`, `tagCredentials` | `live` | `WebSockets` + `Credentials` + `Live`; core candidate, it is the live layer's socket |
| desktop (`desktop.go`) | `acceptWS` | `opts` | `WebSockets` + the desktop hooks; core candidate |

The capability interfaces named in the last column, defined once in `internal/server` and
satisfied by `*Backend`:

```go
type Kubectl interface { Kube(ctx context.Context, args []string, o RunOptions) (Result, error) }
type Helm interface { Helm(ctx context.Context, args []string, o RunOptions) (Result, error) }
type Runner interface { Run(ctx context.Context, cmd string, args []string, o RunOptions) (Result, error) }
type Cluster interface {
	ListObjects(ctx context.Context, kubeContext, resource, namespace string, o ListOptions) (kobj.Obj, error)
	GetObject(ctx context.Context, kubeContext, resource, namespace, name string) (kobj.Obj, error)
	RawGet(ctx context.Context, kubeContext, apiPath string, o RawOptions) (any, error)
}
type Secrets interface { ReadSecretData(ctx context.Context, kubeContext, namespace, name string) (map[string]any, error) }
type Preferences interface { ReadPreferences() (map[string]any, error) }
type Tools interface { RequireTool(name string) (string, error); KubeEnv() []string }
type Credentials interface { TagCredentials(err error, kubeContext string) error; ClearAuth(kubeContext string); SignInPlan(...) }
type WebSockets interface { AcceptWS(w http.ResponseWriter, r *http.Request) (*websocket.Conn, error) }
type Lifecycle interface { IsClosed() bool; TrackRun(...) }
```

Exporting these methods on `*Backend` is the first commit of phase 2 (a gopls rename each,
the same way phase 1 renamed the helpers). Feature packages take the narrowest interface that
covers their row, which also makes their tests simpler: a fake needs three methods, not 117.

### Shared, Backend-free pieces still inside the server

These are used by more than one feature and should move before, or with, the first feature that
needs them from outside:

- `RawOptions`, `ListOptions` (`access.go`): request options for the cluster reads. Export with
  the `Cluster` interface.
- `liveReady`, `liveSend`, `liveFailure`, `settle`, `settled`, `trimOutput` (`actions_util.go`):
  `settle` and `trimOutput` are pure and can join `textutil` or a small `cmdutil`; the `live*`
  variables are test seams for the proxy transport and become part of the `Cluster` fake instead.
- `isClosed` (`ws_watch.go`) is used by six files and belongs to the core (`server.go`).
- `fwdSpec`, `fwdConsoleSpec`, `fwdStateOf` (`forwards.go`) are what rabbitmq needs; export them
  from the forwards package.
- `terminalSpec`, `terminalProcess`, `terminalPlan`, `exitCodeOf`, `utf8Carry` (`terminal.go`)
  are used only by the terminal group and move with it.
- `classifyAuthFailure`, `authFailure`, `contextOfArgs`, `remediesOf` (`credentials.go`) are core.

### Suggested order

1. Export the Backend methods in the table and define the capability interfaces (no moves).
2. Add `internal/server/servertest` with the fixture, and `internal/features` with no imports.
3. Move the leaf features that use one or two methods: argocd, snapshot, helm, extras, compare,
   timeline. Each is one commit: move files and tests, add the blank import, run `go test ./...`.
4. Move prometheus with rightsizing and metrics together (they share `xstate`), then search and
   accesscheck (they own state in the Backend struct today, which moves into the package).
5. Move forwards and embedproxy, then rabbitmq (it depends on forwards), then terminal and logs.
6. Leave `ws_watch.go`, `desktop.go`, `apply_preview.go`, `access.go`, `access_check`'s
   discovery, `credentials.go`, `kubeconfigs.go`, `runner.go`, `tools.go`, `shellenv.go`,
   `prefs.go`, `routes_core.go` and `routes_actions.go` in the core. That core is roughly 4,000
   lines of code, which is the size this package should have been.

Each step keeps the public surface used outside the package unchanged: `New`, `Options`,
`Connection`, `Backend`, `DesktopHooks` and `ApplyShellEnvironment`.
