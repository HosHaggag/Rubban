# End-to-end test

Opens Rubban in a headless browser against the fake API server and checks, in the light and the
dark theme:

- every view: each sidebar entry (groups expanded), each rail button, the views only Ctrl+K
  reaches, and the logs of a short and a long, non-ASCII pod log. A view fails when its pane is
  blank or still loading, or when it throws, logs a console error or makes a failed request
  (HTTP 400 or more, a network error, a WebSocket frame the browser refuses);
- every scenario of the fake server's `incidents` namespace (`go run ./cmd/fakeapi
  -print-incidents`): its row and title on Problems, and its Diagnosis card with the expected
  title and a next step;
- with two fake clusters, `prod` (tagged production) and `staging` (with drift): tabs, the coloured
  line, Fleet, Compare, Problems, Ctrl+K and the production guard; actions started from
  cross-cluster surfaces (Problems rows, Ctrl+K, Fleet) checked in each fake server's request log;
  and Helm Upgrade, Roll back and Uninstall, Argo CD Sync, Roll back and Delete, a bulk delete and a
  drawer race, each opened on one cluster while the other comes to the front (tab keys, Ctrl+K, a
  click on the other tab): every write must reach the intended server and none the other. Helm
  checks need `helm` on the PATH and are skipped, with a note, without it.
- Helm and Argo CD forms with the same two clusters (`scenarios/helm-argocd.mjs`, `--only helm-argocd`):
  a bulk Hard refresh of Argo CD applications stays on staging when prod comes to the front half
  way, a Sync and a Roll back carry the sync options and retry the application declares, and the
  Upgrade dialog of one release never holds the values of the one opened before it, and goes back to
  the chart's defaults when its Values box is emptied;
- in the two-cluster phase, last: a port forward on prod whose kubeconfig entry is pointed at staging's
  server is marked and keeps running; when its connection drops it is not restarted onto staging
  (an error that says why, the local port closed, no port-forward request at staging) (T-036);
- Snapshot, the incident report, of the fake server's `leaky-app` (from its Problems row), its pod and
  the `incidents` namespace: the Markdown must hold none of the credentials planted in its env,
  arguments, annotations, events and logs (`fakeapi -print-secret-shapes`). Credentials of open bug
  reports are listed in `KNOWN` in `snapshot.mjs` and printed rather than failed;
- the Timeline's "likely related" mark (T-032): the incidents scenario's checkout Deployment was
  rolled out 10 minutes before its new pod began to crash-loop, while a readiness warning series had
  run on its old pod for three days; the rollout must be marked likely related to the restarts on
  checkout, and "Likely related only" must keep it and hide the old series;
- the rollout card: Restart a Deployment from Ctrl+K and follow it to Complete on the fake server's
  Deployment controller, then Undo it through the production guard (a wrong name and Escape write
  nothing) and follow the rollback;
- Prometheus history (the fake server's `-prometheus`): the Metrics & monitoring page draws CPU,
  memory and pods for 1 hour and 7 days, a pod's Metrics tab draws its CPU and memory, Rightsizing
  names Prometheus as its 7-day source and shows a container's p95 CPU as the fake's Prometheus
  answers it, and every query goes through the API server's service proxy (`--no-prometheus` skips it);
- Rightsizing's Apply… on a Deployment whose image and replicas moved since its last `kubectl apply`: the
  review shows, and Apply changes, its CPU and memory only;
- live data arriving while somebody reads, selects, clicks and types: a Timeline row, the text selected
  in it and a slow click on it survive the redraws, and so do a filter typed in Capacity's drain
  simulator or over the live samples of Metrics, and an opened section;
- the add-ons (`addons`): the first start after the update keeps Argo CD and RabbitMQ in the sidebar, and the
  sidebar is drawn once; the hint, the badge and Not now; Add, Add all and Remove move a row in place;
  a view whose add-on is not in the sidebar says so; a refused list is one note; Remove closes a console and
  its port forward; Renew now is read back from the Certificate; the SeaweedFS page with and without its
  numbers; and without Argo CD in the sidebar its applications are still on Problems, the Timeline and
  under Custom Resources;
- a start with the Timeline in front, drawn before the cluster's CRDs are known: its Argo CD entries are
  there without Refresh;
- the Advisor's Fix… on a Deployment an autoscaler holds at six replicas: it leaves kubectl's record of the
  last apply alone, so the next `kubectl apply` of the manifest, which names no count, keeps the six;
- the rollout card after Review → Apply in the YAML tab: no Undo after a change of replicas, and after a new
  image one that brings back the template that ran before;
- the same cluster misbehaving (`/_fakeapi/faults`): for error statuses with the watches dropped into
  them, a dropped watch, 410 Gone, a cut list and slow lists, the Pods view stops saying Live when no
  watch can run, stays under 100 requests a second in all and 5 a second to any one path, and is Live again by itself within 40 seconds of the
  fault ending; a 401 says signed out and a 403 on pods says permission, and each comes back with Retry or Try again (`--no-faults` skips it);
- the log dock (`log-dock`), fed with lines of the scenario's own: with 12,000 lines of Arabic and Latin
  text in it one more line is drawn at once, its rows and a copied selection are the lines, and copied
  lines stay preformatted where they are pasted with their formatting; a pod with six containers shows
  all of them; a workload of 24 containers shows
  lines of all 12 pods and says that 4 containers are not followed; the wheel and the scroll bar stop
  Follow without a click in the log; with a search in two tabs, the matches marked are those of the tab in
  front;
- the dock's terminals at the edges (`terminal-dock`): on a screen of 5,120 px the pod and the dock agree on
  the terminal's size, and a paste of 70 KB reaches the shell of a pod, which answers afterwards;
- a pod terminal and a port forward (`--no-sessions` skips it, `--sessions-only` runs only it): a
  shell from a pod's row menu shows its prompt and a typed command's output, the pod sees the dock's
  terminal size, and `exit 7` ends the session with "Exited (7)"; a port forward from the same menu
  answers through its local port, and when the fake server drops every session the forward comes
  back by itself on the same local port. The fake server speaks exec and attach over WebSocket
  (`v5.channel.k8s.io`) and port-forward as SPDY/3.1 inside a WebSocket, as kubectl 1.31 and later do;
- embedded consoles (`consoles`), against the fake server's stand-ins for them (`-addons`): with a
  half-written message on a deep page, another view, tab or namespace and every Refresh leave the same
  document on screen; off screen it asks for nothing; a reload of Rubban, a restart of it on the same
  data folder and a lost port forward bring it back at its place, still signed in; signing out of one
  console leaves the other alone; one whose server signs in (the SeaweedFS admin) is signed in once,
  and a login it refuses is not sent again; and no request ever carries a password in its address. With
  the same RabbitMQ in two clusters (`consoles-clusters`), each cluster has a console of its own, which
  closes with the cluster's last tab and does not follow a context name that points elsewhere;
- the editors in the details (`editors`): a RoleBinding's subjects removed and added one after the other,
  with somebody else's change in between, and the data of a ConfigMap and a Secret changed, changed back,
  removed and added again, read back from the fake API server after every step;
- the Pods view at 10,000 pods on a slow API server (`-page-delay 100ms`): the first rows are drawn
  while the rest of the list arrives, the count says it is still loading, health counts and
  select-all wait, and a filter typed meanwhile shows every matching row once the list is complete.
- the page in a small window (`small`): at 900x600, at 800x560 with the sidebar open, at 640x480 and at
  540x480, the least the desktop window can be made, the top bar's controls can be reached, no page scrolls
  sideways, Pods has five rows in view and its ⋮ on top of them, the details, dialogs and menus are inside the
  window, and the log dock leaves the page its room; from 760 down the sidebar folds by itself, opens over the
  page and remembers nothing of that, and every card of the tour points at something in view;
- what the page remembers (`scenarios/store.mjs`): a folded sidebar, a hidden column and two more tabs
  are back in a browser with a new profile; two browsers on one Rubban keep each other's choices and
  preferences; a change made in the moment of a reload is kept; the page opens when the saved state
  answers an error or nothing at all, and a browser without a copy of its own then leaves the saved
  state alone; the saved theme is there before the first paint.

```bash
npm run test:e2e                          # about ten minutes
npm run test:e2e -- --themes dark         # one theme
npm run test:e2e -- --shots /tmp/e2e      # keep a screenshot of every view and incident
npm run test:e2e -- --only sessions,faults  # only these phases (the header of run.mjs lists them)
npm run test:e2e -- --no-firstload        # every phase but that one
```

Each phase stands alone, so the whole test finishes in about half the time as four runs side by side,
each with ports of its own (`RUBBAN_E2E_PORT_BASE`): `--only themes`, `--only
timeline,rollout,prometheus,sessions,faults`, `--only firstload` and `--only clusters`.

A new scenario is a new file in `scenarios/`: it exports `scenarios`, a list of
`{ name, clusters, launch, run(page, tools) }`, runs in a browser of its own and is a phase by its
name.

It is not part of `go test ./...` or `npm run test:ui`, and it adds no dependency: the browser
driver (`cdp.mjs`) speaks the Chrome DevTools Protocol over Node's built-in WebSocket.

## What it needs

- Go, kubectl on the PATH (Rubban starts `kubectl proxy`), Node 22 or later.
- A Chromium browser: set `RUBBAN_E2E_BROWSER` to Chrome, Chromium or Edge, or download Chrome for
  Testing's headless shell into this folder (ignored by git; nothing is installed system-wide):

  ```bash
  npx @puppeteer/browsers install chrome-headless-shell@stable --path test/e2e/.browsers
  ```

## It cannot reach your clusters

`stack.mjs` builds `cmd/fakeapi` and `cmd/rubban` into a temporary folder and starts them on free
loopback ports with `KUBECONFIG` set to the kubeconfig the fake server writes, `HOME` and
`RUBBAN_DATA_DIR` in that temporary folder, and `RUBBAN_SKIP_SHELL_ENV=1` and
`RUBBAN_DISABLE_UPDATES=1`. Before the browser opens anything it asks `/api/contexts` and stops if
it lists anything but `fakeapi`. The driver opens only localhost. When the run ends (or is
interrupted) it stops the processes it started, with their children, and removes the folder.

## Files

| File | What it does |
|---|---|
| `run.mjs` | Entry point: starts the stack, runs the phases, prints failures. |
| `stack.mjs` | Builds and starts the fake API servers (`-incidents -gitops -prometheus -addons`) and `rubban web`, isolated, with every add-on that is found in the sidebar (`addons: false`: none); `setAddons()` changes that, `restartRubban()` starts Rubban again on the same data folder. |
| `gitops.mjs` | Two clusters: Helm and Argo CD dialogs, bulk delete and a drawer race, checked in each server's request log. |
| `views.mjs` | Opens every view and the pod logs; `EXPECTED_NAV` lists what must be under Add-ons. |
| `snapshot.mjs` | Snapshot of a workload full of credentials: none may reach the Markdown. |
| `timeline.mjs` | The Timeline marks a rollout likely related to the crash loop after it, behind an old warning series. |
| `moved.mjs` | A port forward whose context moves to another server never heals onto it. |
| `rollout.mjs` | The rollout card: Restart, Complete, Undo through the guard, checked in the request log. |
| `prometheus.mjs` | Metrics page, a pod's Metrics tab and Rightsizing's history from the fake's Prometheus. |
| `faults.mjs` | Fault injection on the Pods view: recovery, the Live state, the request rate. |
| `sessions.mjs` | A pod shell from the dock and a port forward that comes back after the connection drops. |
| `incidents.mjs` | Problems rows and Diagnosis cards for the incidents scenario. |
| `firstload.mjs` | The Pods view at 10,000 pods while the list is still arriving. |
| `scenarios/consoles.mjs` | Embedded consoles stay as they were left, and come back at their place when they were lost. |
| `frames.mjs` | Looks into the frame of a console, which runs in a process of its own. |
| `scenarios/addons.mjs` | Add-ons: found, added, removed, not in the sidebar, not readable, a row action, SeaweedFS, a console in the browser. |
| `scenarios/reconnect.mjs` | A cluster opened before it can be reached comes back whole, with Try again and by itself. |
| `scenarios/details.mjs` | Details opened by links: a missing object says so whatever its name is, Try again asks for it again, and they follow what is done to their object. |
| `scenarios/keyboard.mjs` | The / key goes to the sidebar's filter, also when the sidebar is folded away. |
| `scenarios/lists.mjs` | On a list that changes several times a second, health chips and bulk actions take every click and the keyboard and a typed filter stay. |
| `scenarios/tabs.mjs` | The tabs come back after a restart, with the view opened last in front. |
| `scenarios/menus.mjs` | An open menu closes when a key brings another tab, cluster or view to the front. |
| `scenarios/editors.mjs` | A RoleBinding's subjects and the data of a ConfigMap and a Secret, changed several times in a row in their details. |
| `scenarios/live-views.mjs` | What the user is in the middle of stays while the views redraw. |
| `scenarios/rightsizing.mjs` | Apply… changes the resources and leaves the image and the replicas as they are. |
| `scenarios/advisor.mjs` | Fix… changes what the finding names, and the next apply of the manifest keeps an autoscaler's replicas. |
| `scenarios/undo.mjs` | The rollout card offers Undo after an apply only when the pod template changed. |
| `drive.mjs` | For the scenarios: find by text, open a view or an object's details, wait, read and write the fake cluster. |
| `scenarios/small.mjs` | The page at 900x600, 800x560, 640x480 and 540x480: nothing cut off, covered or out of reach. |
| `scenarios/timeline-start.mjs` | Argo CD entries on a Timeline that is the first view drawn. |
| `cdp.mjs` | The browser driver: navigate, wait, click, type, keys, screenshots, console and network problems. |
