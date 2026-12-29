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

## Phase 2a (done): the seam, the fixture and the six leaf features

Steps 1 to 3 of the order below are done:

- The nineteen Backend methods features call are exported (`Kube`, `Helm`, `Run`,
  `ListObjects`, `GetObject`, `RawGet`, `ReadSecretData`, `ReadPreferences`, `RequireTool`,
  `KubeEnv`, `TagCredentials`, `ClearAuth`, `SignInPlan`, `AcceptWS`, `IsClosed`, `TrackRun`,
  `HasArgoCD`, `DiscoverViaKubectl`, `SpawnChild`), and `capabilities.go` names the slices a
  feature asks for: `Kubectl`, `Helm`, `Runner`, `Cluster`, `Watches`, `Secrets`, `Preferences`,
  `Tools`, `Credentials`, `WebSockets`, `Lifecycle`, `ArgoCDPresence`, `Discovery`. A feature that needs
  two of them declares a small local `backend` interface that embeds both.
- Shared helpers the leaf features needed are exported from the core: `Settle`, `Settled`,
  `TrimOutput` (actions_util.go), `LogArgs` (ws_logs.go; now `logs.Args`), `FindExecutable` (tools.go),
  `MetadataOnlyAccept` (routes_metrics.go), `RunError` (runner.go). `parseJSON`/`parseObject`
  stay unexported; features call `kobj.ParseJSON(res.Stdout, label)` directly. `pathEscape` and
  `itoa` were copied (one line each) rather than exported.
- `internal/server/servertest`: `New(t, Handler)`, `NewArgs`, `Fixture.Do/Get/Post/Commands/
  Last/Find`, `Out`, `Fail`, `HasArg`, `RawPath`. The server's own tests keep their private
  fixture: an internal test cannot import a package that imports the package under test, and
  the private one still carries `withLive`, which swaps the unexported `liveReady`/`liveSend`
  seams. A feature whose tests used `withLive` (prometheus, rightsizing, metrics, access check)
  needs either an exported seam on `Options` or a fake `Cluster`; decide that in step 4.
- `internal/features` blank-imports `argocd`, `compare`, `extras`, `helm`, `snapshot`,
  `timeline`, and `internal/features/features_test.go` fails when a moved route is not
  registered. Add every new feature to BOTH files. cmd/rubban and internal/app import the
  aggregator.
- Moved, one commit each: `argocd` (Kubectl), `snapshot` (Kubectl), `helm` (Helm),
  `extras` (Preferences + Runner), `compare` (Cluster + Credentials), `timeline` (Cluster +
  Tools + Helm). Tests moved with them; feature tests that read unexported helpers are internal
  tests (`package x`) that import `servertest`, which is allowed because `servertest` does not
  import the feature.

Lessons for steps 4 and 5: a feature test that still used a helper defined in another server
test file (`helmCalls`, `vector`, `svc`, `pod`) needs its own copy or a `servertest` helper;
check with a quick grep before moving. The `init()` of a moved file must call
`server.RegisterRoutes`, and its handler should take the capability interface, not
`*server.Backend`, so the package's tests can pass a fake.

## Phase 2 (steps 1–5 done)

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
| prometheus, done: `internal/features/prometheus` (provider.go, rightsizing.go, metrics.go, state.go) | `RawGet`, `ListObjects`, `ReadPreferences`, `LiveReady` | – | `Cluster` + `Preferences` + `LiveAPI`; the old `xstate` cache is `stateOf(b)` in the package, keyed by the Backend |
| rabbitmq, done: `internal/features/rabbitmq` (rabbitmq.go) | `ListObjects`, `ReadSecretData` | – | `Cluster` + `Secrets`; the console opens through `forwards.OpenEmbedded`, a plain function of the forwards package |
| addons: `internal/features/addons` (catalog.go, detect.go, scans.go, consoles.go, actions.go, seaweedfs.go) | `ServedResources`, `ServedNamespaced`, `ForgetServed`, `ListObjects`, `GetObject`, `RawGet`, `RawText`, `ReadSecretData`, `Kube`, `LiveReady`, `TrackRun` | – (the scans are `stateOf(b)` in the package) | `Served` + `Cluster` + `TextReader` + `Secrets` + `Kubectl` + `LiveAPI` + `Lifecycle`; consoles open through `forwards.OpenEmbedded`, and accesscheck asks `addons.Found` which rows apply |
| consolelogin: `internal/features/consolelogin` | `ListObjects`, `ReadSecretData` | – | `Cluster` + `Secrets`; no routes: rabbitmq and addons find a console's Service, pod and login with it |
| search, done: `internal/features/search` (search.go, commands.go) | `ListObjects`, `Watched`, `HasArgoCD` | – (the index is `indexFor(b)` in the package) | `Cluster` + `Watches` + `ArgoCDPresence` |
| timeline (`timeline.go`) | `helm`, `rawGet`, `requireTool` | – | `Helm` + `Cluster` + `Tools` |
| compare (`compare.go`) | `getObject`, `tagCredentials` | – | `Cluster` + `Credentials` |
| accesscheck, done: `internal/features/accesscheck` | `Kube`, `ReadPreferences`, `HasArgoCD`, `LiveReady`, `LiveSend` | – (the memo is `memoFor(b)` in the package) | `Kubectl` + `Preferences` + `ArgoCDPresence` + `LiveAPI`; `HasArgoCD` stayed in the core (`access.go`) because search asks it too, so `Discovery` is not used by any feature |
| snapshot (`snapshot.go`) | `kube` | – | `Kubectl` |
| extras (`extras.go`) | `run`, `readPreferences` | – | `Runner` + `Preferences` |
| apply_preview (`apply_preview.go`) | `kube` | – | `Kubectl` (core candidate: it is part of apply) |
| forwards, done: `internal/features/forwards` (forwards.go; the embedded consoles: consoles.go, consoleports.go, embedproxy.go, bridge.js) | `IsClosed`, `KubeEnv`, `RequireTool`, `TrackRun`, `SpawnChild`, `ServerAt`, `ServerNow` | – (`DataDir()`, `Logger()`, `Port()` through `Host`) | `Lifecycle` + `Tools` + `Processes` + `Children` + `Host` + `Identities`; the state is `stateOf(b)` in the package, restored from a `Start` hook. The package exports `Spec`, `ConsoleSpec`, `LoginForm`, `Opened` and `OpenEmbedded` for rabbitmq and addons |
| terminal, done: `internal/features/terminal` (terminal.go, ws_terminal.go, pty_*.go) | `AcceptWS`, `IsClosed`, `Kube`, `KubeEnv`, `RequireTool`, `SignInPlan`, `TrackProcess` | – (`DataDir()` through `Host`) | `WebSockets` + `Lifecycle` + `Kubectl` + `Tools` + `Credentials` + `Processes` + `Host`; the `term` field is gone, the sessions are `stateOf(b)` in the package; `/api/terminal` is claimed with `RegisterStream`, and New/Close hooks wipe the scoped kubeconfigs |
| logs, done: `internal/features/logs` (logs.go, multi.go) | `AcceptWS`, `KubeEnv`, `ListObjects`, `RequireTool`, `SpawnChild`, `TagCredentials`, `TrackProcess`, `RunnerInjected` | – | `WebSockets` + `Cluster` + `Tools` + `Credentials` + `Processes` + `Children` + `RunnerInjected`; the `childSpawn`, `logPoll` and `logRestartDelay` fields are gone, the tests set the same three hooks per Backend in the package (`testHooks`). `LogArgs` is `logs.Args`, which snapshot imports |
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
- Done in step 4: `LiveReady`/`LiveSend` are Backend methods behind the `LiveAPI` capability, and `server.OverrideLive` (wrapped by `servertest.WithLive`) is the exported form of the private `withLive` seam, so moved tests keep driving the fake transport. `MetadataOnlyAccept` and `HasArgoCD` live in `access.go`. Still in `actions_util.go`:
- `liveReady`, `liveSend`, `liveFailure`, `settle`, `settled`, `trimOutput` (`actions_util.go`):
  `settle` and `trimOutput` are pure and can join `textutil` or a small `cmdutil`; the `live*`
  variables are test seams for the proxy transport and become part of the `Cluster` fake instead.
- `isClosed` (`ws_watch.go`) is used by six files and belongs to the core (`server.go`).
- Done with forwards: `fwdSpec` and `fwdConsoleSpec` are `forwards.Spec` and `forwards.ConsoleSpec`,
  and `fwdOpenEmbedded` is `forwards.OpenEmbedded`. Between the two moves the core's
  `rabbitmq.go` reached it through a temporary `consoles.go`, removed with the rabbitmq move. The
  console tests that drive `/api/rabbitmq/open` are in the rabbitmq package (`console_test.go`)
  and fake kubectl with `forwards.UseSpawner`. The fake child spawner the log tests
  share with the forwards tests is copied into the logs package (`fake_test.go`).
- Done with terminal: `terminalSpec`, `terminalProcess`, `terminalPlan`, `exitCodeOf` and
  `utf8Carry` moved with it. The sign-in preset test (`TestTerminalSignInPresets`) moved from
  `credentials_test.go` to the terminal package and replaces the PATH lookup with
  `server.OverrideLookPath`. `internal/features/features_test.go` also checks that every stream a
  feature claims answers the WebSocket upgrade; add each moved stream to its list.
- `classifyAuthFailure`, `authFailure`, `contextOfArgs`, `remediesOf` (`credentials.go`) are core.

### Suggested order

1. Done: the Backend methods are exported and the capability interfaces defined.
2. Done: `internal/server/servertest` and `internal/features`.
3. Done: argocd, snapshot, helm, extras, compare, timeline live under `internal/features/`.
4. Done: prometheus (with rightsizing and metrics), search and accesscheck live under
   `internal/features/`; their per-Backend state is in the packages, keyed by the Backend, and
   the `search`/`accessMemo` fields are gone from the Backend struct.
5. Done: forwards (with embedproxy), rabbitmq, terminal and logs live under
   `internal/features/`. Their per-Backend state is in the packages, the `term`, `childSpawn`,
   `logPoll` and `logRestartDelay` fields are gone from the Backend struct, and the WebSocket
   paths `/api/terminal` and `/api/logs` are claimed with `RegisterStream`.
6. Leave `ws_watch.go`, `desktop.go`, `apply_preview.go`, `access.go`, `access_check`'s
   discovery, `credentials.go`, `kubeconfigs.go`, `runner.go`, `tools.go`, `shellenv.go`,
   `prefs.go`, `routes_core.go` and `routes_actions.go` in the core. That core is roughly 4,000
   lines of code, which is the size this package should have been.

Each step keeps the public surface used outside the package unchanged: `New`, `Options`,
`Connection`, `Backend`, `DesktopHooks` and `ApplyShellEnvironment`.
