// fakeapi is a stand-alone fake Kubernetes API server for load tests: it serves N realistic pods
// and a watch stream with configurable churn, so Rubban (or the live layer's benchmarks) can be
// pointed at thousands of pods without a cluster. By default it also serves the rest of a small
// cluster around them (nodes, Deployments, Services, events, metrics; see livetest.SeedCluster), so
// every view has something to show; -pods-only serves the pods alone. See docs/perf.md.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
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
	podsOnly := flag.Bool("pods-only", false, "serve only the pods (and empty ConfigMaps, Secrets, events, namespaces, Deployments)")
	printIncidents := flag.Bool("print-incidents", false, "print the incidents scenario (name, kind, expected Problems title) as JSON and exit")
	flag.Parse()
	if *printIncidents {
		out, _ := json.MarshalIndent(livetest.Incidents, "", "  ")
		fmt.Println(string(out))
		return
	}

	server, err := livetest.NewOn(*addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	server.SetPageSize(500)
	// Keep the watch history bounded: churn would otherwise grow it by every change, all night.
	server.SetHistoryLimit(1000)
	livetest.SeedPods(server, *pods, *namespaces)
	what := "the rest of a small cluster around them"
	if *podsOnly {
		what = "nothing else"
	} else {
		livetest.SeedCluster(server, time.Now())
		if *incidents {
			livetest.SeedIncidents(server, time.Now())
			what += fmt.Sprintf(", and %d incidents in namespace %s", len(livetest.Incidents), livetest.IncidentsNamespace)
		}
	}
	fmt.Printf("fake API server: %s (%d pods in %d namespaces, %d changes/s; %s)\n", server.BaseURL(), *pods, *namespaces, *churn, what)

	if *kubeconfig != "" {
		content := fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: fakeapi
clusters:
- name: fakeapi
  cluster:
    server: %s
contexts:
- name: fakeapi
  context:
    cluster: fakeapi
    user: fakeapi
users:
- name: fakeapi
  user: {}
`, server.BaseURL())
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
