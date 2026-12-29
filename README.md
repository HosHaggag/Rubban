<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo-dark.png">
    <img src="docs/images/logo-light.png" alt="Rubban · رُبّان" width="460">
  </picture>
</h1>

<p align="center">
  A free, open-source Kubernetes desktop for Windows and macOS.<br>
  It works with any cluster your kubeconfig can reach: GKE, EKS, AKS, on-premises or local.
</p>

<p align="center">
  <a href="https://github.com/HosHaggag/Rubban/releases/latest"><b>Download</b></a> ·
  <a href="#2-install-on-windows">Install on Windows</a> ·
  <a href="#3-install-on-macos">Install on macOS</a> ·
  <a href="CHANGELOG.md">What's new</a>
</p>

<p align="center">
  <img src="docs/images/screenshot-problems.png" alt="Rubban's Problems page listing what is wrong in a production and a staging cluster, grouped by cluster" width="100%">
</p>

Rubban (رُبّان) is Arabic for a ship's captain, a nod to Kubernetes, which is Greek for helmsman. It uses the kubeconfig and credentials you already have, needs no account, and keeps what you do every day in one window.

## Why Rubban

- **Careful with production.** Tag a cluster as production and destructive actions ask you to type the resource name first. Edited YAML is applied only after you have reviewed the diff and a server-side dry run, and a kubeconfig import whose cluster or user names clash with your own, or whose contexts use a cluster or user it does not define, or whose users read credentials from files on your computer, is refused, so a command cannot quietly reach the wrong cluster. An earlier import that breaks these rules is left out and listed on Clusters with the reason, and when the kubeconfig behind a context name changes, Rubban drops its old connection and reads from the cluster the name points at now.
- **Made for many clusters at once.** Every tab keeps its own cluster and namespace, so production and staging sit side by side. Ctrl+K finds resources in every open cluster, the Problems page shows what is wrong in all of them, and any resource can be compared with its twin in another cluster.
- **The everyday tools are built in.** Helm, Prometheus metrics, terminals, logs of whole workloads, port forwards that survive, and add-ons for what else runs in your cluster: Argo CD, RabbitMQ, SeaweedFS, Grafana, cert-manager and more. They all come with Rubban; there is nothing to download.
- **Signs you back in.** When a cluster's credentials expire, Rubban says which cluster it is and starts the right sign-in for GKE, EKS or AKS with one click.
- **Free and light.** MIT-licensed, with no account and no paid tier. It is one small Go program that uses the system's web view, and it never changes your kubeconfig.

## Features

### What is wrong, in every cluster

The **Problems** page, the warning button in the left rail, lists crash loops, image pull errors, out-of-memory kills, pods that cannot be scheduled or never become ready, workloads below their replica count (a rolling update within its own limits is not one), failed Jobs, pending volume claims, volumes that are 85 % or 95 % full (bytes or inodes), pods, claims and namespaces stuck deleting, CronJobs that missed a run, ResourceQuotas at 90 % or used up, TLS certificates that expire within 14 days, autoscalers that cannot scale or are at their maximum, unhealthy nodes, and Argo CD applications that are degraded or out of sync, for every cluster that has a tab open. A row opens the resource in the right cluster, opens its logs, or snoozes it for an hour; the page says how many are snoozed and can show and wake them.

### What changed?

The **Timeline** view answers the first question of every incident: rollouts (with the image, env and resource changes and a diff of the pod template), ConfigMap and Secret writes, restarts, warnings, scaling, Jobs, Helm releases, Argo CD syncs and node changes of the current cluster and namespace in one chronological list, with a density strip to jump through the last hour, day or week. Changes made shortly before a burst of warnings or restarts on a workload they touch are marked **likely related**, and **What changed?** on a problem opens the 30 minutes before it started.

### An incident report in one click

**Snapshot** in the details of a pod or workload, on a Problems row, or **Snapshot namespace** in Ctrl+K, collects Rubban's diagnosis, pod and container states with the last exit codes, events (warnings first), the logs of every container and of the run that crashed, the owner chain, related Services, ConfigMaps and Secrets (names only), nodes and the namespace's open problems into one Markdown report. The values of Secrets are never included and anything that looks like a token, password or key is replaced with `‹redacted›`; that cannot catch every secret, so read the report before you share it. Copy it, save it, or **Ask AI** for a root-cause draft from your own AI CLI.

### Why it is failing, in plain words

Open an unhealthy pod or workload and its details start with a **Diagnosis**: what is wrong, the likely cause and the next step. It reads exit codes, image pull errors, missing ConfigMaps and Secrets, probes aimed at the wrong port and requests larger than any node, and puts **Logs of the crashed run**, **Events** or **Roll back** one click away. Every list marks the rows that need attention and offers **Healthy · Degraded · Failing** filters. [docs/diagnosis.md](docs/diagnosis.md) lists every explanation and what it needs to see.

### Production and staging, side by side

<img src="docs/images/screenshot-compare.png" alt="The storefront Deployment compared between a production and a staging cluster, with the replica count, image tag and an added feature flag marked" width="100%">

**Compare…** in a resource's details shows its YAML from two clusters, or two namespaces, side by side. What always differs is left out (`managedFields`, `uid`, `resourceVersion`, timestamps, `status`, and what each API server assigns: a Service's cluster IPs and node ports, a claim's volume name, owner uids and a Job's uid labels), differences are marked line by line, and a one-line summary names the fields that changed.

### What runs where

The **Fleet** view lines up the clusters you have open: a column per cluster, a row per workload, the image tag and ready replicas in each cell. Rows that run different images in prod and staging are marked **drift**, rows that exist in only some clusters **missing** (with where: "in staging"), and replica-only differences **scale differs**, with a count per cluster pair on top. Helm releases and Argo CD applications get their own sections. A cell opens the object in its cluster; **Compare…** opens the two YAMLs side by side.

### A whole workload's logs

<img src="docs/images/screenshot-logs.png" alt="Logs of the five pods of the storefront Deployment in one view, each pod in its own colour" width="100%">

Logs of a Deployment, StatefulSet, DaemonSet or Job follow its pods at once, one colour per pod, and keep up as pods come and go. Up to 20 containers are followed; beyond that the status line says how many are not, and sidecars are left out before pods. Filter with **Include** and **Exclude** (plain text or `/regex/`), and **Pause** to read while lines keep arriving. Colours the container writes are shown (the codes themselves never reach Search, the filters or Download). JSON lines read as time, level, message and `key=value` fields, and the filters take `field=value`. **Since › Custom…** takes a duration, a time today or a date and time, and **More** goes to a time (with Timestamps on), copies the shown or all lines, or the equivalent `kubectl logs` command.

**Patterns** turns the lines into a short list of templates (`GET /healthz 200 <*> trace=<*>`) with their level, count, pods and a sparkline, marks the ones that are **New** or **Spike**, and puts a banner in the toolbar when one surges. Click a pattern to see only its lines, or **Hide** it to silence the noise. It runs locally, on the lines already in the dock.

### Live usage everywhere

<img src="docs/images/screenshot-pods.png" alt="The Pods view of a production cluster with live CPU and memory for every pod" width="100%">

CPU and memory are shown for pods, workloads, namespaces and nodes against their requests, limits and capacity, and update live. History comes from Prometheus, Thanos or VictoriaMetrics when the cluster runs one.

### What requests cost, and what to change

**Workloads › Rightsizing** puts each Deployment, StatefulSet and DaemonSet's CPU and memory requests next to what it actually uses (the 7-day p95 from Prometheus when the cluster has one, otherwise metrics-server samples collected while Rubban is open), estimates what the requests cost a month, and recommends new requests. **Apply…** shows the diff and the server's dry-run before anything changes, and **Copy as kubectl** gives the same change as a `kubectl set resources` command.

### Everything else

- **Live views of every kind.** Each kind gets its own columns and details, kept up to date over a per-cluster watch connection.
- **Fast on big clusters.** Lists of thousands of pods open in well under a second: the first rows appear as soon as the API server sends them, with "2,500 of about 10,000…" in place of the count while the rest arrives, only the rows on screen are drawn, and each list stays in memory for a few minutes after you leave it, so going back to a view is instant. There are no animations.
- **Tabs like a browser.** Each tab keeps its cluster, namespace and view. **+** or Ctrl+T opens another cluster in a new tab, Ctrl+W closes one and Ctrl+Tab moves between them. Your tabs come back on the next launch.
- **Cluster switcher.** A searchable switcher (Ctrl+Shift+K) with pinned clusters, and a **Clusters** page to rename a cluster, give it an icon and a colour, and tag it production, staging or development.
- **Import a kubeconfig.** Paste one or pick a file. Rubban keeps a private copy and never changes your own kubeconfig.
- **Topology map.** **Topology** draws a namespace's Ingresses, Services, workloads, config and storage as a live graph with health on every node and pods as coloured dots. References to things that do not exist (an Ingress backend, a ConfigMap in `env`, a TLS Secret) show as red dashed nodes. Hover a ConfigMap to see everything that depends on it. Resources have the same map, around themselves, in a **Map** tab in their details.
- **Review before apply.** The Create dialog and the YAML tab show the coloured diff, the objects the change touches, kubectl's warnings and the server's dry-run result before **Apply** is enabled.
- **Advisor.** A scorecard for the tab's cluster and namespace (sidebar, after Nodes): 37 reliability, security, efficiency and hygiene checks (missing requests, limits and probes, probes on the wrong port, `latest` images, privileged or root containers, host namespaces and paths, dangerous capabilities, single replicas on production, workloads whose ready replicas all sit on one node, in one zone of a multi-zone cluster, or on spot nodes in production, missing or blocking PodDisruptionBudgets, autoscalers that cannot scale, Services that select nothing, Ingresses pointing at missing Services, Ingress certificates that do not name their host or are self-signed on production, autoscalers scaling on a CPU or memory request their target does not set, CronJobs that missed a run without a starting deadline, CronJob and Job hygiene, namespaces without quotas; the certificate checks read TLS Secrets' certificate fields, never their data, and are skipped without `list secrets`), each with why it matters and how to fix it, plus the Pod Security Standards level (privileged, baseline, restricted) of every workload. The score is 100 × passed weight ÷ total weight over every check that applies (critical 10, warning 3, info 1; suppressed findings count as passed), graded A ≥ 90, B ≥ 80, C ≥ 70, D ≥ 60, F below, per category and per namespace. **Fix…** opens the change in the usual review, so nothing changes before you have seen the diff, and Apply sends that change alone: the rest of the object, and what `kubectl apply` recorded of it, stay as they are; **Copy patch** copies a `kubectl patch` command; **Suppress** hides a finding on that cluster. Deployment, StatefulSet and DaemonSet details show their grade and top findings.
- **Capacity, and what a drain would do.** The **Capacity** view shows every node's requests, live usage and pod count against what it can hold, with its pods as tiles sized by their CPU or memory request, coloured by namespace and labelled with their workload, plus the pods still waiting for a node and why. Pick nodes and **Simulate drain**: Rubban places their pods on the other nodes the way the scheduler would (requests, pod count, node selectors and affinity, taints and tolerations, disruption budgets) and says whether it is safe, and if not, exactly why, before you press **Drain…**.
- **Actions.** Scale, restart, roll back, cordon, drain and evict, and trigger CronJobs.
- **Rollouts you can follow, and undo.** After a restart, scale, roll back, pause or apply of a Deployment, StatefulSet or DaemonSet, a card in the bottom-right corner follows the rollout live: new pods ready and not ready, old pods, revision `old → new`, and a plain verdict (Progressing, Complete, Stalled, Failing with the reason, Progress deadline exceeded, Paused). **Undo**, the new pods' logs, Pause/Resume and the details are on the card; **Watch rollout** in a workload's menu follows one started elsewhere.
- **Terminals.** Pod exec and attach, node shells and a local terminal scoped to the selected cluster open in a tabbed dock.
- **Port forwards that survive.** A forward restarts on the same local port when kubectl loses its connection, and comes back when Rubban starts again.
- **Helm.** Browse charts, and manage releases: values, history, upgrade, rollback and uninstall.
- **Argo CD › Manage.** Refresh, hard refresh, sync, terminate, set auto-sync, roll back and delete applications, with every app's error messages listed together.
- **Add-ons.** Rubban looks at what a cluster runs and offers the pages for it: Argo CD, Flux, RabbitMQ, SeaweedFS, the Prometheus Operator, Grafana, Loki, Tempo, Istio, cert-manager, External Secrets, Keycloak, KEDA, Velero and some 25 more. You choose what each cluster's sidebar shows. An add-on has an overview (version, workloads, Services with their addresses), its web consoles and its kinds, with their status in colour. Nothing is installed in the cluster.
- **Consoles inside Rubban.** The consoles of RabbitMQ, SeaweedFS and Grafana open already signed in with the login of their deployment, those of Prometheus and Alertmanager as they are. The others, such as Kibana, Kiali or the Vault UI, open in your browser through a port forward.
- **SeaweedFS.** Leader, volume slots, under-replicated and read-only volumes, disk use and disk errors at a glance, the volume servers one by one, and the addresses for S3, the filer and the master.
- **What a product can be asked to do.** Renew a cert-manager Certificate, sync an ExternalSecret, reconcile, suspend and resume Flux objects, pause and resume KEDA scaling, from the row's menu.
- **Settings › Access.** See which of the permissions Rubban's features need your identity has in the current cluster and namespace, and copy the result for an administrator.
- **Light and dark.** Follows the system theme, or pick one. A short tour shows the way around on first launch.
- **Installer and updates.** A Windows installer that needs no administrator rights. Rubban checks GitHub Releases, accepts only releases signed with its Ed25519 release key, verifies each download's SHA-256 and installs updates in place.
- **Also included.** Gateway API views, an AI CLI assistant and a read-only MCP bridge for AI tools.

Secret values never appear in resource lists. They are fetched when you press **Reveal**, or when you open a console that Rubban signs in to (RabbitMQ, SeaweedFS, Grafana) with the Secret of its deployment.

*The screenshots show two demo clusters running a sample shop.*

---

## Contents

1. [Before you start](#1-before-you-start)
2. [Install on Windows](#2-install-on-windows)
3. [Install on macOS](#3-install-on-macos)
4. [First run](#4-first-run)
5. [Build from source (WSL, Linux, macOS or Windows)](#5-build-from-source-wsl-linux-macos-or-windows)
6. [Permissions each feature needs](#6-permissions-each-feature-needs)
7. [Where Rubban keeps its data](#7-where-rubban-keeps-its-data)
8. [Troubleshooting](#8-troubleshooting)
9. [MCP bridge](#9-mcp-bridge)
10. [Security model](#10-security-model)
11. [Project layout](#11-project-layout)

Release notes are in [CHANGELOG.md](CHANGELOG.md).

Drag a table header's right-hand divider to resize that column. Widths, sorting and hidden columns are remembered per view. Double-click the divider to restore automatic sizing; focused dividers also support arrow keys and Home. Pods no longer shows a Controlled by column.

---

## 1. Before you start

Rubban does not create clusters or credentials. It uses the same kubeconfig and tools as `kubectl`. On the machine where you install it you need:

| What | Why | Check with |
|---|---|---|
| A kubeconfig with your contexts (`~/.kube/config`, or `KUBECONFIG`) | Rubban lists its contexts | `kubectl config get-contexts` |
| **kubectl** | Every cluster read and action | `kubectl version --client` |
| The credential plugin your clusters use | Log-in to the cluster: `gke-gcloud-auth-plugin` for GKE, `aws` for EKS, `kubelogin` for AKS | `kubectl get ns` works in a terminal |
| **helm** (optional) | The Helm pages | `helm version` |
| **metrics-server** in the cluster (optional) | Problems page | `list` and `watch` on pods, deployments, statefulsets, daemonsets, jobs, cronjobs, persistentvolumeclaims, storageclasses, horizontalpodautoscalers, resourcequotas, namespaces, nodes and FailedCreate events (and Argo CD applications and cert-manager Certificates when installed), and Secrets of type `kubernetes.io/tls` (for certificate expiry; their values never leave Rubban's backend), in all namespaces, for every cluster with a tab open |
| Live CPU and memory | `kubectl top nodes` |
| **Prometheus**, Thanos or VictoriaMetrics in the cluster (optional) | Usage history and the Metrics tabs | Rubban finds it on its own |

**If `kubectl get ns` works in your terminal, Rubban will work too.** Do this check first.

Release builds can bundle kubectl and helm (see [5.4](#54-bundle-kubectl-and-helm-optional)). Credential plugins are never bundled; install them with your cloud CLI.

---

## 2. Install on Windows

Windows 10 or 11, 64-bit.

### 2.1 Install the command-line tools (once)

In PowerShell:

```powershell
winget install -e --id Kubernetes.kubectl
winget install -e --id Helm.Helm            # optional, for the Helm pages
```

Then install your cloud provider's CLI and credential plugin, and get your cluster's kubeconfig the way your provider documents it. Rubban works with any cluster kubectl can reach: GKE, EKS, AKS, on-premises or local.

Open a **new** PowerShell window and check that `kubectl get ns` works.

> **Using WSL?** Rubban for Windows reads the *Windows* kubeconfig (`%USERPROFILE%\.kube\config`). A kubeconfig made inside WSL points at Linux plugin binaries that Windows cannot run, so get the kubeconfig once in Windows as well, with your provider's Windows CLI.

### 2.2 Install Rubban

1. Download `Rubban-<version>-Setup.exe` from the release page and run it. It installs for your user only (no administrator prompt), adds **Rubban** to the Start menu and offers a desktop shortcut.
2. Rubban lives in `%LOCALAPPDATA%\Programs\Rubban`. Your settings, imported kubeconfigs and logs live in `%LOCALAPPDATA%\Rubban`, so they stay the same across updates.
3. If you ran Rubban from a zip before, the first start copies its settings (from the `Rubban-Data` folder next to the zip, or from `%USERPROFILE%\Rubban\Rubban-Data`) into the new folder. The old folder is left in place.

**SmartScreen.** Rubban is not code-signed, so Windows may show *Windows protected your PC* when you run the setup or the first launch. Choose **More info**, then **Run anyway**.

**Portable.** Download `Rubban-<version>-Windows-x64.zip` instead, right-click it, choose **Properties**, tick **Unblock**, then **Extract All…**, and run `Rubban.exe`. Settings then go to a `Rubban-Data` folder next to the extracted folder. You can also run `powershell -ExecutionPolicy Bypass -File .\Install-Rubban.ps1` from the extracted folder to copy Rubban to `%USERPROFILE%\Rubban\Rubban-Windows` (add `-DesktopShortcut` for a desktop icon).

You can build both yourself with `go run ./cmd/buildtool package --os windows`, then `go run ./cmd/buildtool installer` (needs [Inno Setup 6](https://jrsoftware.org/isinfo.php)); see [section 5](#5-build-from-source-wsl-linux-macos-or-windows).

### 2.3 Update or remove

- **Update:** use **Settings › Updates**, or run the new `Rubban-<version>-Setup.exe`. Your settings are kept. A portable copy updates the same way from Settings, or by running the new zip's `Install-Rubban.ps1`.
- **Remove:** **Settings › Apps › Installed apps › Rubban › Uninstall**. The uninstaller asks whether to delete your settings too (the default is to keep them). A portable copy is removed by deleting its folder and its `Rubban-Data`.

---

## 3. Install on macOS

Requires macOS 13 Ventura or later. Use the zip that matches your Mac:

| Your Mac | Zip | `uname -m` prints |
|---|---|---|
| Apple silicon (M1, M2, M3, M4 and later) | `Rubban-<version>-macOS-arm64.zip` | `arm64` |
| Intel | `Rubban-<version>-macOS-x64.zip` | `x86_64` |

### 3.1 Install the command-line tools (once)

With [Homebrew](https://brew.sh):

```bash
brew install kubectl
brew install helm                        # optional, for the Helm pages
```

Then install your cloud provider's CLI and credential plugin, and get your cluster's kubeconfig the way your provider documents it. Rubban works with any cluster kubectl can reach: GKE, EKS, AKS, on-premises or local.

Open a **new** Terminal window and check that `kubectl get ns` works.

### 3.2 Install Rubban

1. Double-click the zip to extract it. This gives a folder named like `Rubban-0.10.0-macOS-arm64`.
2. In Terminal, run the installer from that folder:

   ```bash
   bash ~/Downloads/Rubban-0.10.0-macOS-arm64/Install-Rubban.command
   ```

The installer:

- copies `Rubban.app` to `/Applications`, or to `~/Applications` if you cannot write to `/Applications`;
- removes the download quarantine;
- checks the app's signature with `codesign` and re-signs it for this Mac if needed;
- opens Rubban.

After that, start Rubban from Launchpad, Spotlight or the Applications folder.

**Why the installer is needed.** Rubban has no Apple Developer ID, so macOS blocks the downloaded copy. It reports the app as "damaged" or "can't be opened", or stops it with "killed". If you prefer to do the steps by hand:

```bash
cp -R Rubban.app /Applications/
xattr -dr com.apple.quarantine /Applications/Rubban.app
codesign --force --deep --sign - /Applications/Rubban.app   # only if macOS still refuses to open it
```

### 3.3 How Rubban finds your tools on macOS

Apps started from Finder, the Dock or Spotlight do not see the PATH set in `~/.zprofile` or `~/.zshrc`. At start-up, Rubban reads these settings from your login shell (zsh by default):

- `PATH` and `KUBECONFIG`;
- `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY`;
- the `CLOUDSDK_*`, `AWS_*` and `AZURE_CONFIG_DIR` cloud settings.

It also adds the Homebrew folders (`/opt/homebrew/bin`, `/usr/local/bin`) and the default install folders of cloud CLIs that do not put themselves on `PATH`. If you change these settings in your shell, quit and reopen Rubban (⌘Q).

To turn the start-up check off, set `RUBBAN_SKIP_SHELL_ENV=1` (for example with `launchctl setenv`).

### 3.4 Update or remove

- **Update:** quit Rubban (⌘Q), then run the new version's `Install-Rubban.command`. Settings are kept.
- **Remove:** drag `/Applications/Rubban.app` to the Bin. To remove settings too: `rm -rf ~/Library/Application\ Support/Rubban`.

---

## 4. First run

1. **Choose a cluster** in the selector at the top left. Rubban lists the contexts from your kubeconfig and does not contact any cluster before you pick one.
2. **Choose a namespace** in the top bar, or keep *All namespaces*.
3. **Use the sidebar:**
   - Overview, Applications, Topology, Fleet, Nodes and Advisor;
   - **Add-ons**: the pages, consoles and kinds of the products you added for this cluster, and **All add-ons**, where you add and remove them. A number beside it counts what Rubban found in the cluster and you have not looked at yet. Argo CD and RabbitMQ are there from the start in a cluster that runs them. Removing one takes it out of the sidebar only: nothing changes in the cluster, and its objects stay on Problems, on the Timeline and under Custom Resources;
   - Workloads, Config, Network and Storage;
   - Namespaces, Capacity (node fill, pod tiles and the drain simulator), Events, Timeline, Helm and Access Control;
   - Custom Resources, by API group.
   Ctrl-click (⌘-click on macOS) opens a view in a new tab.
4. **Tabs work like a browser's.** Each tab remembers its cluster, namespace and view, so two clusters can be open side by side. **+** at the end of the tab bar (or Ctrl+T) opens another cluster in a new tab; the selector at the top left switches the *current* tab's cluster. Last session's tabs come back on the next launch, and so do the sidebar's open groups, filters and list settings, also when Rubban had to start on another port ([section 7](#7-where-rubban-keeps-its-data)).
5. **Problems.** The triangle button at the bottom of the left rail lists what is wrong in every cluster you have open, with a red or amber count on the button and a dot on each affected cluster's tab. Click a row to open the resource (switching the current tab to that cluster), or use **Logs** and **Snooze 1 h**. Closing the last tab of a cluster removes its problems.
   **Timeline** in the sidebar lists what changed in the tab's cluster and namespace, newest first. Pick 1h, 6h, 24h or 7d, click a bar of the strip to jump there, toggle categories with the chips (Alt-click shows one category only), and click an entry for its detail or the pod-template diff. **Likely related only** keeps the changes that came shortly before warnings or restarts on a workload they affect, and those warnings.
6. **Fleet.** **Fleet** in the sidebar shows every workload of the clusters you have open side by side (or the clusters you pick with **Clusters…**): image tags, ready replicas, and **drift**, **missing** and **scale differs** marked, plus Helm releases and Argo CD applications. Filter by text, namespace or kind, tick **Only drift**, or sort by drift; click a cell to open it in its cluster, or **Compare…** for the YAML of the two clusters that differ. It refreshes every 30 seconds.
7. **Compare.** **Compare…** in a resource's details shows the same resource on two sides, for example prod and staging, in a new tab: cleaned, sorted YAML with the differing lines marked (**Hide unchanged**, **Include status**, **Swap sides**, **Copy diff**). Secrets are never compared.
8. **Create and edit with a review.** In **Create** and in a resource's **YAML** tab, press **Review** to see exactly what would change (diff, objects, warnings, and the cluster's own validation or admission errors) before **Apply** unlocks. Editing the text after a review locks it again.
9. **Expired credentials show up where you look.** A cluster whose credentials expired gets an amber ring on its tab, in the selector and on the hotbar, and a banner with **Sign in again**. It opens the terminal dock running the one command that fixes it (`gcloud auth login`, `az login` or `aws sso login --profile …`, chosen from the cluster's kubeconfig); when the login finishes, the views reconnect.
   **Workloads › Rightsizing** shows requested against used CPU and memory per workload, the monthly cost of the requests (set your prices per vCPU-hour and GiB-hour above the table) and what the recommendations would save (or add, when the requests are too low overall). Filter by status, expand a row for each container, and use **Apply…** to review and apply a recommendation or **Copy as kubectl** to run it yourself. Without Prometheus the numbers come from metrics-server samples taken while Rubban has the cluster open, so leave it open a while before trusting a recommendation.
10. **Click any row** for its details: overview, metrics, YAML and events. Use ⋮ or right-click for that row's actions.
   **Right-click works on everything else that stands for something**, too: the head of a column, rows of Problems, entries of the Timeline, cells of Fleet, resources on a map, tiles of Capacity, labels, containers and links in the details, tabs, sidebar entries, clusters and the sessions in the dock. The menu says what it is on, and in which cluster when that is not the one in front. After the object's own actions come the ones every object has: copy its name, the `kubectl` command that reads it or its YAML (never a Secret's), show only its namespace, compare, map, snapshot, timeline. What deletes or evicts is always last, and the production guard asks as it does everywhere. Shift+right-click, text fields, terminals and selected text show the system's own menu.
11. **Settings** is the gear at the bottom of the sidebar. It holds:
   - what your identity may do in the current cluster (**Access**);
   - the Prometheus service used for each cluster (or none);
   - the node shell image;
   - the keyboard shortcuts.
11. **Do things from Ctrl+K.** Type a command instead of clicking: `restart storefront`, `scale cart to 3`, `logs orders`, `shell cart`, `pf storefront 8080:80`, `rollback storefront`, `delete pod cart-7d9f8-x2k4q`, `cordon worker-2`, `trigger cronjob nightly-report`, `ns shop`, `use staging`, `new tab staging`, `deployments in payments on staging`, `compare storefront with staging`, `theme dark`. A row at the top says exactly what will run, on which cluster (production is marked in red), before you press Enter; a name that only resembles the target is never run by Enter alone. Tab completes, ↑ in an empty box recalls your last 20 commands, and `?` lists them all.

| Shortcut | Windows | macOS |
|---|---|---|
| Command palette (views, resources and commands in all open clusters) | Ctrl+K | ⌘K |
| Open a search result in a new tab | Ctrl+Enter | ⌘Enter |
| Cluster overview | Ctrl+1 | ⌘1 |
| Switch cluster (current tab) | Ctrl+Shift+K | ⌘⇧K |
| Open a cluster in a new tab | Ctrl+T | ⌘T |
| Close tab · next tab · previous tab | Ctrl+W · Ctrl+Tab · Ctrl+Shift+Tab | ⌘W · Ctrl+Tab · Ctrl+Shift+Tab |
| Show or hide the terminal dock | Ctrl+\` | Ctrl+\` |
| Filter the sidebar | / | / |
| Close the details panel | Esc | Esc |
| Move between rows of a list (with a row focused) | ↑ ↓ · PageUp PageDown · Home End | ↑ ↓ · PageUp PageDown · Home End |
| Open the menu of the row, column or button that has the focus | Shift+F10 or the Menu key | Right-click only |
| The system's own menu instead of Rubban's | Shift+right-click | Shift+right-click |
| Move between the items of a menu (row ⋮, right-click, Columns, the log dock's More) | ↑ ↓ · Home End | ↑ ↓ · Home End |
| Next · previous match in the log search | Enter · Shift+Enter | Enter · Shift+Enter |

Labels, containers, map nodes and the cluster's name in the status bar take no keyboard focus: their menus open with the mouse only.

Logs opened for a workload follow its pods, up to 20 containers at once: when there are more, the first container of every pod comes before the second of any, the status line counts the ones not followed and a pod with none has a dashed chip. Each pod has its own colour and a chip in the toolbar to hide it, **Include** and **Exclude** accept text or `/regex/`, and **Pause** holds the view while new lines are still collected (up to about 4 MB are kept). **Patterns** (next to **Lines**) groups the lines into templates with counts, pods and a trend, and flags new and spiking ones; click a row to filter the lines to it, **Hide** to leave it out, and remove the `pattern:` chip to see everything again.

During an incident, **Snapshot** in a pod's or workload's details, on a Problems row, or *Snapshot namespace* in Ctrl+K builds one redacted Markdown report: diagnosis, pods, last terminations, events, logs (including the run that crashed), related objects, nodes and open problems. **Copy Markdown** or **Save as file** for a ticket or a chat; **Ask AI** sends the same redacted report to the AI CLI chosen in Settings and shows its root-cause draft next to exactly what was sent.

---

## 5. Build from source (WSL, Linux, macOS or Windows)

Rubban is one Go program. The Windows zip can be built on Linux, WSL, macOS or Windows. The macOS zips must be built on a Mac, because the desktop shell links against Cocoa.

### 5.1 Prerequisites

- **Go 1.26 or newer** (`go version`).
- **macOS builds:** the Xcode command line tools (`xcode-select --install`).
- **Windows builds:** nothing else. The desktop shell uses the WebView2 runtime that Windows 11 and up-to-date Windows 10 already have.
- **Linux desktop builds** (only to run the window on Linux, which is not a supported target): `libwebkit2gtk-4.1-dev` and `libgtk-3-dev`. `rubban web` needs none of this.
- **Optional:** `rcodesign`, to sign macOS builds ad hoc when building on Linux/WSL: `cargo install apple-codesign`. Without it, the macOS zip is unsigned and `Install-Rubban.command` signs the app on the Mac.
- **Optional, for the UI unit tests and ESLint only:** Node.js 24 (`npm install`, then `npm run lint` and `npm run test:ui`). Nothing in the build or at run time uses Node. `npm run test:e2e` also drives Rubban in a headless Chromium against the fake API server; `test/e2e/README.md` says what it needs.

### 5.2 Run and test

```bash
cd path/to/rubban
go test ./...                              # unit tests (add -tags desktop on Windows or macOS to include the shell)
go run ./cmd/rubban web                    # serve the UI on a loopback URL and open it in a browser
go run -tags desktop ./cmd/rubban          # run the desktop app (Windows or macOS; in WSL this needs WSLg)
```

When run from source, settings go to `./data`. Use `RUBBAN_DATA_DIR=/some/path` to choose another folder.

### 5.3 Build release zips

```bash
go run ./cmd/buildtool package --os windows                  # release/Rubban-<version>-Windows-x64.zip
go run ./cmd/buildtool package --os darwin --arch arm64      # release/Rubban-<version>-macOS-arm64.zip (on a Mac)
go run ./cmd/buildtool package --os darwin --arch x64        # release/Rubban-<version>-macOS-x64.zip (on a Mac)
```

`go run ./cmd/buildtool installer` (Windows, needs Inno Setup 6) wraps that folder into `release/Rubban-<version>-Setup.exe`. The Windows zip holds `Rubban.exe`, `rubban-cli.exe` (for `web` and `mcp`), `VERSION`, `Install-Rubban.ps1`, this README, the licence files and `tools/` when kubectl and helm are bundled. The macOS zip holds `Rubban.app`, `Install-Rubban.command` and this README. Builds made on a Mac are signed ad hoc with `codesign`; builds made on Linux/WSL use `rcodesign` when it is installed.

To copy the zips from WSL to your Windows Downloads folder:

```bash
cp release/*.zip /mnt/c/Users/$(cmd.exe /c 'echo %USERNAME%' 2>/dev/null | tr -d '\r')/Downloads/
```

### Updates

Packaged builds check `github.com/HosHaggag/Rubban/releases/latest/download/latest.json` shortly after start and every six hours (**Settings › Updates**; on macOS also **Help › Check for updates…** in the menu bar). The app fetches `latest.json` and `latest.json.sig` from GitHub over HTTPS only, following redirects only to GitHub's own hosts, and verifies the signature with the release public keys built into the binary before it reads the manifest; a manifest that is unsigned or signed with another key is refused ("Update rejected: the update manifest is not signed by Rubban's release key"). It then downloads only a version newer than the one running, verifies the file's size and SHA-256 against the signed manifest, and installs through a small helper (`apply-update.ps1` on Windows, `apply-update.sh` on macOS, both carried inside the Rubban binary) that runs after Rubban exits, so no installer window or browser download is involved. The downloaded file is hashed again right before the helper runs. Installed with `Setup.exe`, Rubban updates through the new `Setup.exe`, run silently. On macOS and in a portable copy the new version changes places with the old one by renaming, all of it or nothing: when something cannot be replaced, the previous version stays as it was and Rubban says what was in the way. A portable copy updates even while its `rubban-cli.exe` runs as the [MCP bridge](#9-mcp-bridge), and other files in its folder are left alone. Downloads are capped at 500 MB.

### Release signing (maintainers)

Releases are signed with an Ed25519 key. The private half lives only in the GitHub Actions secret `RUBBAN_SIGNING_KEY`; the public half is compiled into every build from `internal/updater/pubkey.go`.

- **Make the key once:** `go run ./cmd/buildtool keygen --out ~/rubban-signing.key`. This writes the private key to that file (owner-only, outside the repository; keygen refuses to overwrite it or to write inside the repo), adds the public key to `internal/updater/pubkey.go` and prints the key id. Commit `pubkey.go`. Put the file's single line into the repository secret `RUBBAN_SIGNING_KEY` (Settings › Secrets and variables › Actions). Keep the file somewhere safe: without it no further release can be signed, and without a release signed by it no installed copy will accept a new key.
- **What a release publishes:** the workflow runs `buildtool sign` on `latest.json`, `SHA256SUMS.txt`, the zips and the installer, and uploads a `<file>.sig` next to each. A `.sig` is one line, `rubban-ed25519-v1 <key id> <base64 signature>`. The workflow fails before publishing when the secret is missing, so there are no unsigned releases.
- **Verify a download by hand:** `go run ./cmd/buildtool verify Rubban-<version>-Windows-x64.zip` with the `.sig` beside it (uses the keys in your checkout), or with any Ed25519 tool and the public key from `pubkey.go`.
- **Rotate:** run `keygen` with a new file, which appends the new public key; publish one release signed with the **old** key so every installed copy learns the new one; switch the secret to the new private key; remove the old public key from `pubkey.go` in a later release once no installation older than that first one is left. A build whose key list is empty refuses every update.
- **Installed copies older than the first signed release** verify nothing; they take `latest.json` as before and update to the signed release like any other. From that release on, every copy verifies.

### Releasing (maintainers)

There is one GitHub Actions workflow, **Build and release**, and it runs only when started by hand (Actions › Build and release › Run workflow, on the branch to release). Nothing runs on pushes or pull requests. The workflow reads the version from the `VERSION` file, refuses to run without a `## <version>` section in `CHANGELOG.md` or when tag `v<version>` already exists at another commit, bundles the official kubectl and helm (versions in `cmd/buildtool/tool-versions.json`, checksums verified), builds the Windows and macOS zips, smoke-tests them, signs them (see Release signing above) and publishes them as release `v<version>` with `SHA256SUMS.txt`, `latest.json`, their `.sig` files and the changelog section as the release notes. Turn **publish** off to only build: the zips are then kept as workflow artifacts.

```bash
# 1. add "## 0.12.1: …" to CHANGELOG.md
# 2. put 0.12.1 in VERSION (or: go run ./cmd/buildtool release patch, which also commits and tags)
# 3. commit, push, then start "Build and release" from the Actions tab
```

### 5.4 Bundle kubectl and helm (optional)

Point the build at binaries for the *target* platform. They are copied into `tools/` next to `Rubban.exe`, or into `Rubban.app/Contents/Resources/tools`, with their SHA-256 checksums recorded in `tool-provenance.json`. `go run ./cmd/buildtool fetch-tools win32 x64 tools-dl` downloads checksum-verified copies from the official sources.

```bash
RUBBAN_BUNDLE_KUBECTL=~/dl/windows/kubectl.exe RUBBAN_BUNDLE_HELM=~/dl/windows/helm.exe go run ./cmd/buildtool package --os windows
RUBBAN_BUNDLE_KUBECTL=~/dl/darwin-arm64/kubectl RUBBAN_BUNDLE_HELM=~/dl/darwin-arm64/helm go run ./cmd/buildtool package --os darwin --arch arm64
```

Rubban uses bundled tools first and falls back to the ones on PATH.

### 5.5 Useful environment variables

| Variable | Effect |
|---|---|
| `RUBBAN_DATA_DIR` | Folder for settings and session files |
| `RUBBAN_PORT` | `rubban web` only: the loopback port to listen on (default: chosen by the system) |
| `RUBBAN_SKIP_SHELL_ENV=1` | macOS/Linux: do not read the login shell's environment at start-up |
| `RUBBAN_DISABLE_PTY=1` | Use the simple pipe terminal instead of a native pseudo-terminal |
| `RUBBAN_DISABLE_UPDATES=1` | Turn off the update check and installer |
| `RUBBAN_RELEASE_DIR` | Where `buildtool package` writes the release zips (default `release/`) |

---

### 5.6 Security scans

`scripts/sast.sh` runs the static scans used before a release and writes the reports to `sast-out/`: govulncheck (reachable Go vulnerabilities), gosec, staticcheck, Semgrep (Go, JavaScript, GitHub Actions and secrets rule packs), gitleaks (working tree and history), Trivy and `npm audit`. The tools are installed on first use (Go tools into `$GOPATH/bin`, Semgrep into a Python venv). Findings that are accepted by design are listed at the top of the script, with the reason; `.gitleaks.toml` and `.gitguardian.yaml` exclude test fixtures and the vendored terminal bundle from secret scanning. Keep the `go` line in `go.mod` on the latest patch release: govulncheck reports standard-library fixes against it, and the release workflow builds with exactly that version.

---

## 6. Permissions each feature needs

Rubban acts with *your* Kubernetes identity, so cluster RBAC decides what works. Every view degrades gracefully: you see a clear message instead of an error page.

| Feature | Kubernetes permissions |
|---|---|
| Browse any view | `list` and `watch` on that resource (`get` for details) |
| Search (Ctrl+K) | `list` on pods, deployments, statefulsets, daemonsets, jobs, cronjobs, services, ingresses, configmaps, secrets, persistentvolumeclaims, namespaces and nodes, in all namespaces; kinds you cannot list are skipped, and a kind whose list fails for another reason is named above the results. A Ctrl+K command lists only the kinds its verb works on (`scale` also lists replicasets) and then needs the permission of the action itself, as in the table above |
| Topology map | `list` and `watch` on ingresses, services, deployments, statefulsets, daemonsets, cronjobs, jobs, replicasets, pods, configmaps, secrets, persistentvolumeclaims, horizontalpodautoscalers and poddisruptionbudgets in the namespace; kinds you cannot list are drawn as references but not checked |
| Live CPU and memory | `metrics.k8s.io` `pods` and `nodes`: `list` |
| Usage for nodes metrics-server misses | `nodes/proxy`: `get` (kubelet summary through the API server) |
| Volume usage (the **Used** column of PersistentVolumeClaims, "Volume filling up" on Problems) | `list` on nodes and `nodes/proxy`: `get` (each node's kubelet summary, read at most once a minute per node while the cluster has a tab open); without it the column shows "—" |
| Usage history and Metrics tabs | `services/proxy`: `get` on the Prometheus service |
| Logs / exec / attach | `pods/log`: `get`; `pods/exec` and `pods/attach`: `create` (logs of a whole workload also `list` pods by its label selector) |
| Node shell | create pods in `kube-system` (privileged debug pod) |
| Port forwarding and consoles | `pods/portforward`: `create` (forwards you create are restarted and restored by Rubban with the same permission); the list of consoles reads services and pods |
| Reveal a Secret, console sign-in | `secrets`: `get` in that namespace |
| Finding add-ons | `list` on services, and on deployments, statefulsets and daemonsets (names and labels only), in all namespaces, and on the pods behind a Service with RabbitMQ's port when nothing else says what runs there; read once when you open a cluster and kept for five minutes. When you may not list them everywhere, Rubban looks in the namespace you are in and at the kinds the cluster serves, says so, and you add the rest by hand |
| Add-on actions | `patch` on the kind: External Secrets (**Sync now**), Flux (**Reconcile now**, **Suspend**, **Resume**), KEDA (**Pause**, **Resume**); `update` on `certificates/status` for cert-manager's **Renew now** |
| SeaweedFS health | `pods/proxy`: `get` in its namespace (the metrics pages of its masters and of at most 20 volume servers); without it the page shows its components and addresses only |
| Argo CD › Manage | `applications.argoproj.io`: `get`, `list`, `watch`, `patch`, `delete` in the Argo CD namespace |
| Edit, scale, restart, delete | `patch`, `update` or `delete` on the resource |
| Expand a volume claim | `patch` on `persistentvolumeclaims` (through the same review as an edit), `get` on its StorageClass |
| Compare across clusters | `get` on the resource in each cluster (Secrets are refused) |
| Timeline | `list` and `watch` on events, pods, replicasets, deployments, statefulsets, daemonsets, controllerrevisions, jobs, cronjobs, horizontalpodautoscalers and nodes (and Argo CD applications); `list` on configmaps and secrets (metadata only: names and write times, never values); Helm reads release history with the same permissions as `helm history`. Sources you cannot read are named on the page and skipped |
| Fleet | `list` on deployments, statefulsets, daemonsets and cronjobs in all namespaces of each cluster; Helm releases need what `helm list` needs (Secrets in the release namespaces), Argo CD sections `list` on `applications.argoproj.io`. Kinds you cannot list show as unreadable in that cluster's column |
| Incident snapshot | `get` on the object and its owners; `list` pods, events, services, configmaps, secrets (names only are used), ingresses and horizontalpodautoscalers in the namespace, and nodes; `pods/log`: `get`. A part you may not read is noted in the report and the rest is still collected |
| Review before apply | `create`/`patch` with dry-run on the resource (the review asks the API server to validate the manifest without storing it) |
| Rollout tracker | `list` and `watch` on the workload's kind, `pods` and `replicasets` (Deployments) or `controllerrevisions` (StatefulSets, DaemonSets) in its namespace; **Undo** and **Pause** need `patch` on the workload |
| Rightsizing | `list` and `watch` on deployments, statefulsets, daemonsets, pods and nodes; `metrics.k8s.io` or `services/proxy` on Prometheus for usage; `patch` on the workload to apply a recommendation |

**Settings › Access** checks all of these for you: it asks the cluster what your identity may do in the namespace you choose, and **Copy as text** gives you something to send to an administrator.

Argo CD actions do not need an Argo CD login. Rubban updates the Application objects the same way the Argo CD API server does, so your cluster RBAC decides what you can do. A sync applies the sync options and the retry the application declares, which the Sync dialog shows ticked and can change for that one sync; a rollback applies the old revision with the same options and without its hooks. If you cannot list Argo CD applications in all namespaces, Rubban falls back to the `argocd` namespace.

---

## 7. Where Rubban keeps its data

| Install | Settings and session files |
|---|---|
| Windows, installed with `Setup.exe` | `%LOCALAPPDATA%\Rubban` |
| Windows, installed with `Install-Rubban.ps1` | `%USERPROFILE%\Rubban\Rubban-Data` |
| Windows, extracted zip | `Rubban-Data` next to the extracted folder |
| macOS | `~/Library/Application Support/Rubban` |
| From source | `./data` in the repository |

This folder holds:

- `preferences.json`: settings, pinned clusters, cluster labels, colours and environment tags, and each cluster's Prometheus and add-on choices;
- `ui-state.json`: what the page remembers: open tabs, the sidebar's open groups, sorting, hidden columns and widths, filters, snoozed problems, hidden Advisor findings, rightsizing prices, the dock's height and log options;
- `forwards.json`: the port forwards you created, restored (on the same local ports) the next time Rubban starts;
- `port`: the loopback port of the last launch, used again when it is free. Nothing depends on it: on another port Rubban starts with the same tabs and settings;
- `update-state.json` and `updates/`: the last update check and downloaded updates;
- `window.json`: the size and place of the desktop window, and whether it was maximized;
- `consoles.json`: the loopback port of each embedded console, so that it has the same address, and with it its own login and settings, after a restart;
- `proxies/`: on macOS and Linux, one small file for each `kubectl proxy` that Rubban runs, so that the next start can end those a crash left behind;
- `connection.json`: the local API address and token, written while Rubban runs, for the MCP bridge;
- `kubeconfigs/`: private copies of kubeconfigs you imported (mode 0600), one file each plus `index.json`;
- `logs/rubban.log`: errors and start-up problems as JSON lines (rotated at 5 MB, three old files kept). Open its folder with **Settings › Help › Open log folder** (on macOS also **Help › Open log folder** in the menu bar).

Rubban never writes to your own kubeconfig; imported kubeconfigs are separate copies that Rubban merges into the `KUBECONFIG` of the kubectl and helm processes it starts. When `preferences.json` or `ui-state.json` is damaged, Rubban sets it aside with `.bad` after its name and starts a new one. Deleting the folder resets Rubban; with `rubban web`, the browser also keeps a copy of `ui-state.json` until you clear its data for Rubban's address.

---

## 8. Troubleshooting

| Symptom | What to do |
|---|---|
| The window's buttons (minimize, maximize, close) are off the screen, or it opens in a place you do not want | Up to version 0.14.1 the window opened larger than a small screen: press **Win+↑** (macOS: **Window › Zoom**) and update Rubban. Later versions open where the window was last time, always inside the screen. To start over, quit Rubban and delete `window.json` in its data folder ([section 7](#7-where-rubban-keeps-its-data)). |
| No contexts in the cluster selector | Run `kubectl config get-contexts` in a terminal. On macOS, if Terminal shows contexts but Rubban does not, check where `KUBECONFIG` is set (see [3.3](#33-how-rubban-finds-your-tools-on-macos)) and restart Rubban. |
| A banner says "Credentials for … expired" | Choose **Sign in again** and finish the login in the browser window it opens. Rubban needs `gcloud`, `az` or `aws` on your PATH for that; without it, sign in from your own terminal and press **Retry**. |
| A port forward shows `error: local port … is in use` | Another program holds that port after Rubban restarted. Stop the forward and create it again on a free port, or close the other program and press **Restart**. |
| `executable … not found` for a credential plugin (`gke-gcloud-auth-plugin`, `kubelogin`, `aws`, …) | Your kubeconfig names a plugin that is not installed or not on `PATH`. Install it with your cloud provider's CLI, open a new terminal, and check that `kubectl get ns` works. Then restart Rubban. |
| `kubectl is not installed or not on PATH` | Install kubectl ([2.1](#21-install-the-command-line-tools-once) or [3.1](#31-install-the-command-line-tools-once)), or bundle it in the build ([5.4](#54-bundle-kubectl-and-helm-optional)). |
| CPU and memory show `—` everywhere | metrics-server is missing or not ready. `kubectl top nodes` shows the same problem. |
| One node shows **no data** | metrics-server could not scrape that node, and Rubban could not read the kubelet either. Hover the cell for the reason. Usually you lack `nodes/proxy` permission, or that node's kubelet is unhealthy. Totals then cover the nodes that reported. |
| Metrics tabs are empty | No Prometheus was found. Pick the service in **Settings › Metrics**, or check `services/proxy` permission. |
| RabbitMQ: "Could not open the RabbitMQ console" | Check that the management plugin is enabled (port 15672), that you have `pods/portforward` permission, and that a RabbitMQ pod is Ready. Press **Try again**. |
| RabbitMQ: the console asks for a login | The row above the console says why. "Could not be read" names what you may not read; "refused the login" means the user was changed after install. Put it right and press **Reload console**, or sign in by hand. |
| A product is missing under **Add-ons › Found in this cluster** | The line above the lists says what your sign-in may not read. The add-on's **Overview** lists what Rubban looks for, and you can add it from **Everything else** all the same. After an install press **Look again**; otherwise the answer is up to five minutes old. |
| A console says "Reconnecting" or "Waiting for …" | Its port forward was lost. Rubban starts it again by itself, and the console goes on where it was. **Network › Port Forwarding** shows the error meanwhile. |
| macOS: "Rubban is damaged" / "can't be opened" / "killed" | Run `Install-Rubban.command` again, or the three commands in [3.2](#32-install-rubban). |
| Windows: "Windows protected your PC" | Choose **More info**, then **Run anyway**. Rubban is not code-signed. |
| The terminal says "command-pipe fallback" | A pseudo-terminal could not be created. Full-screen programs (vim, top) will not work there. On Windows this needs Windows 10 version 1809 or later; otherwise you set `RUBBAN_DISABLE_PTY=1` deliberately. |
| A local terminal for a cluster ignores your aliases | This is intentional. A cluster-scoped terminal skips shell startup files so a profile cannot switch `KUBECONFIG`. A terminal opened with no cluster selected loads your normal profile. |
| Something went wrong and you want to report it | Choose **Settings › Help › Open log folder** and attach `rubban.log`. It contains no secret values. |
| Long names are cut off with `…` | Columns are sized to fit the panel; the name and the status are kept whole, and when there is no room the least important columns are hidden first (**Columns · 2 hidden** says how many). Hover a cell to see its full value, widen the window, or pick columns with **Columns**. |
| A list still shows old data after a change made elsewhere | Lists update live. If the connection was interrupted, press **Refresh** on the page to list everything again. |
| Start fresh | Quit Rubban and delete its data folder ([section 7](#7-where-rubban-keeps-its-data)). |

---

## 9. MCP bridge

`rubban mcp` is a read-only **MCP bridge** (stdio transport) that lets an AI tool read clusters through a running Rubban. Start Rubban first: the bridge connects to the local API through the `connection.json` that Rubban writes to its data folder ([section 7](#7-where-rubban-keeps-its-data)). Register one of these commands with your MCP client:

```bash
# macOS
/Applications/Rubban.app/Contents/MacOS/Rubban mcp --connection-file "$HOME/Library/Application Support/Rubban/connection.json"
```

```powershell
# Windows
& "$env:LOCALAPPDATA\Programs\Rubban\rubban-cli.exe" mcp --connection-file "$env:LOCALAPPDATA\Rubban\connection.json"
```

```bash
# From the source folder, with `go run ./cmd/rubban web` or the desktop app running
go run ./cmd/rubban mcp --connection-file ./data/connection.json
```

`RUBBAN_CONNECTION_FILE` can replace the flag, and `RUBBAN_API_URL` (`http://127.0.0.1:<port>/`) with `RUBBAN_API_TOKEN` override the file. Only the literal `127.0.0.1` host is accepted; on macOS and Linux the connection file must not be readable by other users. A stale file from a previous Rubban session cannot authenticate to a new one. Rubban writes the file again at every start, and a bridge that is already running picks it up, so closing, reopening or updating Rubban does not break the AI tool's session.

The bridge offers four tools, all read-only: `list_contexts`, `list_resources` (`context`, `resource`, optional `namespace`), `resource_details` (plus `name`) and `metrics` (`context`, optional `namespace`). Secrets are not among the resources it can list. Returned objects may contain application configuration, so use a Kubernetes identity scoped to what the AI tool should see. It implements the MCP 2025-06-18 stdio transport and tools specification and also negotiates with 2024-11-05 and 2025-03-26 clients; there are no prompts, resources, subscriptions or remote transport. Diagnostics go to stderr; stdout carries only protocol messages.

---

## 10. Security model

- **Local only.** The backend listens only on `127.0.0.1`, behind a random 256-bit token, and checks `Host` and `Origin`; requests that a page of another site makes from inside it (a script or image tag, a fetch) are refused even without an `Origin`, and so are they on the ports of embedded consoles. Each cluster gets its own `kubectl proxy`, also on `127.0.0.1`, under a random path.
- **Secrets.** Lists, watches and object reads never carry Secret values; you see key names only. Values are fetched one Secret at a time when you press **Reveal**.
- **Actions.** Actions execute directly when selected or when their form is submitted, without confirmation prompts. kubectl and helm run without a shell, and their arguments are validated.
- **Cluster terminals.** A cluster-scoped terminal gets a kubeconfig with only that context, deleted when the terminal closes.
- **Embedded consoles** (RabbitMQ, SeaweedFS, Grafana, Prometheus, Alertmanager). Each runs on its own loopback port, a different origin from Rubban, so it cannot read Rubban's token or window, and only Rubban's window can show it. Another site, or the page of another console, can at most open its address, as a link does; every other request from there to that port is refused, and only requests that read are passed on to Prometheus and to the master of SeaweedFS. These rules hold on the console's own port. The port forward behind it listens on a port of its own on `127.0.0.1` and is as open as any port forward: a program on this computer, or a web page that finds the port, can send requests to it. Consoles do not get into each other's cookies: each has its port in the names of its own, and is sent no others. That keeps two consoles from signing each other out; it is no protection from a console whose page is hostile. The browser has one set of cookies for all of 127.0.0.1, so the scripts of such a page can read and change the cookies of the other consoles that are open to scripts (RabbitMQ keeps its login in one), and get all of them sent to its own server through a port forward to it. Open the consoles of clusters and namespaces you trust. When a console shows its sign-in form, a script that Rubban adds to its page asks that port for the login, with a random token only this page is given, and fills the form: the login is read from the Secret at that moment, is never in an address, and is not kept by Rubban. A program on this computer that speaks to the port as that page does gets the same answers. The port is kept in `consoles.json`, so that the login and settings a console keeps in the browser are found again after a restart. A console belongs to the cluster it was opened on: when its context name points elsewhere, it is neither reconnected nor signed in there.
- **No telemetry.** Rubban contacts only your clusters and the services you open.

---

## 11. Project layout

```
cmd/rubban/        The program: desktop app (no arguments), `web` server and `mcp` bridge
cmd/buildtool/     Packaging, tool download, manifest, check-version and release commands (go run ./cmd/buildtool)
cmd/fakeapi/       A fake Kubernetes API server for load tests, the browser test and demos (-incidents)
cmd/benchproxy/    Measures kubectl proxy against a direct connection to one cluster (reads only)
internal/app/      Desktop shell: window, menus, dialogs, theme and the updates bridge (Wails, built with -tags desktop)
internal/server/   Backend core: HTTP and WebSocket API, kubectl runner, cluster reads, actions and apply, credentials, preferences, live socket
internal/features/ One package per feature, registered with the core: access check, add-ons (the catalog, the scan, consoles, actions, SeaweedFS), Argo CD,
                   compare, Prometheus queries and the AI assistant (extras), port forwards and consoles, console logins
                   (consolelogin), Helm, logs, metrics and rightsizing (prometheus), RabbitMQ, search, snapshot, terminals,
                   timeline, volume usage
internal/live/     kubectl proxy pool, API discovery and shared live watches (livetest: the fake API server behind cmd/fakeapi)
internal/apierr/, validate/, kobj/, textutil/, procutil/, yamlutil/, tlsinfo/, logging/, version/
                   Leaf helpers with no server dependency: API errors, input validation, object access and Secret redaction,
                   process start and stop, YAML output, TLS certificate fields, log files, the build version
internal/updater/  In-app updater and its helper scripts
internal/mcp/      MCP bridge
ui/                The interface (plain ES modules, no build step) and its styles, embedded into the binary (addons*.js: the Add-ons
                   page and an add-on's overview; what an add-on is stands in internal/features/addons/catalog.go)
scripts/           Installers (Install-Rubban.ps1, Install-Rubban.command), the UI benchmark, the regression and SAST scripts
test/e2e/          The browser test (npm run test:e2e) against the fake API server
docs/              Performance notes and measurements (perf.md), the Diagnosis catalogue (diagnosis.md)
assets/            Icons (.ico for Windows, .icns for macOS, .svg/.png)
```

Licence: MIT (see [LICENSE](LICENSE) and [THIRD-PARTY-NOTICES.md](THIRD-PARTY-NOTICES.md)).
