# What the Diagnosis explains

Open an object in Rubban and its details start with a **Diagnosis** card when something is wrong:
what is wrong, the likely cause and the next step (a hint, and buttons such as **Logs of the crashed
run**, **Events**, **Edit YAML** or **Open node**). This page lists every explanation Rubban gives and
what it needs to see before it gives it. Everything is read from the object itself, its events and
the objects around it (pods, nodes, Services, Secrets, StorageClasses) that the views already watch;
nothing is sent anywhere.

The first column is the finding's code in the source (`ui/diagnose.js`, `ui/diagnose-objects.js`,
`ui/cronjobs-core.js`, `ui/diagnosis-view.js`). `ui/diagnosis-catalogue.test.mjs` fails when a code
there is missing from this page, so the list stays complete.

The same causes give the Problems rows their titles: a crash-looping pod's row reads "Out of
memory, restarting" as its card does.

## Pods

A pod on a node that is down gets that finding alone; otherwise every finding that applies is
listed, the ones that stop the pod (red) first.

| Code | Title | When |
|---|---|---|
| `pod-node-down` | Its node … is not ready / stopped reporting | The pod's Ready condition is False with reason `NodeNotReady` and the pod has not finished. Says when it will be evicted (its `tolerationSeconds`, 300 s by default) and opens the node. |
| `evicted` | Evicted from its node | `status.reason` is `Evicted`. |
| `node-shutdown` | Ended by a node shutdown | The pod is Failed with the kubelet's reason `Terminated` (or `Shutdown`, `NodeShutdown`): a spot node taken back, an upgrade, a reboot. Says whether a controller replaces it. |
| `pod-deadline` | Stopped at its deadline | The pod is Failed with reason `DeadlineExceeded`: its `activeDeadlineSeconds`. |
| `ended` | The pod failed and is not started again | The pod is Failed for any other reason and none of its containers explains it: Kubernetes's own reason and message, or the exit codes. |
| `preempted` | Removed for a higher-priority pod | A `DisruptionTarget` condition with reason `PreemptionByScheduler`, or a `Preempted` event. Its containers' exits are then not reported as failures, as for an evicted pod and the ones above. |
| `image` | Image cannot be pulled | A container waits with `ImagePullBackOff`, `ErrImagePull` or `InvalidImageName`. |
| `start` | The container cannot start | The runtime's message (`RunContainerError`, `CreateContainerError`, or the last run of a crash loop) says the command is not on the PATH, does not exist, is not executable, or was built for another CPU architecture (`exec format error`). |
| `config` | Configuration is missing | A container waits with `CreateContainerConfigError` or `CreateContainerError`: names the missing ConfigMap or Secret, or the missing key in one. |
| `oom` | Out of memory, restarting | A container keeps restarting (`CrashLoopBackOff`, or it has just exited non-zero under `restartPolicy: Always`; a pod in phase Failed does not restart) and its last run ended `OOMKilled`. Gives its memory limit. |
| `crashloop` | Crash loop: the container keeps exiting | The same, for any other exit: the exit code and what it usually means, and when the kubelet restarted it because the liveness probe failed. |
| `failed` | Container failed | A container exited non-zero under `restartPolicy: Never` or `OnFailure`. |
| `oom-past` | Was killed for using too much memory | A running container was OOM-killed before and has restarted since. |
| `not-ready` | Running, but not ready | A running container is not ready: the newest readiness probe failure, and whether the probe aims at a port the container does not declare. |
| `liveness` | Liveness probe restarts it | Liveness probe failures in its events, the container has restarted, and no crash-loop finding already says so. |
| `unschedulable` | Cannot be scheduled | The pod is Pending with `PodScheduled` False: the scheduler's reasons one per line with how many nodes each rules out (CPU, memory, taints, node selector or affinity, pod (anti-)affinity, volume zone, host ports, topology spread, cordoned nodes, unbound claims, pod and volume limits), the change that would help most, and first of all a request larger than any node can ever fit. |
| `init-running` | Waiting for an init container | Pending, scheduled, and an init container is running: how long it has run. |
| `sandbox` | The pod network cannot be set up | Pending, scheduled, and the newest relevant event is `FailedCreatePodSandBox`: no free pod IPs on the node, or the CNI plugin failing. |
| `volume` | A volume cannot be mounted | Pending, scheduled, and the newest relevant event is `FailedMount` or `FailedAttachVolume`: names the missing ConfigMap, Secret or claim, a disk still attached to another node (Multi-Attach), or a driver that timed out. An image pull or a started container after the event clears it. |
| `starting` | Starting | Pending, scheduled, and none of the above: the image being pulled, if an event says so. |

## Workloads (Deployments, StatefulSets, DaemonSets, ReplicaSets)

A workload's card first gathers its pods' findings, one line per cause with the pods that have it
(the codes above). Then:

| Code | Title | When |
|---|---|---|
| `failed-create` | Pods cannot be created | The newest `FailedCreate` or `SuccessfulCreate` event of the workload (or, for a Deployment, of its ReplicaSet in the same namespace) is a `FailedCreate`: a used-up ResourceQuota (named, with a link), Pod Security, an admission webhook, a missing ServiceAccount or a LimitRange. |
| `state` | (the list's status, for example Rollout stuck) | Nothing above applies but the list marks the object Degraded or Failing: the card repeats why. |

## Jobs

| Code | Title | When |
|---|---|---|
| `job-backoff` | The Job gave up after too many failures | The `Failed` condition has reason `BackoffLimitExceeded`: how many pods failed and the backoff limit. |
| `job-deadline` | The Job ran out of time | The `Failed` condition has reason `DeadlineExceeded`: its `activeDeadlineSeconds`. |
| `job-failed` | The Job failed | Any other `Failed` condition. |

A Job's refused pods give `failed-create` as for workloads.

## CronJobs

| Code | Title | When |
|---|---|---|
| `cron-invalid` | The schedule is not valid | `spec.schedule` is not five fields (or a macro such as `@hourly`) that Kubernetes accepts. |
| `cron-timezone` | The time zone is not known | `spec.timeZone` is not an IANA time zone name. |
| `cron-suspended` | Suspended | `spec.suspend` is true; offers **Resume**. |
| `cron-forbid` | An old run blocks new ones | `concurrencyPolicy: Forbid` and a run that started before the previous scheduled time is still active. |
| `cron-missed` | Too many missed start times | A `TooManyMissedTimes` event (the controller stopped counting missed runs and waits for the next schedule). |
| `cron-last-failed` | The last run failed | Its newest Job failed; offers **Suspend** when the next runs would fail the same way. |
| `cron-late` | Missed its last run | Not suspended, and the last scheduled time (in `spec.timeZone`, UTC when unset) passed more than five minutes ago, or more than `startingDeadlineSeconds`, without a run, and no finding above explains it. |

## Nodes

| Code | Title | When |
|---|---|---|
| `node-unreachable` | The kubelet stopped reporting | No Ready condition, or Ready is `Unknown`. |
| `node-not-ready` | Not ready | Ready is False: the kubelet's message, with a hint when it names the network plugin or PLEG. |
| `node-network` | Its network is not set up | `NetworkUnavailable` is True. |
| `node-MemoryPressure` | Memory pressure | The condition is True. |
| `node-DiskPressure` | Disk pressure | The condition is True. |
| `node-PIDPressure` | Too many processes | The condition is True. |
| `node-cordoned` | Cordoned | `spec.unschedulable` is true. |
| `node-blast` | N workloads have every ready pod here | Any finding above but a plain cordon, and some workloads run all their ready pods on this node. |

## Services and Ingresses

| Code | Title | When |
|---|---|---|
| `svc-no-match` | The selector matches no pod | A Service with a selector (not `ExternalName`) matches no running pod in its namespace: the closest pods and which labels differ. |
| `svc-not-ready` | No matching pod is ready | Pods match, none is ready. |
| `svc-port-name` | Its target port does not exist | A named `targetPort` that no matching pod's containers declare. |
| `ing-no-service` | Its backend Service does not exist | A rule or the default backend names a Service the namespace does not have. |
| `ing-no-port` | Its backend port does not exist | The Service exists but has no such port number or name. |
| `ing-no-secret` | Its TLS Secret does not exist | A `tls` entry names a Secret the namespace does not have. |
| `ing-cert` | Its certificate has expired / expires soon | The TLS Secret's certificate expires within 14 days or has expired. |

## Persistent volume claims

| Code | Title | When |
|---|---|---|
| `pvc-full` | Volume filling up / Volume almost full | A bound claim is 85 % / 95 % full in bytes or inodes, as the node's kubelet reports it (needs `get nodes/proxy`), counted as `df` counts it. Offers **Expand…**, which says so when its StorageClass does not allow it. |
| `pvc-provisioning-failed` | The volume could not be created | Pending, with a `ProvisioningFailed` event that is not about a missing StorageClass. |
| `pvc-static` | Waiting for a matching PersistentVolume | Pending with `storageClassName: ""`. |
| `pvc-no-class` | Its StorageClass does not exist | Pending, naming a class the cluster does not have (lists the ones it has). |
| `pvc-no-default` | No default StorageClass | Pending, naming no class, and no class is marked default. |
| `pvc-first-consumer` | Waiting for its first pod (this is normal) | Pending on a `WaitForFirstConsumer` class and no pod uses it yet. Problems does not list it. |
| `pvc-provisioner` | Waiting for the provisioner … | Pending with an `ExternalProvisioning` event and no failure: red after five minutes. |

## Autoscalers (HorizontalPodAutoscalers)

| Code | Title | When |
|---|---|---|
| `hpa-no-target` | Its target does not exist | `AbleToScale` is False and the message says the target was not found. |
| `hpa-cannot-scale` | It cannot change the replica count | `AbleToScale` is False for another reason. |
| `hpa-no-metrics` | It cannot read its metrics | `ScalingActive` is False (but not with the reason `ScalingDisabled`, which is a target scaled to zero), or a metrics failure event: a missing CPU or memory request, metrics-server missing or without samples, or a custom metrics adapter. |
| `hpa-at-max` | Pinned at its maximum | `ScalingLimited` is True with reason `TooManyReplicas`. |

## Stuck deletions

Shown for anything with a `deletionTimestamp` that is still there.

| Code | Title | When |
|---|---|---|
| `deleting-node` | Deleting, but its node is not ready | A deleted pod whose node is not ready: the kubelet that would remove it is not there. |
| `deleting-grace` | Stopping | A deleted pod still inside its grace period: seconds left and the containers still running. |
| `deleting-finalizers` | Held by finalizers | The grace period ended and the pod has finalizers. |
| `deleting-overdue` | Deletion overdue | The grace period ended and nothing holds it. |
| `ns-discovery` | An API the cluster cannot reach blocks the deletion | A Terminating namespace with `NamespaceDeletionDiscoveryFailure`: the API groups that do not answer. |
| `ns-failure` | Some content could not be deleted | `NamespaceDeletionContentFailure`. |
| `ns-content` | Objects are still inside | `NamespaceContentRemaining`: the kinds and counts left. |
| `ns-finalizers` | Finalizers hold objects inside | `NamespaceFinalizersRemaining`. |
| `ns-terminating` | Terminating | None of these conditions yet: how long, and the namespace's own finalizers. |
| `pvc-protection` | Still in use | A deleted claim held by `kubernetes.io/pvc-protection`: the pods that still mount it. |
| `pvc-finalizers` | Held by finalizers | A deleted claim held by other finalizers. |
