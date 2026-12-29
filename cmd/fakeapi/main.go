// fakeapi is a stand-alone fake Kubernetes API server for load tests: it serves N realistic pods
// and a watch stream with configurable churn, so Rubban (or the live layer's benchmarks) can be
// pointed at thousands of pods without a cluster. By default it also serves the rest of a small
// cluster around them (nodes, Deployments, Services, events, metrics; see livetest.SeedCluster), so
// every view has something to show, and pod logs, exec, attach and port-forward (kubectl exec and
// kubectl port-forward work against it); -pods-only serves the pods alone. See docs/perf.md.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/HosHaggag/rubban/internal/live/livetest"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:18080", "address to listen on")
	pods := flag.Int("pods", 2000, "number of pods to serve")
	namespaces := flag.Int("namespaces", 20, "namespaces the pods are spread over")
	churn := flag.Int("churn", 50, "pod modifications per second delivered to watches (0 = none)")
	kubeconfig := flag.String("kubeconfig", "", "write a kubeconfig with a context 'fakeapi' pointing at this server")
	incidents := flag.Bool("incidents", false, "also serve the incidents namespace: one workload for every failure Rubban explains (a demo cluster)")
	ctxName := flag.String("context", "fakeapi", "name of the context (and its cluster and user) in the kubeconfig; two servers with different names can share one KUBECONFIG list")
	variant := flag.String("variant", "", "\"staging\": the drift a staging twin has against a server seeded the same way (image tags, replicas, a missing app, a ConfigMap)")
	gitops := flag.Bool("gitops", false, "also serve Helm releases (platform namespace), Argo CD with Applications (argocd namespace) and a chart repository at /_fakeapi/charts/")
	useTLS := flag.Bool("tls", false, "serve HTTPS with a self-signed certificate (the kubeconfig skips verification), so client-go runs exec credential plugins as against a real cluster")
	token := flag.String("token", "", "answer 401 Unauthorized to every request without this bearer token (the kubeconfig carries it), to try expired or wrong credentials")
	podsOnly := flag.Bool("pods-only", false, "serve only the pods (and empty ConfigMaps, Secrets, events, namespaces, Deployments)")
	prometheus := flag.Bool("prometheus", false, "also serve a Prometheus (Service monitoring/prometheus-operated) through the service proxy: query and query_range answers for the Metrics tabs and Rightsizing's history")
	promHistory := flag.Duration("prometheus-history", 0, "how far back the fake Prometheus's data reaches (default 9 days; e.g. 72h to see Rightsizing with less history than its window)")
	pageDelay := flag.Duration("page-delay", 0, "extra time every list page after the first takes, like a loaded API server (e.g. 150ms)")
	addons := flag.Bool("addons", false, "also serve what Rubban's add-ons are found by: RabbitMQ (as with -consoles), SeaweedFS, cert-manager, the Prometheus Operator, Grafana, Loki and Alloy, with stand-ins for their consoles")
	consoles := flag.Bool("consoles", false, "also serve two RabbitMQ instances (namespaces mq and billing) with a stand-in for their management console behind the forwarded port")
	printIncidents := flag.Bool("print-incidents", false, "print the incidents scenario (name, kind, expected Problems title) as JSON and exit")
	printSecrets := flag.Bool("print-secret-shapes", false, "print the canaries of the incidents scenario's leaky-app (LEAKnn: where the credential sits) as JSON and exit")
	flag.Parse()
	if !regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,40}[a-z0-9])?$`).MatchString(*ctxName) {
		fmt.Fprintln(os.Stderr, "-context: lowercase letters, digits and dashes only")
		os.Exit(2)
	}
	if !regexp.MustCompile(`^[A-Za-z0-9._-]*$`).MatchString(*token) {
		fmt.Fprintln(os.Stderr, "-token: letters, digits, dots, dashes and underscores only")
		os.Exit(2)
	}
	if *printSecrets {
		out, _ := json.MarshalIndent(livetest.SecretShapes, "", "  ")
		fmt.Println(string(out))
		return
	}
	if *printIncidents {
		out, _ := json.MarshalIndent(livetest.Incidents, "", "  ")
		fmt.Println(string(out))
		return
	}

	newOn := livetest.NewOn
	if *useTLS {
		newOn = livetest.NewOnTLS
	}
	server, err := newOn(*addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	server.SetPageSize(500)
	server.SetPageDelay(*pageDelay)
	server.RequireToken(*token)
	// Keep the watch history bounded: churn would otherwise grow it by every change, all night.
	server.SetHistoryLimit(1000)
	livetest.SeedPods(server, *pods, *namespaces)
	what := "the rest of a small cluster around them"
	if *podsOnly {
		what = "nothing else"
	} else {
		livetest.SeedCluster(server, time.Now())
		switch *variant {
		case "":
		case "staging":
			livetest.ApplyStagingDrift(server)
			what += ", with staging drift"
		default:
			fmt.Fprintf(os.Stderr, "unknown -variant %q (want staging)\n", *variant)
			os.Exit(2)
		}
		if *gitops {
			livetest.SeedGitOps(server, time.Now(), *variant == "staging")
			what += fmt.Sprintf(", Helm releases in %s, Argo CD Applications in %s and a chart repository at %s", livetest.PlatformNamespace, livetest.ArgoNamespace, server.BaseURL()+livetest.ChartsPath)
		}
		if *prometheus {
			livetest.SeedPrometheus(server, time.Now(), *promHistory)
			what += fmt.Sprintf(", a Prometheus at %s/%s", livetest.MonitoringNamespace, livetest.PrometheusService)
		}
		switch {
		case *addons:
			livetest.SeedAddons(server, time.Now())
			what += fmt.Sprintf(", the add-ons %s", strings.Join(livetest.SeededAddons, ", "))
		case *consoles:
			livetest.SeedRabbitMQ(server, time.Now())
			what += ", RabbitMQ consoles in mq and billing"
		}
		if *incidents {
			livetest.SeedIncidents(server, time.Now())
			what += fmt.Sprintf(", and %d incidents in namespace %s", len(livetest.Incidents), livetest.IncidentsNamespace)
		}
	}
	fmt.Printf("fake API server: %s (%d pods in %d namespaces, %d changes/s; %s)\n", server.BaseURL(), *pods, *namespaces, *churn, what)

	if *kubeconfig != "" {
		insecure, user := "", ""
		if *useTLS {
			insecure = "\n    insecure-skip-tls-verify: true"
		}
		if *token != "" {
			user = "token: " + *token
		}
		content := fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: %[1]s
clusters:
- name: %[1]s
  cluster:
    server: %[2]s%[3]s
contexts:
- name: %[1]s
  context:
    cluster: %[1]s
    user: %[1]s
users:
- name: %[1]s
  user: {%[4]s}
`, *ctxName, server.BaseURL(), insecure, user)
		path, _ := filepath.Abs(*kubeconfig)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("kubeconfig written: %s\n", path)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	go livetest.Churn(ctx, server, "Pod", *churn)
	<-ctx.Done()
	server.Close()
}
