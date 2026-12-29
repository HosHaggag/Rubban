package addons

import (
	"github.com/HosHaggag/rubban/internal/features/consolelogin"
	"github.com/HosHaggag/rubban/internal/features/forwards"
)

// Catalog is every product Rubban knows, in the order of Categories; the sidebar keeps this order.
//
// It holds data only, and only what the product's own repository or documentation says: kinds are the
// plurals of its CRDs, whatever version serves them. A console opens inside Rubban when three things are
// known: nothing but its frame headers keeps it out of a frame, it works from the root of a host, and,
// where Rubban signs in, the fields of the form and an element that exists only once signed in. Every
// other console opens in the browser. The source stands beside every action, sign-in form and Paths list.
var Catalog = []Addon{
	// --- GitOps and delivery ---
	{
		ID: "argocd", Name: "Argo CD", Category: "GitOps and delivery", Icon: "argo", Page: "argocd",
		Summary: "Keeps the cluster in step with Git and shows what has drifted.",
		Docs:    "https://argo-cd.readthedocs.io/",
		Detect: Detect{ // argoproj.io is shared with Argo Rollouts and Argo Workflows: the kind decides
			Resources: []string{"applications.argoproj.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/part-of": "argocd"}}},
			Services:  []ServiceMatch{{Labels: map[string]string{"app.kubernetes.io/part-of": "argocd"}}, {Name: "argocd-server"}},
		},
		Resources: kinds("argoproj.io", "applications", "Applications", "applicationsets", "ApplicationSets", "appprojects", "AppProjects"),
	},
	{
		ID: "flux", Name: "Flux", Category: "GitOps and delivery", Icon: "gitops",
		Summary: "Applies Git, Helm and OCI sources to the cluster and keeps them applied.",
		Docs:    "https://fluxcd.io/flux/",
		Detect: Detect{
			Groups:    []string{"kustomize.toolkit.fluxcd.io", "helm.toolkit.fluxcd.io", "source.toolkit.fluxcd.io", "fluxcd.controlplane.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/part-of": "flux"}}, {Labels: map[string]string{"app.kubernetes.io/name": "flux-operator"}}},
		},
		Resources: allKinds(
			kinds("kustomize.toolkit.fluxcd.io", "kustomizations", "Kustomizations"),
			kinds("helm.toolkit.fluxcd.io", "helmreleases", "Helm Releases"),
			kinds("source.toolkit.fluxcd.io", "gitrepositories", "Git Repositories", "ocirepositories", "OCI Repositories",
				"helmrepositories", "Helm Repositories", "helmcharts", "Helm Charts", "buckets", "Buckets"),
			kinds("image.toolkit.fluxcd.io", "imagerepositories", "Image Repositories", "imagepolicies", "Image Policies", "imageupdateautomations", "Image Update Automations"),
			kinds("notification.toolkit.fluxcd.io", "alerts", "Alerts", "providers", "Alert Providers", "receivers", "Receivers"),
			kinds("fluxcd.controlplane.io", "fluxinstances", "Flux Instances", "resourcesets", "Resource Sets"),
		),
		// https://github.com/controlplaneio-fluxcd/charts/blob/main/charts/flux-operator/templates/service.yaml
		Consoles: []Console{{ID: "web", Title: "Flux Web UI", Service: ServiceMatch{Name: `(.+-)?flux-operator`, PortName: "http-web"}, Opens: opensInBrowser}},
		Actions:  fluxActions,
	},
	{
		ID: "argo-rollouts", Name: "Argo Rollouts", Category: "GitOps and delivery", Icon: "argo",
		Summary: "Canary and blue-green deployments, promoted by hand or by analysis.",
		Docs:    "https://argo-rollouts.readthedocs.io/",
		Detect: Detect{
			Resources: []string{"rollouts.argoproj.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "argo-rollouts"}}},
		},
		Resources: kinds("argoproj.io", "rollouts", "Rollouts", "analysisruns", "Analysis Runs", "analysistemplates", "Analysis Templates",
			"clusteranalysistemplates", "Cluster Analysis Templates", "experiments", "Experiments"),
		// https://github.com/argoproj/argo-rollouts/blob/master/manifests/dashboard-install/dashboard-service.yaml
		Consoles: []Console{{ID: "dashboard", Title: "Rollouts Dashboard", Service: ServiceMatch{Name: `(.+-)?argo-rollouts-dashboard`, Port: 3100}, Path: "/rollouts", Opens: opensInBrowser,
			Note: "The dashboard has no sign-in: whoever opens it can promote and abort rollouts."}},
	},
	{
		ID: "tekton", Name: "Tekton", Category: "GitOps and delivery", Icon: "workloads",
		Summary: "Runs CI/CD pipelines as Kubernetes resources.",
		Docs:    "https://tekton.dev/docs/",
		Detect: Detect{
			Groups:    []string{"tekton.dev"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/part-of": "tekton-pipelines"}}},
		},
		Resources: allKinds(
			kinds("tekton.dev", "pipelineruns", "Pipeline Runs", "taskruns", "Task Runs", "pipelines", "Pipelines", "tasks", "Tasks"),
			kinds("triggers.tekton.dev", "eventlisteners", "Event Listeners", "triggers", "Triggers", "triggerbindings", "Trigger Bindings", "triggertemplates", "Trigger Templates"),
		),
		// https://github.com/tektoncd/dashboard (release.yaml: Service tekton-dashboard, port http 9097)
		Consoles: []Console{{ID: "dashboard", Title: "Tekton Dashboard", Service: ServiceMatch{Name: "tekton-dashboard", PortName: "http"}, Opens: opensInBrowser}},
	},

	// --- Messaging and streaming ---
	{
		ID: "rabbitmq", Name: "RabbitMQ", Category: "Messaging and streaming", Icon: "queue", Page: "rabbitmq",
		Summary: "Message broker, with its management console and the kinds of its operators.",
		Docs:    "https://www.rabbitmq.com/kubernetes/operator/operator-overview",
		Detect: Detect{
			Resources: []string{"rabbitmqclusters.rabbitmq.com"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "rabbitmq"}}, {Labels: map[string]string{"app.kubernetes.io/part-of": "rabbitmq"}}},
			Services: []ServiceMatch{{Labels: map[string]string{"app.kubernetes.io/name": "rabbitmq"}}, {Labels: map[string]string{"app.kubernetes.io/part-of": "rabbitmq"}},
				{Name: ".*rabbit.*", PortName: "management|http-stats"}},
			// Its port alone says nothing: like its page, tell a RabbitMQ from another program by the container.
			Pods: []PodMatch{{Ports: []int{15672, 15671}, Container: ".*rabbitmq.*"}},
		},
		Resources: kinds("rabbitmq.com", "rabbitmqclusters", "Clusters", "queues", "Queues", "exchanges", "Exchanges", "bindings", "Bindings",
			"vhosts", "Virtual Hosts", "users", "Users", "permissions", "Permissions", "topicpermissions", "Topic Permissions",
			"policies", "Policies", "operatorpolicies", "Operator Policies", "federations", "Federations", "shovels", "Shovels",
			"schemareplications", "Schema Replications", "superstreams", "Super Streams"),
	},
	{
		ID: "strimzi", Name: "Strimzi", Category: "Messaging and streaming", Icon: "queue",
		Summary: "Runs Apache Kafka clusters, topics, users and Connect.",
		Docs:    "https://strimzi.io/docs/",
		Detect: Detect{
			Groups:    []string{"kafka.strimzi.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app": "strimzi"}}},
		},
		Resources: allKinds(
			kinds("kafka.strimzi.io", "kafkas", "Kafka Clusters", "kafkanodepools", "Node Pools", "kafkatopics", "Topics", "kafkausers", "Users",
				"kafkaconnects", "Connect Clusters", "kafkaconnectors", "Connectors", "kafkamirrormaker2s", "MirrorMaker 2", "kafkabridges", "Bridges", "kafkarebalances", "Rebalances"),
			kinds("core.strimzi.io", "strimzipodsets", "Pod Sets"),
		),
	},
	{
		ID: "nats", Name: "NATS", Category: "Messaging and streaming", Icon: "queue",
		Summary: "Messaging server with JetStream for messages that are kept.",
		Docs:    "https://docs.nats.io/learn/deployment/",
		Detect: Detect{
			Groups:    []string{"jetstream.nats.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "nats"}}},
			Services:  []ServiceMatch{{Labels: map[string]string{"app.kubernetes.io/name": "nats"}}},
		},
		Resources: kinds("jetstream.nats.io", "streams", "Streams", "consumers", "Consumers", "keyvalues", "Key Values", "objectstores", "Object Stores", "accounts", "Accounts"),
	},

	// --- Storage ---
	{
		ID: "seaweedfs", Name: "SeaweedFS", Category: "Storage", Icon: "storage", Page: "seaweedfs",
		Summary: "Object, file and S3 store made of masters, volume servers and filers.",
		Docs:    "https://github.com/seaweedfs/seaweedfs/wiki",
		Detect: Detect{ // a Helm install has no kinds of its own; its Services name their ports swfs-master, swfs-s3 …
			Groups:    []string{"seaweed.seaweedfs.com"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "seaweedfs"}}},
			Services:  []ServiceMatch{{PortName: "swfs-.*"}},
		},
		Resources: kinds("seaweed.seaweedfs.com", "seaweeds", "Clusters", "buckets", "Buckets", "s3identities", "S3 Identities", "s3policies", "S3 Policies",
			"seaweedbackups", "Backups", "seaweedrestores", "Restores", "adminscripts", "Admin Scripts", "seaweedcsidrivers", "CSI Drivers"),
		Consoles: []Console{
			{ID: "admin", Title: "Admin dashboard", Opens: opensInside,
				// https://github.com/seaweedfs/seaweedfs/blob/master/k8s/charts/seaweedfs/templates/admin/admin-service.yaml, and as the operator
				// makes it https://github.com/seaweedfs/seaweedfs-operator/blob/master/internal/controller/controller_admin_service.go (admin-http)
				Service: ServiceMatch{Labels: map[string]string{"app.kubernetes.io/name": "seaweedfs", "app.kubernetes.io/component": "admin"}, PortName: "http|admin-http"},
				// The variables and the Secret: …/k8s/charts/seaweedfs/templates/admin/admin-statefulset.yaml and admin-secret.yaml; the
				// operator mounts the Secret its Seaweed names (…/controller_admin_statefulset.go).
				// The form, its error box and the logout link: …/weed/admin/view/layout/layout.templ.
				Login: &consolelogin.Login{
					UserEnv: []string{"WEED_ADMIN_USER"}, PassEnv: []string{"WEED_ADMIN_PASSWORD"}, User: "admin",
					Secrets: []consolelogin.SecretLogin{
						{Volume: "admin-credentials", UserKey: "adminUser", PassKey: "adminPassword"},
						{Name: "{service}-secret", UserKey: "adminUser", PassKey: "adminPassword"},
						{Name: "{instance}-admin-secret", UserKey: "adminUser", PassKey: "adminPassword"},
					},
					Form: forwards.LoginForm{User: "#username", Password: "#password", SignedIn: `a[href$="/logout"]`, Failed: ".alert-danger"},
				}},
			{ID: "master", Title: "Master status", Opens: opensInside, ReadOnly: true,
				Service: ServiceMatch{PortName: "swfs-master"},
				Also:    []ServiceMatch{{Labels: map[string]string{"app.kubernetes.io/name": "seaweedfs", "app.kubernetes.io/component": "master"}, PortName: "master-http"}}, // the operator's
				// The routes that only read, from weed/server/master_server.go, weed/command/master.go and
				// weed/server/common.go. The same port takes /vol/grow, /vol/vacuum, /col/delete and /submit
				// without a sign-in, some of them by GET, so nothing else is passed on.
				Paths: []string{"/$", "/ui/", "/seaweedfsstatic/", "/favicon.ico$", "/cluster/status$", "/cluster/healthz$", "/dir/status$", "/vol/status$"},
				Note:  "This cluster's security settings may close this page; the admin dashboard shows the same information."},
		},
	},
	{
		ID: "minio", Name: "MinIO", Category: "Storage", Icon: "storage",
		Summary: "S3-compatible object store, with the tenants of its operator.",
		Docs:    "https://github.com/minio/operator",
		Detect: Detect{
			Groups:    []string{"minio.min.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app": "minio"}}, {Labels: map[string]string{"app.kubernetes.io/name": "minio"}}},
		},
		Resources: allKinds(kinds("minio.min.io", "tenants", "Tenants"), kinds("sts.min.io", "policybindings", "Policy Bindings")),
		// https://github.com/minio/operator/blob/master/pkg/apis/minio.min.io/v2/constants.go (console Service and port names)
		Consoles: []Console{{ID: "console", Title: "Tenant console", Service: ServiceMatch{Name: ".+-console", PortName: "https?-console"}, Opens: opensInBrowser}},
	},
	{
		ID: "longhorn", Name: "Longhorn", Category: "Storage", Icon: "storage",
		Summary: "Replicated block storage on the disks of the nodes.",
		Docs:    "https://longhorn.io/docs/",
		Detect: Detect{
			Groups:    []string{"longhorn.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app": "longhorn-manager"}}},
		},
		Resources: kinds("longhorn.io", "volumes", "Volumes", "nodes", "Storage Nodes", "replicas", "Replicas", "snapshots", "Snapshots", "backups", "Backups",
			"backupvolumes", "Backup Volumes", "backuptargets", "Backup Targets", "recurringjobs", "Recurring Jobs", "engineimages", "Engine Images", "settings", "Settings"),
		// https://github.com/longhorn/longhorn/blob/master/chart/templates/deployment-ui.yaml
		Consoles: []Console{{ID: "ui", Title: "Longhorn UI", Service: ServiceMatch{Name: "longhorn-frontend", PortName: "http"}, Opens: opensInBrowser,
			Note: "Longhorn UI has no sign-in: whoever opens it can delete volumes."}},
	},
	{
		ID: "rook-ceph", Name: "Rook Ceph", Category: "Storage", Icon: "storage",
		Summary: "Runs Ceph for block, file and object storage.",
		Docs:    "https://rook.io/docs/rook/latest/",
		Detect: Detect{
			Groups:    []string{"ceph.rook.io"},
			Workloads: []WorkloadMatch{{Name: "rook-ceph-operator"}},
		},
		Resources: allKinds(
			kinds("ceph.rook.io", "cephclusters", "Clusters", "cephblockpools", "Block Pools", "cephfilesystems", "Filesystems",
				"cephobjectstores", "Object Stores", "cephobjectstoreusers", "Object Store Users", "cephnfses", "NFS Servers"),
			kinds("objectbucket.io", "objectbucketclaims", "Bucket Claims"),
		),
		// Names, ports and the password's Secret: https://github.com/rook/rook/blob/master/pkg/operator/ceph/cluster/mgr/dashboard.go
		Consoles: []Console{{ID: "dashboard", Title: "Ceph Dashboard", Service: ServiceMatch{Name: "rook-ceph-mgr-dashboard", PortName: "https?-dashboard"}, Opens: opensInBrowser,
			Login: &consolelogin.Login{Secrets: []consolelogin.SecretLogin{{Name: "rook-ceph-dashboard-password", User: "admin", PassKey: "password"}}}}},
	},

	// --- Databases ---
	{
		ID: "cloudnative-pg", Name: "CloudNativePG", Category: "Databases", Icon: "storage",
		Summary: "Runs PostgreSQL clusters with failover, backups and pooling.",
		Docs:    "https://cloudnative-pg.io/documentation/current/",
		Detect: Detect{
			Groups:    []string{"postgresql.cnpg.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "cloudnative-pg"}}},
		},
		Resources: kinds("postgresql.cnpg.io", "clusters", "Clusters", "backups", "Backups", "scheduledbackups", "Scheduled Backups", "poolers", "Poolers",
			"databases", "Databases", "publications", "Publications", "subscriptions", "Subscriptions", "imagecatalogs", "Image Catalogs", "clusterimagecatalogs", "Cluster Image Catalogs"),
	},

	// --- Observability ---
	{
		ID: "prometheus-operator", Name: "Prometheus Operator", Category: "Observability", Icon: "metrics",
		Summary: "Runs Prometheus and Alertmanager, with their rules and scrape targets as resources.",
		Docs:    "https://prometheus-operator.dev/",
		Detect: Detect{
			Groups:    []string{"monitoring.coreos.com"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "prometheus-operator"}}, {Labels: map[string]string{"app.kubernetes.io/component": "prometheus-operator"}}},
			Services:  []ServiceMatch{{Name: "prometheus-operated"}, {Name: "alertmanager-operated"}},
		},
		Resources: kinds("monitoring.coreos.com", "prometheuses", "Prometheuses", "alertmanagers", "Alertmanagers", "prometheusrules", "Rules",
			"servicemonitors", "Service Monitors", "podmonitors", "Pod Monitors", "probes", "Probes", "scrapeconfigs", "Scrape Configs",
			"alertmanagerconfigs", "Alertmanager Configs", "prometheusagents", "Prometheus Agents", "thanosrulers", "Thanos Rulers"),
		Consoles: []Console{
			// Neither sends a frame header unless its web configuration asks for one:
			// https://github.com/prometheus/exporter-toolkit/blob/master/docs/web-configuration.md
			{ID: "prometheus", Title: "Prometheus", Service: ServiceMatch{Name: `prometheus-operated|prometheus-k8s|.+-prometheus`, Port: 9090, PortName: "web|http-web"}, Opens: opensInside, Paths: prometheusPaths},
			{ID: "alertmanager", Title: "Alertmanager", Service: ServiceMatch{Name: `alertmanager-operated|alertmanager-main|.+-alertmanager`, Port: 9093, PortName: "web|http-web"}, Opens: opensInside},
		},
	},
	{
		ID: "grafana", Name: "Grafana", Category: "Observability", Icon: "metrics",
		Summary: "Dashboards and alerts over metrics, logs and traces.",
		Docs:    "https://grafana.com/docs/grafana/latest/",
		Detect: Detect{
			Groups:    []string{"grafana.integreatly.org"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "grafana"}}},
			Services: []ServiceMatch{{Labels: map[string]string{"app.kubernetes.io/name": "grafana"}},
				{Labels: map[string]string{"app.kubernetes.io/managed-by": "grafana-operator"}, PortName: "grafana"}},
		},
		Resources: kinds("grafana.integreatly.org", "grafanas", "Grafanas", "grafanadashboards", "Dashboards", "grafanadatasources", "Data Sources", "grafanafolders", "Folders",
			"grafanaalertrulegroups", "Alert Rule Groups", "grafanacontactpoints", "Contact Points", "grafananotificationpolicies", "Notification Policies", "grafanamutetimings", "Mute Timings"),
		Consoles: []Console{{ID: "grafana", Title: "Grafana", Opens: opensInside,
			// https://github.com/grafana-community/helm-charts/blob/main/charts/grafana/values.yaml (port name "service"; "http-web" in kube-prometheus-stack)
			Service: ServiceMatch{Labels: map[string]string{"app.kubernetes.io/name": "grafana"}, PortName: "service|http-web|http"},
			// The operator's, which has no label of its own but the operator's: https://github.com/grafana/grafana-operator/tree/master/controllers
			// (resources/resources.go and labels.go, config/operator_constants.go)
			Also: []ServiceMatch{{Labels: map[string]string{"app.kubernetes.io/managed-by": "grafana-operator"}, PortName: "grafana"}},
			// The variables and the Secret: …/charts/grafana/templates/_pod.tpl. The form is react-hook-form with the
			// fields user and password (public/app/core/components/Login/LoginForm.tsx), and the picture with the text
			// "User avatar" is drawn for a signed-in user only (…/AppChrome/TopBar/ProfileButton.tsx, 10.4 to 13.4).
			Login: &consolelogin.Login{
				UserEnv: []string{"GF_SECURITY_ADMIN_USER"}, PassEnv: []string{"GF_SECURITY_ADMIN_PASSWORD"}, User: "admin",
				Secrets: []consolelogin.SecretLogin{{Name: "{service}", UserKey: "admin-user", PassKey: "admin-password"}},
				Form: forwards.LoginForm{User: `input[name="user"]`, Password: `input[name="password"]`, Submit: `button[type="submit"]`, SignedIn: `img[alt="User avatar"]`,
					Failed: `[data-testid="data-testid Alert error"]`, Script: true},
			},
			Note: "When Grafana signs in through another service, use Open in browser."}},
	},
	{
		ID: "loki", Name: "Loki", Category: "Observability", Icon: "metrics",
		Summary: "Log store queried by labels, read through Grafana.",
		Docs:    "https://grafana.com/docs/loki/latest/",
		Detect: Detect{
			Groups:    []string{"loki.grafana.com"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "loki"}}},
			Services:  []ServiceMatch{{Labels: map[string]string{"app.kubernetes.io/name": "loki"}}},
		},
		Resources: kinds("loki.grafana.com", "lokistacks", "Loki Stacks", "alertingrules", "Alerting Rules", "recordingrules", "Recording Rules", "rulerconfigs", "Ruler Configs"),
	},
	{
		ID: "tempo", Name: "Tempo", Category: "Observability", Icon: "metrics",
		Summary: "Trace store, read through Grafana.",
		Docs:    "https://grafana.com/docs/tempo/latest/",
		Detect: Detect{
			Groups:    []string{"tempo.grafana.com"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "tempo"}}},
			Services:  []ServiceMatch{{Labels: map[string]string{"app.kubernetes.io/name": "tempo"}}},
		},
		Resources: kinds("tempo.grafana.com", "tempostacks", "Tempo Stacks", "tempomonolithics", "Monolithic Tempos"),
	},
	{
		ID: "alloy", Name: "Grafana Alloy", Category: "Observability", Icon: "metrics",
		Summary: "Agent that collects logs, metrics and traces from the nodes.",
		Docs:    "https://grafana.com/docs/alloy/latest/",
		Detect: Detect{
			Groups:    []string{"collectors.grafana.com"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "alloy"}}},
			Services:  []ServiceMatch{{Labels: map[string]string{"app.kubernetes.io/name": "alloy"}}},
		},
		Resources: kinds("collectors.grafana.com", "alloys", "Alloys"),
		// https://github.com/grafana/alloy/blob/main/operations/helm/charts/alloy/templates/service.yaml
		Consoles: []Console{{ID: "ui", Title: "Alloy UI", Service: ServiceMatch{Labels: map[string]string{"app.kubernetes.io/name": "alloy"}, Port: 12345}, Opens: opensInBrowser}},
	},
	{
		ID: "opentelemetry", Name: "OpenTelemetry Operator", Category: "Observability", Icon: "metrics",
		Summary: "Runs OpenTelemetry Collectors and adds instrumentation to workloads.",
		Docs:    "https://opentelemetry.io/docs/platforms/kubernetes/operator/",
		Detect: Detect{
			Groups:    []string{"opentelemetry.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "opentelemetry-operator"}}, {Labels: map[string]string{"app.kubernetes.io/part-of": "opentelemetry"}}},
		},
		Resources: kinds("opentelemetry.io", "opentelemetrycollectors", "Collectors", "instrumentations", "Instrumentations", "targetallocators", "Target Allocators",
			"opampbridges", "OpAMP Bridges", "clusterobservabilities", "Cluster Observability"),
	},
	{
		ID: "jaeger", Name: "Jaeger", Category: "Observability", Icon: "metrics",
		Summary: "Trace store with a search page of its own.",
		Docs:    "https://www.jaegertracing.io/docs/",
		Detect: Detect{
			Groups:    []string{"jaegertracing.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "jaeger"}}, {Labels: map[string]string{"app.kubernetes.io/part-of": "jaeger"}}},
		},
		Resources: kinds("jaegertracing.io", "jaegers", "Jaegers"),
		// https://github.com/jaegertracing/jaeger-operator/blob/main/pkg/service/query.go
		Consoles: []Console{{ID: "ui", Title: "Jaeger UI", Service: ServiceMatch{Port: 16686, PortName: "http-query"}, Opens: opensInBrowser}},
	},
	{
		ID: "opencost", Name: "OpenCost", Category: "Observability", Icon: "cost",
		Summary: "Shows what each namespace and workload costs.",
		Docs:    "https://opencost.io/docs/",
		Detect: Detect{
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "opencost"}}, {Labels: map[string]string{"app.kubernetes.io/name": "cost-analyzer"}}},
			Services:  []ServiceMatch{{Labels: map[string]string{"app.kubernetes.io/name": "opencost"}}, {Labels: map[string]string{"app.kubernetes.io/name": "cost-analyzer"}}},
		},
		Consoles: []Console{
			// https://github.com/opencost/opencost-helm-chart/blob/main/charts/opencost/templates/service.yaml
			{ID: "ui", Title: "OpenCost UI", Service: ServiceMatch{Labels: map[string]string{"app.kubernetes.io/name": "opencost"}, PortName: "http-ui"}, Opens: opensInBrowser},
			// https://github.com/kubecost/kubecost/tree/v2.8/cost-analyzer
			{ID: "kubecost", Title: "Kubecost", Service: ServiceMatch{Labels: map[string]string{"app.kubernetes.io/name": "cost-analyzer"}, PortName: "tcp-frontend"}, Opens: opensInBrowser},
		},
	},
	{
		ID: "eck", Name: "Elastic Cloud on Kubernetes", Category: "Observability", Icon: "search",
		Summary: "Runs Elasticsearch, Kibana, Beats, Elastic Agent and Logstash.",
		Docs:    "https://www.elastic.co/docs/deploy-manage/deploy/cloud-on-k8s",
		Detect: Detect{
			Groups:    []string{"elasticsearch.k8s.elastic.co", "kibana.k8s.elastic.co"},
			Workloads: []WorkloadMatch{{Name: "elastic-operator"}},
		},
		Resources: allKinds(
			kinds("elasticsearch.k8s.elastic.co", "elasticsearches", "Elasticsearch"),
			kinds("kibana.k8s.elastic.co", "kibanas", "Kibana"),
			kinds("agent.k8s.elastic.co", "agents", "Agents"),
			kinds("beat.k8s.elastic.co", "beats", "Beats"),
			kinds("logstash.k8s.elastic.co", "logstashes", "Logstash"),
			kinds("apm.k8s.elastic.co", "apmservers", "APM Servers"),
			kinds("maps.k8s.elastic.co", "elasticmapsservers", "Maps Servers"),
			kinds("stackconfigpolicy.k8s.elastic.co", "stackconfigpolicies", "Stack Config Policies"),
		),
		// https://www.elastic.co/docs/deploy-manage/deploy/cloud-on-k8s/kibana-instance-quickstart (Service <name>-kb-http, 5601, https)
		Consoles: []Console{{ID: "kibana", Title: "Kibana", Service: ServiceMatch{Name: ".+-kb-http", Port: 5601}, Opens: opensInBrowser}},
	},

	// --- Networking and mesh ---
	{
		ID: "istio", Name: "Istio", Category: "Networking and mesh", Icon: "network",
		Summary: "Service mesh with mutual TLS, routing and policy; Kiali draws its traffic.",
		Docs:    "https://istio.io/latest/docs/",
		Detect: Detect{
			Groups:    []string{"networking.istio.io", "security.istio.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app": "istiod"}}, {Labels: map[string]string{"app.kubernetes.io/name": "kiali"}}},
			Services:  []ServiceMatch{{Name: "istiod|istiod-.+"}, {Labels: map[string]string{"app.kubernetes.io/name": "kiali"}}},
		},
		Resources: allKinds(
			kinds("networking.istio.io", "virtualservices", "Virtual Services", "destinationrules", "Destination Rules", "gateways", "Gateways", "serviceentries", "Service Entries",
				"sidecars", "Sidecars", "envoyfilters", "Envoy Filters", "workloadentries", "Workload Entries", "workloadgroups", "Workload Groups"),
			kinds("security.istio.io", "peerauthentications", "Peer Authentications", "authorizationpolicies", "Authorization Policies", "requestauthentications", "Request Authentications"),
			kinds("telemetry.istio.io", "telemetries", "Telemetries"),
			kinds("extensions.istio.io", "wasmplugins", "Wasm Plugins"),
			kinds("kiali.io", "kialis", "Kialis"),
		),
		// https://github.com/kiali/helm-charts/blob/master/kiali-server/templates/service.yaml; "/" leads to its web root (kiali/routing/router.go)
		Consoles: []Console{{ID: "kiali", Title: "Kiali", Service: ServiceMatch{Labels: map[string]string{"app.kubernetes.io/name": "kiali"}, Port: 20001}, Opens: opensInBrowser,
			Note: "Kiali asks for the token of a ServiceAccount unless it was set up to let everyone in."}},
	},
	{
		ID: "cilium", Name: "Cilium", Category: "Networking and mesh", Icon: "network",
		Summary: "eBPF network plugin with network policies and a map of the traffic, Hubble.",
		Docs:    "https://docs.cilium.io/",
		Detect: Detect{
			Groups:    []string{"cilium.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/part-of": "cilium"}}},
		},
		Resources: kinds("cilium.io", "ciliumnetworkpolicies", "Network Policies", "ciliumclusterwidenetworkpolicies", "Cluster-wide Network Policies", "ciliumendpoints", "Endpoints",
			"ciliumnodes", "Nodes", "ciliumidentities", "Identities", "ciliumloadbalancerippools", "Load Balancer IP Pools", "ciliuml2announcementpolicies", "L2 Announcement Policies",
			"ciliumbgpclusterconfigs", "BGP Cluster Configs", "ciliumegressgatewaypolicies", "Egress Gateway Policies"),
		// https://github.com/cilium/cilium/blob/main/install/kubernetes/cilium/templates/hubble-ui/service.yaml
		Consoles: []Console{{ID: "hubble", Title: "Hubble UI", Service: ServiceMatch{Name: "hubble-ui", PortName: "http"}, Opens: opensInBrowser}},
	},
	{
		ID: "traefik", Name: "Traefik", Category: "Networking and mesh", Icon: "network",
		Summary: "Ingress and Gateway API proxy with route resources of its own.",
		Docs:    "https://doc.traefik.io/traefik/",
		Detect: Detect{
			Groups:    []string{"traefik.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "traefik"}}},
		},
		Resources: kinds("traefik.io", "ingressroutes", "Ingress Routes", "ingressroutetcps", "TCP Ingress Routes", "ingressrouteudps", "UDP Ingress Routes", "middlewares", "Middlewares",
			"middlewaretcps", "TCP Middlewares", "traefikservices", "Traefik Services", "tlsoptions", "TLS Options", "tlsstores", "TLS Stores", "serverstransports", "Servers Transports"),
		// The chart leaves this port out of the Service unless ports.traefik.expose is set; the slash at the end is needed:
		// https://github.com/traefik/traefik/blob/master/docs/content/reference/install-configuration/api-dashboard.md
		Consoles: []Console{{ID: "dashboard", Title: "Traefik Dashboard", Service: ServiceMatch{Labels: map[string]string{"app.kubernetes.io/name": "traefik"}, PortName: "traefik"}, Path: "/dashboard/", Opens: opensInBrowser}},
	},
	{
		ID: "linkerd", Name: "Linkerd", Category: "Networking and mesh", Icon: "network",
		Summary: "Lightweight service mesh with a dashboard of live traffic.",
		Docs:    "https://linkerd.io/docs/overview/",
		Detect: Detect{
			Groups:    []string{"linkerd.io", "policy.linkerd.io"},
			Workloads: []WorkloadMatch{{Name: "linkerd-destination"}},
		},
		Resources: allKinds(
			kinds("linkerd.io", "serviceprofiles", "Service Profiles"),
			kinds("policy.linkerd.io", "servers", "Servers", "serverauthorizations", "Server Authorizations", "authorizationpolicies", "Authorization Policies", "httproutes", "HTTP Routes",
				"meshtlsauthentications", "Mesh TLS Authentications", "networkauthentications", "Network Authentications"),
			kinds("workload.linkerd.io", "externalworkloads", "External Workloads"),
		),
		// https://github.com/linkerd/linkerd2/blob/main/viz/charts/linkerd-viz/templates/web.yaml
		Consoles: []Console{{ID: "viz", Title: "Linkerd dashboard", Service: ServiceMatch{Labels: map[string]string{"linkerd.io/extension": "viz", "component": "web"}, PortName: "http"}, Opens: opensInBrowser}},
	},

	// --- Security and policy ---
	{
		ID: "gatekeeper", Name: "OPA Gatekeeper", Category: "Security and policy", Icon: "security",
		Summary: "Admission policies written in Rego or CEL, with an audit of what already runs.",
		Docs:    "https://open-policy-agent.github.io/gatekeeper/website/docs/",
		Detect: Detect{
			Groups:    []string{"templates.gatekeeper.sh"},
			Workloads: []WorkloadMatch{{Name: "gatekeeper-controller-manager|gatekeeper-audit"}},
		},
		Resources: allKinds(
			kinds("templates.gatekeeper.sh", "constrainttemplates", "Constraint Templates"),
			[]Resource{{Title: "Constraints", Group: "constraints.gatekeeper.sh", AllOfGroup: true}},
			kinds("mutations.gatekeeper.sh", "assign", "Assign", "assignmetadata", "Assign Metadata", "modifyset", "Modify Set"),
			kinds("config.gatekeeper.sh", "configs", "Configs"),
		),
	},
	{
		ID: "kyverno", Name: "Kyverno", Category: "Security and policy", Icon: "security",
		Summary: "Policies written as YAML or CEL, with reports of what breaks them.",
		Docs:    "https://kyverno.io/docs/",
		Detect: Detect{ // the report kinds of wgpolicyk8s.io are shared with other scanners
			Groups:    []string{"kyverno.io", "policies.kyverno.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/part-of": "kyverno"}}},
		},
		Resources: allKinds(
			kinds("kyverno.io", "clusterpolicies", "Cluster Policies", "policies", "Policies", "policyexceptions", "Policy Exceptions", "cleanuppolicies", "Cleanup Policies"),
			kinds("policies.kyverno.io", "validatingpolicies", "Validating Policies", "mutatingpolicies", "Mutating Policies", "generatingpolicies", "Generating Policies",
				"imagevalidatingpolicies", "Image Validating Policies", "deletingpolicies", "Deleting Policies"),
			kinds("wgpolicyk8s.io", "policyreports", "Policy Reports", "clusterpolicyreports", "Cluster Policy Reports"),
		),
	},
	{
		ID: "trivy-operator", Name: "Trivy Operator", Category: "Security and policy", Icon: "security",
		Summary: "Scans workloads for vulnerabilities and bad settings and keeps the reports in the cluster.",
		Docs:    "https://aquasecurity.github.io/trivy-operator/latest/",
		Detect: Detect{
			Groups:    []string{"aquasecurity.github.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "trivy-operator"}}},
		},
		Resources: kinds("aquasecurity.github.io", "vulnerabilityreports", "Vulnerability Reports", "configauditreports", "Config Audit Reports", "exposedsecretreports", "Exposed Secret Reports",
			"rbacassessmentreports", "RBAC Assessment Reports", "infraassessmentreports", "Infra Assessment Reports", "clustercompliancereports", "Cluster Compliance Reports",
			"clusterrbacassessmentreports", "Cluster RBAC Assessment Reports", "sbomreports", "SBOM Reports"),
	},

	// --- Certificates and secrets ---
	{
		ID: "cert-manager", Name: "cert-manager", Category: "Certificates and secrets", Icon: "access",
		Summary: "Issues TLS certificates and renews them.",
		Docs:    "https://cert-manager.io/docs/",
		Detect: Detect{
			Groups:    []string{"cert-manager.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "cert-manager"}}},
		},
		Resources: allKinds(
			kinds("cert-manager.io", "certificates", "Certificates", "certificaterequests", "Certificate Requests", "issuers", "Issuers", "clusterissuers", "Cluster Issuers"),
			kinds("acme.cert-manager.io", "orders", "ACME Orders", "challenges", "ACME Challenges"),
		),
		Actions: []Action{{
			ID: "renew", Label: "Renew now", Resource: "certificates.cert-manager.io", Kind: actionCondition,
			// What `cmctl renew` writes: https://github.com/cert-manager/cmctl/blob/main/pkg/renew/renew.go
			Patch: `{"type":"Issuing","status":"True","reason":"ManuallyTriggered","message":"Certificate re-issuance manually triggered"}`,
			Done:  "Renewal requested.", Help: "Issue this certificate again now, before it is due.",
		}},
	},
	{
		ID: "external-secrets", Name: "External Secrets", Category: "Certificates and secrets", Icon: "access",
		Summary: "Copies secrets from cloud secret stores into Kubernetes Secrets.",
		Docs:    "https://external-secrets.io/latest/",
		Detect: Detect{
			Groups:    []string{"external-secrets.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "external-secrets"}}},
		},
		Resources: kinds("external-secrets.io", "externalsecrets", "External Secrets", "secretstores", "Secret Stores", "clustersecretstores", "Cluster Secret Stores",
			"clusterexternalsecrets", "Cluster External Secrets", "pushsecrets", "Push Secrets", "clusterpushsecrets", "Cluster Push Secrets"),
		Actions: []Action{
			// https://github.com/external-secrets/external-secrets/blob/main/docs/introduction/faq.md
			{ID: "sync", Label: "Sync now", Resource: "externalsecrets.external-secrets.io", Kind: actionMerge,
				Patch: `{"metadata":{"annotations":{"force-sync":"{epoch}"}}}`,
				Done:  "Sync requested.", Help: "Read the secret from its store again now."},
			{ID: "sync-cluster", Label: "Sync now", Resource: "clusterexternalsecrets.external-secrets.io", Kind: actionMerge,
				Patch: `{"metadata":{"annotations":{"external-secrets.io/force-sync":"{epoch}"}}}`,
				Done:  "Sync requested.", Help: "Read the secret from its store again now, in every namespace it goes to."},
		},
	},
	{
		ID: "sealed-secrets", Name: "Sealed Secrets", Category: "Certificates and secrets", Icon: "access",
		Summary: "Encrypted secrets that can be kept in Git.",
		Docs:    "https://github.com/bitnami/sealed-secrets",
		Detect: Detect{
			Resources: []string{"sealedsecrets.bitnami.com"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "sealed-secrets"}}, {Name: "sealed-secrets-controller"}},
		},
		Resources: kinds("bitnami.com", "sealedsecrets", "Sealed Secrets"),
	},
	{
		ID: "vault", Name: "HashiCorp Vault", Category: "Certificates and secrets", Icon: "access",
		Summary: "Central secret store, with the kinds of the operator that copies its secrets.",
		Docs:    "https://developer.hashicorp.com/vault/docs/deploy/kubernetes",
		Detect: Detect{
			Groups:    []string{"secrets.hashicorp.com"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "vault"}}},
			Services:  []ServiceMatch{{Labels: map[string]string{"app.kubernetes.io/name": "vault"}}},
		},
		Resources: kinds("secrets.hashicorp.com", "vaultstaticsecrets", "Static Secrets", "vaultdynamicsecrets", "Dynamic Secrets", "vaultpkisecrets", "PKI Secrets",
			"vaultauths", "Auths", "vaultconnections", "Connections"),
		// https://github.com/hashicorp/vault-helm/blob/main/templates/ui-service.yaml and server-service.yaml
		Consoles: []Console{{ID: "ui", Title: "Vault UI", Service: ServiceMatch{Name: `(.+-)?vault(-ui)?`, PortName: "https?"}, Path: "/ui/", Opens: opensInBrowser,
			Note: "Vault keeps no login in the cluster: sign in with a token or another method you set up."}},
	},

	// --- Autoscaling and scheduling ---
	{
		ID: "keda", Name: "KEDA", Category: "Autoscaling and scheduling", Icon: "capacity",
		Summary: "Scales workloads on queue length and other events, down to zero.",
		Docs:    "https://keda.sh/docs/latest/",
		Detect: Detect{
			Groups:    []string{"keda.sh"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/part-of": "keda-operator"}}, {Name: "keda-operator"}},
		},
		Resources: kinds("keda.sh", "scaledobjects", "Scaled Objects", "scaledjobs", "Scaled Jobs", "triggerauthentications", "Trigger Authentications", "clustertriggerauthentications", "Cluster Trigger Authentications"),
		Actions:   kedaActions,
	},
	{
		ID: "karpenter", Name: "Karpenter", Category: "Autoscaling and scheduling", Icon: "nodes",
		Summary: "Adds and removes nodes to fit the pods that wait.",
		Docs:    "https://karpenter.sh/docs/",
		Detect: Detect{
			Groups:    []string{"karpenter.sh"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "karpenter"}}},
		},
		Resources: allKinds(
			kinds("karpenter.sh", "nodepools", "Node Pools", "nodeclaims", "Node Claims", "nodeoverlays", "Node Overlays"),
			kinds("karpenter.k8s.aws", "ec2nodeclasses", "EC2 Node Classes"),
		),
	},

	// --- Identity ---
	{
		ID: "keycloak", Name: "Keycloak", Category: "Identity", Icon: "team",
		Summary: "Single sign-on server, run by its operator.",
		Docs:    "https://www.keycloak.org/guides#operator",
		Detect: Detect{
			Groups:    []string{"k8s.keycloak.org"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app": "keycloak"}}, {Labels: map[string]string{"app.kubernetes.io/name": "keycloak"}}, {Labels: map[string]string{"app.kubernetes.io/name": "keycloak-operator"}}},
		},
		Resources: kinds("k8s.keycloak.org", "keycloaks", "Keycloaks", "keycloakrealmimports", "Realm Imports"),
		// Labels, port names and the Secret of the first admin: https://github.com/keycloak/keycloak/tree/main/operator/src/main/java/org/keycloak/operator/controllers
		Consoles: []Console{{ID: "admin", Title: "Admin console", Service: ServiceMatch{Labels: map[string]string{"app": "keycloak", "app.kubernetes.io/managed-by": "keycloak-operator"}, PortName: "https?"}, Path: "/admin/", Opens: opensInBrowser,
			Login: &consolelogin.Login{Secrets: []consolelogin.SecretLogin{{Name: "{instance}-initial-admin", UserKey: "username", PassKey: "password"}}},
			Note:  "Keycloak sends the browser to the host name it was set up with, which may not lead here."}},
	},

	// --- Backup ---
	{
		ID: "velero", Name: "Velero", Category: "Backup", Icon: "timeline",
		Summary: "Backs up and restores resources and volumes.",
		Docs:    "https://velero.io/docs/latest/",
		Detect: Detect{
			Groups:    []string{"velero.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "velero"}}, {Name: "velero"}},
		},
		Resources: kinds("velero.io", "backups", "Backups", "schedules", "Schedules", "restores", "Restores", "backupstoragelocations", "Backup Storage Locations",
			"volumesnapshotlocations", "Volume Snapshot Locations", "backuprepositories", "Backup Repositories", "podvolumebackups", "Pod Volume Backups",
			"datauploads", "Data Uploads", "datadownloads", "Data Downloads"),
	},

	// --- Developer platform ---
	{
		ID: "argo-workflows", Name: "Argo Workflows", Category: "Developer platform", Icon: "argo",
		Summary: "Runs jobs of many steps, each step a pod.",
		Docs:    "https://argo-workflows.readthedocs.io/",
		Detect: Detect{
			Resources: []string{"workflows.argoproj.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/part-of": "argo-workflows"}}},
		},
		Resources: kinds("argoproj.io", "workflows", "Workflows", "cronworkflows", "Cron Workflows", "workflowtemplates", "Workflow Templates", "clusterworkflowtemplates", "Cluster Workflow Templates"),
		// https://github.com/argoproj/argo-helm/blob/main/charts/argo-workflows/templates/server/server-service.yaml (https unless it runs with --secure=false)
		Consoles: []Console{{ID: "server", Title: "Argo Workflows UI", Service: ServiceMatch{Name: `argo-server|(.+-)?argo-workflows-server`, Port: 2746}, Opens: opensInBrowser,
			Note: "The page asks for a Kubernetes token unless the server was set up to use its own."}},
	},
	{
		ID: "knative", Name: "Knative Serving", Category: "Developer platform", Icon: "workloads",
		Summary: "Runs HTTP services that scale with their traffic, down to zero.",
		Docs:    "https://knative.dev/docs/serving/",
		Detect: Detect{
			Groups:    []string{"serving.knative.dev"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "knative-serving"}}},
		},
		Resources: kinds("serving.knative.dev", "services", "Services", "revisions", "Revisions", "routes", "Routes", "configurations", "Configurations", "domainmappings", "Domain Mappings"),
	},
	{
		ID: "crossplane", Name: "Crossplane", Category: "Developer platform", Icon: "cloud",
		Summary: "Manages cloud resources through the Kubernetes API.",
		Docs:    "https://docs.crossplane.io/latest/",
		Detect: Detect{
			Groups:    []string{"pkg.crossplane.io", "apiextensions.crossplane.io"},
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app": "crossplane"}}},
		},
		Resources: allKinds(
			kinds("pkg.crossplane.io", "providers", "Providers", "configurations", "Configurations", "functions", "Functions"),
			kinds("apiextensions.crossplane.io", "compositeresourcedefinitions", "Composite Resource Definitions", "compositions", "Compositions"),
			kinds("ops.crossplane.io", "operations", "Operations"),
		),
	},
	{
		ID: "harbor", Name: "Harbor", Category: "Developer platform", Icon: "storage",
		Summary: "Registry for images and charts, with scanning and access control.",
		Docs:    "https://goharbor.io/docs/",
		Detect: Detect{
			Workloads: []WorkloadMatch{{Labels: map[string]string{"app.kubernetes.io/name": "harbor"}}, {Labels: map[string]string{"app": "harbor"}}},
			Services:  []ServiceMatch{{Labels: map[string]string{"app.kubernetes.io/name": "harbor"}}},
		},
		// The Service in front of nginx, which splits the paths between portal and core, and the Secret:
		// https://github.com/goharbor/harbor-helm/tree/main/templates (nginx/service.yaml, core/core-secret.yaml)
		Consoles: []Console{{ID: "portal", Title: "Harbor portal", Service: ServiceMatch{Labels: map[string]string{"app.kubernetes.io/name": "harbor"}, Name: "harbor", PortName: "https?"}, Opens: opensInBrowser,
			Login: &consolelogin.Login{Secrets: []consolelogin.SecretLogin{
				{Name: "{instance}-core", User: "admin", PassKey: "HARBOR_ADMIN_PASSWORD"},
				{Name: "{instance}-harbor-core", User: "admin", PassKey: "HARBOR_ADMIN_PASSWORD"},
			}}}},
	},
}

// prometheusPaths are Prometheus' pages, their files and the query API: the routes of web/web.go and
// web/api/v1/api.go in versions 2.55 and 3. Left out are /-/quit and /-/reload, the admin API, remote
// write and /debug. The console is not ReadOnly: the query editor completes labels with POST to
// /api/v1/labels and /api/v1/series (codemirror-promql, client/prometheus.ts), and with GET alone it
// would stop suggesting them.
var prometheusPaths = []string{
	"/$", "/query$", "/graph$", "/alerts$", "/rules$", "/targets$", "/service-discovery$", "/alertmanager-discovery$",
	"/status$", "/tsdb-status$", "/flags$", "/config$", "/agent$", "/starting$",
	"/assets/", "/static/", "/favicon.ico$", "/favicon.svg$", "/manifest.json$", "/consoles/",
	"/api/v1/query$", "/api/v1/query_range$", "/api/v1/query_exemplars$", "/api/v1/format_query$", "/api/v1/parse_query$",
	"/api/v1/labels$", "/api/v1/label/", "/api/v1/series$", "/api/v1/metadata$", "/api/v1/search/",
	"/api/v1/scrape_pools", "/api/v1/targets", "/api/v1/alertmanagers$", "/api/v1/rules$", "/api/v1/alerts$",
	"/api/v1/status/", "/api/v1/features$", "/api/v1/notifications",
}

// fluxKinds are the kinds `flux reconcile`, `flux suspend` and `flux resume` take
// (https://fluxcd.io/flux/cmd/flux_reconcile/, https://fluxcd.io/flux/cmd/flux_suspend/).
var fluxKinds = []string{
	"kustomizations.kustomize.toolkit.fluxcd.io", "helmreleases.helm.toolkit.fluxcd.io",
	"gitrepositories.source.toolkit.fluxcd.io", "ocirepositories.source.toolkit.fluxcd.io", "helmrepositories.source.toolkit.fluxcd.io",
	"helmcharts.source.toolkit.fluxcd.io", "buckets.source.toolkit.fluxcd.io",
	"imagerepositories.image.toolkit.fluxcd.io", "imageupdateautomations.image.toolkit.fluxcd.io", "receivers.notification.toolkit.fluxcd.io",
}

var fluxActions = append(append(
	// https://github.com/fluxcd/pkg/blob/main/apis/meta/annotations.go
	patchActions(Action{ID: "reconcile", Label: "Reconcile now", When: "!spec.suspend=true",
		Patch: `{"metadata":{"annotations":{"reconcile.fluxcd.io/requestedAt":"{now}"}}}`,
		Done:  "Reconciliation requested.", Help: "Compare with the source and apply it now, without waiting for the interval."}, fluxKinds...),
	patchActions(Action{ID: "suspend", Label: "Suspend", When: "!spec.suspend=true", Patch: `{"spec":{"suspend":true}}`,
		Done: "Suspended.", Help: "Flux leaves this object alone until it is resumed."}, fluxKinds...)...),
	patchActions(Action{ID: "resume", Label: "Resume", When: "spec.suspend=true", Patch: `{"spec":{"suspend":false}}`,
		Done: "Resumed.", Help: "Flux looks after this object again."}, fluxKinds...)...)

// https://keda.sh/docs/latest/concepts/scaling-deployments/#pause-autoscaling and
// https://keda.sh/docs/latest/reference/scaledjob-spec/ for jobs.
var kedaActions = append(
	patchActions(Action{ID: "pause", Label: "Pause", When: "!metadata.annotations[autoscaling.keda.sh/paused]=true",
		Patch: `{"metadata":{"annotations":{"autoscaling.keda.sh/paused":"true"}}}`,
		Done:  "Paused.", Help: "Stop scaling and stay at the current size."}, "scaledobjects.keda.sh", "scaledjobs.keda.sh"),
	patchActions(Action{ID: "resume", Label: "Resume", When: "metadata.annotations[autoscaling.keda.sh/paused]=true",
		Patch: `{"metadata":{"annotations":{"autoscaling.keda.sh/paused":null,"autoscaling.keda.sh/paused-replicas":null}}}`,
		Done:  "Resumed.", Help: "Scale on its triggers again."}, "scaledobjects.keda.sh", "scaledjobs.keda.sh")...)
