# Measuring Rubban with thousands of pods

Rubban is fast on big clusters by design: lists are windowed, feeds are shared and cached, watch
events are coalesced. This page is how to check that it stays so. Everything here runs without a
cluster.

## The fake API server

`cmd/fakeapi` serves N realistic pods (labels, owner, two containers with requests and limits,
init container, statuses, conditions, node, IP) and a watch stream that modifies pods at a chosen
rate. The same server backs the Go benchmarks and tests (`internal/live/livetest`).

Around the pods it serves the rest of a small cluster (`livetest.SeedCluster`), so every view has
something real to show: every stock kind in discovery (most as empty lists), the namespaces, eight
nodes (one tainted), a Deployment, ReplicaSet, Service, ConfigMap, TLS Secret and ServiceAccount per
app and namespace, warning events for the crash-looping and pending pods, one Deployment below its
replica count, a failed Job of a CronJob, a pending volume claim, and metrics-server usage for pods
and nodes, and it answers the access reviews the Settings access check sends (allowed, for a fixed
user). `-pods-only` serves the pods alone, as before. Pod logs are served too
(tail, timestamps, previous for the crash-looping pods, follow with a line a second; one pod in fifty
logs two thousand long lines with Arabic text). Helm releases, Argo CD, RabbitMQ and Prometheus are
served only with their flags below, so without them those views show their "not available" states.

### Two clusters

`-context NAME` names the context, cluster and user the server writes into its kubeconfig, so two
servers can sit in one kubeconfig (merge the files, or list both in `KUBECONFIG`). `-variant
staging` gives the second one the drift a staging twin has against a server seeded the same way:
image tag 1.5.0 for app-0, app-5, app-10, …, one replica fewer for app-3, no app-36 at all, and
app-1-config with `LOG_LEVEL: debug` and an extra key. Context names `prod` and `staging` make
Rubban tag them production and staging.

```bash
go run ./cmd/fakeapi -addr 127.0.0.1:18080 -context prod -incidents -kubeconfig /tmp/prod.kubeconfig
go run ./cmd/fakeapi -addr 127.0.0.1:18081 -context staging -variant staging -kubeconfig /tmp/staging.kubeconfig
KUBECONFIG=/tmp/prod.kubeconfig:/tmp/staging.kubeconfig go run ./cmd/rubban web
```

### The incidents scenario

`-incidents` adds a namespace, `incidents`, with one object for every failure Rubban detects or
explains, in the state Kubernetes reports and with the messages the kubelet, the runtime and the
controllers really write: volumes that cannot mount or attach, a CNI failure, containers that cannot
start (not on the PATH, not executable, another CPU architecture), an init container that never
finishes, liveness kills, OOM kills, a missing image and Secret, an unschedulable pod, a pod that is
never ready, a preempted pod, Deployments whose pods are refused (quota, Pod Security, an admission
webhook, a missing ServiceAccount, a LimitRange), Jobs past their backoff limit and deadline, claims
nearly full (in the kubelet summary of node-01), things stuck deleting (a pod, a claim, a namespace),
CronJobs that missed runs, run forever under Forbid or are suspended, quotas used up, TLS Secrets
with real certificates near or past expiry, and a NotReady node; and beyond pods, a pod for each
scheduler reason, a workload stranded on the NotReady node, Services whose selector matches nothing
or only unready pods or whose targetPort nobody declares, Ingresses with a missing backend or an
expired certificate, claims Pending for different reasons, and autoscalers that cannot read metrics
or are pinned at their maximum. A crash-looping Deployment, `leaky-app`, carries credentials in every
common shape in its env, command line, arguments, annotations, events, termination message and logs
(one private key block starts just above the last 100 lines), each value marked with a canary
`LEAKnn`, to check that an incident Snapshot keeps them out; `-print-secret-shapes` says where each
canary sits (`livetest.SecretShapes`). It doubles as a demo cluster.
The `checkout` Deployment was rolled out 10 minutes before its new pod began to crash-loop, while
a readiness warning series on its old pod had run for three days: the Timeline must mark that
rollout likely related.
`-print-incidents` lists them with the Problems title each is expected to show
(`livetest.Incidents`). Lists and watches honour `fieldSelector` and `labelSelector`.

### Helm releases and Argo CD (`-gitops`)

`-gitops` adds release Secrets in the `platform` namespace, stored the way Helm stores them
(ingress-nginx with three revisions, cert-manager, payments-api whose last upgrade failed), the
ConfigMap each release manages, the three Argo CD CRDs and Applications in `argocd` (guestbook synced
with auto-sync, storefront out of sync and degraded, billing with a comparison error), and a chart
repository at `<server>/_fakeapi/charts/`. `helm repo add fake http://127.0.0.1:18080/_fakeapi/charts/`
makes Upgrade and Install work offline; `helm upgrade`, `rollback` and `uninstall` work against the
fake (it reads the protobuf Helm writes Secrets in). An operation written to an Application (sync,
rollback) is finished a moment later as the Argo CD controller would. With `-variant staging`:
ingress-nginx is one revision ahead on chart 4.12.0, cert-manager is missing, storefront targets
v1.9.0-rc.1 and there is an extra Application, preview-env.

### Prometheus (`-prometheus`)

`-prometheus` adds a `monitoring` namespace with a Prometheus pod and the Service
`prometheus-operated` (port `web` 9090) that Rubban detects, and answers `/api/v1/query` and
`/api/v1/query_range` through the API server's service proxy. It is not a PromQL engine: it takes
the first series name it knows (cAdvisor CPU, memory, network, file system and throttling,
kube-state-metrics requests, limits, allocatable, pod info and restarts) and that name's label
matchers, builds the series from the stored objects (usage is what metrics.k8s.io reports, with a
daily wave of a fifth up and down), and aggregates as `sum(…)`, `count(…)` or `<op> by (labels)`
ask. Rightsizing's `max by (namespace, pod, container)` over a window answers a fifth above the
current usage, and the history query answers 9 days, or what `-prometheus-history` says (`72h`
shows Rightsizing with less history than its 7-day window). Other series names answer an empty
result, as a Prometheus without them does. The Metrics & monitoring page, every Metrics tab and
Rightsizing's 7-day history can be seen with it.

### Consoles (`-consoles`)

`-consoles` adds two RabbitMQ instances, `orders-mq` in `mq` (the shape of the Cluster Operator, its
login in `orders-mq-default-user`) and `billing-mq` in `billing` (the login through the container's
environment). Behind their management port, through `kubectl port-forward`, answers a hand-written
page that keeps its login, refreshes and reloads itself the way RabbitMQ's does
(`livetest.QueueConsole`), so an embedded console can be tried without a RabbitMQ. A Go test puts any
handler behind a pod's port with `Server.ServePod`; `livetest.FormConsole` is a second console, whose
server signs in with a form post and a cookie. What reaches such a handler is in the request log as
`/_fakeapi/pods/<namespace>/<pod>:<port>/<path>`.

### Add-ons (`-addons`)

`-addons` adds the products Rubban's add-ons are found by (`livetest.SeededAddons`): RabbitMQ as with
`-consoles` plus two kinds of its operators, SeaweedFS as its chart installs it, cert-manager with one
Certificate that is ready, one being issued and one that failed (namespace `certs`), the kinds of the
Prometheus Operator with a Prometheus and an Alertmanager, and Grafana, Loki and Alloy, which bring no
kinds. With `-gitops` there is Argo CD as well. Behind the forwarded ports answer stand-ins for their
consoles: the SeaweedFS admin signs in with a form post, Grafana with a script, the SeaweedFS master
has the calls that change data next to its status page, so the request log shows whether one of them
was ever reached. The SeaweedFS pods serve metrics through
`GET /api/v1/namespaces/<ns>/pods/<pod>:<port>/proxy/<path>`, which any handler of `Server.ServePod`
answers. The logins are in `livetest.SeaweedLogin` and `livetest.GrafanaLogin`. These namespaces are
left alone by the churn.

A kind added with `Server.Register` also serves GET, PUT and PATCH of its `/status`, and a list asked
for as `PartialObjectMetadataList` carries metadata only, as from the API server.

### Credentials (`-tls`, `-token`)

`-tls` serves HTTPS with a self-signed certificate (the kubeconfig it writes sets
`insecure-skip-tls-verify`); kubectl runs exec credential plugins only against HTTPS servers, so
this is the way to see what Rubban does when a sign-in plugin fails. `-token T` answers 401
Unauthorized to every request without `Authorization: Bearer T` (the kubeconfig carries the token),
so a second context on the same server with another token, or none, behaves like expired
credentials. The request log and the chart repository stay open.

### Faults (`/_fakeapi/faults`)

`POST /_fakeapi/faults?…` makes the running server misbehave, to see what Rubban does when a cluster
does: `status=503&for=20s` (any error status, optionally `retry-after=N`, `resource=pods`,
`watch=1`), `drop=1` (end every open watch), `gone=1&for=5s` (watches started meanwhile get ERROR
410 Expired), `slow=8s&for=60s` (list bodies dribble in), `cut=1` (the next list stops half way and
the connection closes), `sessions=1` (end every open exec, attach and port-forward connection, as a
lost node would), `clear=1`. `GET` says what is active. A status fault applies to new
requests; add `drop=1` so open watches have to reconnect into it. Control requests are not recorded
in `/_fakeapi/requests`.

Deployments roll out like on a real cluster: a write that changes the pod template (a restart, an
image change, `kubectl rollout undo`, which sends a JSON patch) makes the matching or a new
ReplicaSet the next revision and replaces the old pods one by one (0.7 s each) with ready pods of
the new template; a scale or a label change rolls nothing. Writes work as kubectl expects, so the YAML editor's Review → Apply, scale, delete and `kubectl
apply`/`diff` can be tried against it: create, replace, merge and strategic merge patches (lists of
named items merged by name), server-side apply, delete, `dryRun=All`, aggregated discovery with its
media type, and an OpenAPI v3 index that declares server-side field validation (there is no schema,
so the server does not check field names).

```bash
go run ./cmd/fakeapi -pods 2000 -namespaces 20 -churn 50 -kubeconfig /tmp/fakeapi.kubeconfig
```

- `-churn 50` delivers 50 MODIFIED events per second (a restart counted or readiness flipped);
  `0` keeps the list still.
- `-kubeconfig` writes a kubeconfig with one context, `fakeapi`, pointing at the server (no
  credentials: it answers everyone).
- The watch history keeps the newest 1,000 changes; a watch from an older resourceVersion gets a
  410 Expired, as from a real API server after compaction, so a long churn run stays small.

Point the real backend at it from a second terminal:

```bash
KUBECONFIG=/tmp/fakeapi.kubeconfig go run ./cmd/rubban web
```

Open the printed URL, pick the `fakeapi` context and the Pods view. Rubban starts its usual
`kubectl proxy` against the fake server, so the whole path is exercised: proxy, live layer, socket,
browser.

## Go: the live layer and the socket fan-out

```bash
go test ./internal/live   -run '^$' -bench . -benchmem
go test ./internal/server -run '^$' -bench 'Encode|Fanout' -benchmem
```

Add `-cpuprofile cpu.out -memprofile mem.out` and read them with `go tool pprof -top`.

| Benchmark | What it measures |
|---|---|
| `BenchmarkDecodeEvent` | JSON decode of one watch event (a 3.4 KB pod) |
| `BenchmarkHandleEvent` | decode plus apply of one MODIFIED event against a 2,000-pod watch |
| `BenchmarkSanitize` | copying one pod without `managedFields` |
| `BenchmarkFlush` | one coalesced batch of 50 upserts delivered to a subscriber |
| `BenchmarkSnapshot` | a full LIST of 2,000 pods over HTTP (four pages of 500), sanitised, delivered as one Reset. The fake server's own JSON encoding is included, so read this one for trend, not absolute cost |
| `BenchmarkEncodeItemsChunk` | encoding one `{type:'items'}` message of 250 pods, the unit of the initial list |
| `BenchmarkEncodeChanges` | encoding one `{type:'changes'}` message of 10 upserts |
| `BenchmarkResetFanout3` | a 2,000-pod snapshot encoded and written to three open sockets (three views of one feed) |
| `BenchmarkChangesFanout3` | one batch of 50 modified pods written to three sockets |

Numbers on an Intel Core Ultra 7 165H, Go 1.26, before (0.14.1) and after the socket encoder:

| Benchmark | 0.14.1 | now |
|---|---|---|
| DecodeEvent | 39.9 µs, 533 allocs | unchanged |
| HandleEvent | 41.2 µs, 537 allocs | unchanged |
| Flush (50 upserts) | 52.9 µs, 320 allocs | unchanged |
| EncodeItemsChunk (250 pods) | 7.20 ms, 90,186 allocs | 3.4 ms, ~430 allocs |
| EncodeChanges (10 upserts) | 268 µs, 3,588 allocs | 120 µs, 13 allocs |
| ResetFanout3 (2,000 pods × 3 sockets) | 80.4 ms, 140 MB, 2.15 M allocs | 36 ms, 48 MB, 2.9 k allocs |
| ChangesFanout3 (50 pods × 3 sockets) | 2.47 ms, 3.6 MB, 53,887 allocs | 1.0 ms, 1.0 MB, 276 allocs |

What the profile said: decoding a watch event is `encoding/json` building a tree of maps (about
530 allocations per pod) and is the floor for the live layer; applying the event costs about a
microsecond on top. Writing to the socket was the expensive side: `encoding/json` encodes a map by
reflection and sorts every object's keys, 29 µs and 360 allocations per pod, once per open socket,
and each chunk grew a fresh buffer. The socket now has its own encoder for the value types a
decoded object holds (`internal/server/ws_encode.go`, identical output up to key order, with
`encoding/json` as the fallback for anything else) and each session reuses one buffer.

## Browser code: the pure hot path in Node

```bash
node scripts/bench-ui.mjs          # 2,000 pods
node scripts/bench-ui.mjs 10000
```

Each line is the median of one operation over the whole list. With 2,000 pods on the machine above
(Node 24):

| Operation | ms |
|---|---|
| apply a batch of 50 upserts to the feed's Map and list its values | 0.01 |
| sort the list by namespace and name (what every batch does) | 0.65 to 0.73 |
| health facet counts plus row tones (four `healthTone` passes) | 0.88 |
| `statusOf` over the list | 0.59 |
| `podResources` over the list, new objects (first time) / cached | 5.8 / 0.04 |
| build the search text of every row (once per object) / filter by a needle | 0.80 / 0.17 |
| `windowRange` for 1,000 scroll positions | 0.03 |

None of these is where time goes: a watch batch costs the browser about two milliseconds of
script per table, and `podResources` is paid once per changed object, not per batch. Caching
`statusOf` per object was tried and dropped, because filling a WeakMap for 2,000 new objects costs
more (2.6 ms) than computing the status does. The browser's remaining cost is building and
laying out the rows on screen, which the windowed table already limits to the visible rows plus
a margin.

## Browser: what to look at by hand

There is no browser automation in this repository, so paint and layout are measured in the
browser itself:

1. Start `fakeapi` with `-churn 50` and `rubban web` as above; open the Pods view.
2. Open DevTools › Performance, record ten seconds, stop.
3. Look for **long tasks** (over 50 ms) in the main thread. Idle with churn there should be none;
   the 120 ms flushes of the feed should show as short script blocks followed by a small layout.
4. In the Memory panel, take two heap snapshots a minute apart: the feed holds one object per pod
   and the table a few dozen row elements; neither should grow with time.

To compare with 0.10.0's numbers (pods list 60–110 ms, overview 60–110 ms), measure "time to
first rows" as the gap between the navigation click and the first `paint` after the `synced`
socket message in the Performance panel.

## Very large clusters: 5,000 and 10,000 pods, churn 100

Measured with a headless Chromium driven over the DevTools protocol against `fakeapi -pods N
-namespaces 20 -churn 100` and `rubban web`, on the machine above with two other test sessions
running. "Idle" is the sum of long tasks (over 50 ms) in three 5-second windows with the Pods view
open and nothing touched; "first rows" is from Enter in Ctrl+K to the first rows on screen with a
warm backend; "filter" is typing `app-7-` until every row matches; heap is the page's JS heap.

| Pods view | 5,000 before | 5,000 after | 10,000 before | 10,000 after |
|---|---|---|---|---|
| idle long tasks, ms per 5 s | 104 / 290 / 454 | 0 / 0 / 0 | 1,152 / 1,425 / 1,537 | 65 / 0 / 0 |
| first rows | 470 ms | 450–690 ms | 1,040 ms | 940 ms |
| filter | 324 ms | 180–240 ms | 590–670 ms | 360 ms |
| JS heap | 55 MB | 33 MB | 63–76 MB | 63–65 MB |

What the profile said at 10,000 pods: with a batch every 120 ms the browser spent about 30 % of
its time on three things that each walked every pod on every batch. The health chips counted
each facet with its own pass (three `healthTone` calls per pod per batch, 620 ms of every 5 s);
they now classify each pod once and remember the answer by the object, which a live list hands
back unchanged until the pod changes. The usage strip above the table summed every pod's
requests on every batch (250 ms per 5 s); it now redraws at most once a second. The Problems
inbox evaluated every pod 200 ms after each batch (225 ms per 5 s); it now waits a second.
After that the next item, the sort of the list on each batch, costs under 20 ms per 5 s and was
left alone. The Capacity and Rightsizing views had the same pattern and were fixed the same night
(see the changelog). The cold first load of 10,000 pods (4 to 5 s) is the backend's list through
`kubectl proxy` plus `encoding/json` decoding, which the Go benchmarks above already describe.

A faster decoder for that first list was measured before anything was written, and it cannot pay
for itself. Decoding a 10,000-pod LIST (29 MB, the fake server's pods) with the live layer's
`decodeJSON` takes 485 ms on the machine above, about a tenth of the 4 to 5 s. `BenchmarkSnapshot`,
the backend's whole path for 2,000 pods (fake server encoding, HTTP, decode, sanitise, Reset),
takes 292 ms, so about 1.5 s at 10,000; the rest of the first load is outside the backend's decode:
the transfer through `kubectl proxy`, the socket, and the browser parsing and drawing the list. A
hand-written decoder three times faster than `encoding/json` would save about 0.3 s, around 7 % of
the first load, short of the 30 % that would justify a second decoder on the hottest path and the
differential tests it needs. The next measurement worth taking is a browser profile of the first
load at 10,000 pods, split into time to the socket's first `items` message, to `synced`, and to the
first drawn rows.

The Overview, Rubban's landing page, had the same problem in a sharper form: at 10,000 pods it
was busy 2.1–2.2 s of every 5 s. Its top-ten CPU and memory tables sorted every measured pod with
a usage lookup inside each comparison (1,050 ms per 5 s); they now keep the top ten in one pass
(`topBy`), and the page redraws at most once a second instead of four times. Idle long tasks:
2,113 / 2,200 / 2,208 ms per 5 s before, 482 / 719 / 645 after. What is left is the per-redraw
walk over every pod for the status counts, the namespace table and the issues list (about 120 ms
a second), measured in the same profile; the Topology and Workloads overview views cost
400–800 ms per 5 s at this size. Both rebuilt from every pod four times a second, and the
Workloads overview also worked out the health of all 10,000 pods on every batch: they now rebuild
at most once a second and remember each object's health. After: Topology 258 / 154 / 105 ms per
5 s, Workloads overview 109 / 170 / 114. The Pods list, Problems, Deployments and Nodes stay
under 200 ms per 5 s. The next item on any of these views is under 10 % of the time, which is
where this round stopped.

The Timeline had never been measured with the ReplicaSets a real cluster keeps (ten per Deployment by
default; the fake server has one). With 741 Deployments of ten revisions, 3,700 pods and 20 changes a
second, the window was busy all the time: 4.4 to 7.7 s of long tasks per 5 s, one recompute 2.6 to
4.3 s. Every change in any of its feeds, 250 ms later, compared the pod template of every revision
with the one before, wrote both as YAML for a diff nobody had opened, looked through all entries for
each burst of warnings, and built the whole list again, so a click held for 150 ms was lost every
second time. A comparison is now remembered by its two ReplicaSets, a diff is written when its row is
opened, a burst looks at the entries of its own workload, the page recomputes at most once a second
and only rows that show something else are touched (`ui/redraw.js`). After: 0.4 to 0.8 s of long tasks
per 5 s, the longest 0.14 to 0.31 s, no row replaced and no click lost (both on a machine busy with other
tests). In Node, `buildEntries` plus `correlate` over 500 Deployments of ten two-container revisions and
5,000 pods: 1,875 ms before, 121 ms after.

### Memory over a session

The heaps above are of a page just opened. Every 15 seconds the page also keeps what metrics.k8s.io
reported, an hour of it for the charts of a cluster without Prometheus (`ui/usage.js`) and twelve
hours of CPU for Rightsizing (`createSampleStore` in `ui/rightsizing-core.js`). Keeping each answer as
it was parsed, a Map and an object per pod and container, 240 times over, was most of the page's memory.
Both now hold numbers in typed arrays, eight bytes per container and refresh for the charts and four
for Rightsizing, and a pod or cluster that is gone leaves with its last sample.

| Usage history after an hour (240 refreshes) | before | after |
|---|---|---|
| Node, `usage.js` alone, 2,000 pods of two containers | 265 MB | 11 MB |
| Node, `usage.js` alone, 10,000 pods of two containers | 1,360 MB | 50 MB |
| Browser, the whole page with the Pods view open, 3,700 pods of one container | 223 MB | 34 MB |

In the browser, read the heap after a forced collection (`HeapProfiler.collectGarbage`, then
`Runtime.getHeapUsage`: `usedSize` plus `backingStorageSize`, where typed arrays are counted) and drive
the refreshes at once with `hooks.usage.refresh()` from `kit.js`.

### Where the cold first load at 10,000 pods goes

Measured end to end on the machine above (`fakeapi -pods 10000 -namespaces 20 -churn 100`, a fresh
`rubban web` for every cold run): the socket with a small Node client on `/api/watch` (time to the
first `items` message and to `synced`), the browser with the DevTools driver (from the click on the
cluster to the Pods view's first drawn rows; the Overview opens its own feeds at the same moment).

| Stage | Before | After the fake server fix |
|---|---|---|
| `kubectl proxy` start and discovery (a cold `namespaces` feed) | 0.4 s | 0.4 s |
| The fake API server serving 20 pages of 500 pods, read directly | 4.3 s (160–240 ms a page) | 1.2 s (46–94 ms a page) |
| Socket, cold: first `items` / `synced` | 4.84 s / 5.21 s | 2.32–2.40 s / 2.71 s |
| Socket, warm (the shared watch already listed): `synced` | 0.40 s | 0.40 s |
| Browser, cold: click to first rows (synced to rows) | 7.8 s (0.22 s) | 3.9 s (0.23 s) |
| Browser, warm: Enter to first rows (synced to rows) | 1.57 s (0.75 s) | 1.51 s (0.65 s) |

Most of the "4 to 5 seconds" was the fake server itself: every list page filtered the whole store
and sorted every matching object with two `fmt.Sprintf` calls inside each comparison, holding the
store lock (so the Overview's other lists waited too). It now formats each key once per page. What
is left of a cold load is about 0.4 s for the proxy, the API server's pages (1.2 s here; a real API
server serves 500 pods a page in roughly 50–300 ms), about 0.7 s for the transfer through `kubectl
proxy` plus decoding and sanitising (decode alone 485 ms, above), 0.35–0.4 s to send 32 MB in 43
socket messages, and 0.2–0.7 s of parsing and drawing in the browser. No single stage of Rubban's
own is above 20 % of the cold load; the API server's paging is the largest and it is not Rubban's.
What would change how the load feels is drawing the first page while the rest arrives
(`proposals/dev-first-load.md`).

### The first page drawn while the rest arrives

The first list of a feed is now sent page by page (`live.PageListener`: reset, each page's items
with the API server's `remainingItemCount`, then synced), and table list views draw what has arrived
at most five times a second ("Loading 2,500 of about 10,000…"); counts, health chips, select-all and
the totals strip wait for synced, and Problems, the Overview, Capacity, Rightsizing and the badges
take only complete lists, as before. Browser, cold (a fresh `rubban web` each run, Enter on Pods in
Ctrl+K to the first drawn row and to the final count), `fakeapi -pods 10000 -namespaces 20 -churn
50 -page-delay 100ms` (every page after the first 100 ms late, like a loaded API server):

| | First rows | Whole list |
|---|---|---|
| Before (integration head, two runs) | 4.2–4.3 s | 4.2–4.3 s |
| After (two runs) | 0.05–0.07 s | 4.1–4.2 s |

The whole list takes as long as before: the pages are the same, only drawn earlier. The e2e test
checks this view (`test/e2e/firstload.mjs`).

### A search in Ctrl+K

A search looks through fourteen kinds in all namespaces and keeps what it needs of each (names, the app
label, a status word, addresses, images) for 20 seconds. It used to list all of them again after that,
the pods and every Helm release Secret in full, and a key pressed meanwhile dropped the lists in flight
so that they started over. Now a kind that some view watches is read from that watch (`Live.Watched`;
Problems watches most of them in every open cluster), ConfigMaps and Secrets are listed by their
metadata only, and a list once begun goes on for the searches after it. Measured with `fakeapi -pods
10000 -namespaces 20 -churn 5 -gitops` and the cluster open in a tab, from the last key of a pod's name to
the pod in the palette (which waits 250 ms for more keys), twice, 25 seconds apart:

| | before | after |
|---|---|---|
| Shown after the last key | 3.4 s, 2.4 s | 0.42 s, 0.41 s |
| Requests to the API server | 37, 20 of them pod pages | 7 |
| CPU time of `rubban web` | 2.0 s, 1.5 s | 0.17 s, 0.12 s |
| Its memory: at rest, then after each search | 370, 616, 740 MB | 372, 392, 423 MB |

Without a tab on the cluster there is no watch to read, and a search lists as before; typing in five
parts 700 ms apart then takes one list of each kind instead of up to five.
