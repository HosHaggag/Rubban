// Command benchproxy compares two ways of reaching one cluster's API server: the way Rubban does it
// today (a `kubectl proxy` per context on loopback) and a direct HTTPS connection that runs the
// kubeconfig's exec credential plugin itself. It only reads (lists, gets, a watch) and never writes.
//
//	go run ./cmd/benchproxy -context <kubeconfig context> [-n 30]
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type kubeconfig struct {
	Contexts []struct {
		Name    string `yaml:"name"`
		Context struct {
			Cluster string `yaml:"cluster"`
			User    string `yaml:"user"`
		} `yaml:"context"`
	} `yaml:"contexts"`
	Clusters []struct {
		Name    string `yaml:"name"`
		Cluster struct {
			Server   string `yaml:"server"`
			CAData   string `yaml:"certificate-authority-data"`
			CAFile   string `yaml:"certificate-authority"`
			Insecure bool   `yaml:"insecure-skip-tls-verify"`
		} `yaml:"cluster"`
	} `yaml:"clusters"`
	Users []struct {
		Name string `yaml:"name"`
		User struct {
			Token string `yaml:"token"`
			Exec  *struct {
				APIVersion string   `yaml:"apiVersion"`
				Command    string   `yaml:"command"`
				Args       []string `yaml:"args"`
				Env        []struct {
					Name  string `yaml:"name"`
					Value string `yaml:"value"`
				} `yaml:"env"`
			} `yaml:"exec"`
		} `yaml:"user"`
	} `yaml:"users"`
}

type execCredential struct {
	Status struct {
		Token               string `json:"token"`
		ExpirationTimestamp string `json:"expirationTimestamp"`
	} `json:"status"`
}

func kubeconfigPaths() []string {
	if v := os.Getenv("KUBECONFIG"); v != "" {
		return filepath.SplitList(v)
	}
	home, _ := os.UserHomeDir()
	return []string{filepath.Join(home, ".kube", "config")}
}

func loadContext(name string) (server string, ca []byte, insecure bool, token string, err error) {
	for _, p := range kubeconfigPaths() {
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			continue
		}
		var cfg kubeconfig
		if yerr := yaml.Unmarshal(data, &cfg); yerr != nil {
			return "", nil, false, "", fmt.Errorf("%s: %w", p, yerr)
		}
		for _, c := range cfg.Contexts {
			if c.Name != name {
				continue
			}
			for _, cl := range cfg.Clusters {
				if cl.Name == c.Context.Cluster {
					server = cl.Cluster.Server
					insecure = cl.Cluster.Insecure
					if cl.Cluster.CAData != "" {
						ca, err = base64.StdEncoding.DecodeString(cl.Cluster.CAData)
						if err != nil {
							return "", nil, false, "", err
						}
					} else if cl.Cluster.CAFile != "" {
						ca, err = os.ReadFile(cl.Cluster.CAFile)
						if err != nil {
							return "", nil, false, "", err
						}
					}
				}
			}
			for _, u := range cfg.Users {
				if u.Name != c.Context.User {
					continue
				}
				if u.User.Token != "" {
					token = u.User.Token
					break
				}
				if u.User.Exec == nil {
					return "", nil, false, "", fmt.Errorf("user %s has no token and no exec plugin", u.Name)
				}
				start := time.Now()
				cmd := exec.Command(u.User.Exec.Command, u.User.Exec.Args...)
				cmd.Env = os.Environ()
				for _, e := range u.User.Exec.Env {
					cmd.Env = append(cmd.Env, e.Name+"="+e.Value)
				}
				var out bytes.Buffer
				cmd.Stdout = &out
				cmd.Stderr = os.Stderr
				if err = cmd.Run(); err != nil {
					return "", nil, false, "", fmt.Errorf("exec plugin %s: %w", u.User.Exec.Command, err)
				}
				var cred execCredential
				if err = json.Unmarshal(out.Bytes(), &cred); err != nil {
					return "", nil, false, "", err
				}
				fmt.Printf("exec plugin %s: %s (token expires %s)\n", u.User.Exec.Command, time.Since(start).Round(time.Millisecond), cred.Status.ExpirationTimestamp)
				token = cred.Status.Token
			}
			if server == "" {
				return "", nil, false, "", fmt.Errorf("cluster %s not found", c.Context.Cluster)
			}
			return server, ca, insecure, token, nil
		}
	}
	return "", nil, false, "", fmt.Errorf("context %q not found in %v", name, kubeconfigPaths())
}

var readyRE = regexp.MustCompile(`Starting to serve on 127\.0\.0\.1:(\d+)`)

type proxy struct {
	cmd     *exec.Cmd
	baseURL string
	startup time.Duration
}

// startProxy launches `kubectl proxy` with the same arguments Rubban uses.
func startProxy(kubeContext string) (*proxy, error) {
	tok := make([]byte, 16)
	_, _ = rand.Read(tok)
	prefix := "/rubban-" + hex.EncodeToString(tok)
	cmd := exec.Command("kubectl", "--context="+kubeContext, "proxy", "--address=127.0.0.1", "--port=0", "--api-prefix="+prefix+"/", `--accept-hosts=^127\.0\.0\.1$`)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		if m := readyRE.FindStringSubmatch(sc.Text()); m != nil {
			return &proxy{cmd: cmd, baseURL: "http://127.0.0.1:" + m[1] + prefix, startup: time.Since(start)}, nil
		}
	}
	return nil, fmt.Errorf("kubectl proxy ended before announcing its port")
}

func rssKB(pid int) int {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				n, _ := strconv.Atoi(f[1])
				return n
			}
		}
	}
	return 0
}

func pct(ds []time.Duration, p float64) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	i := int(float64(len(s)-1) * p)
	return s[i]
}

func fmtMs(d time.Duration) string { return fmt.Sprintf("%6.1f ms", float64(d.Microseconds())/1000) }

// timeGET performs one GET and returns the total time, the body size and the status.
func timeGET(client *http.Client, url string, headers map[string]string) (time.Duration, int, int, error) {
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, 0, 0, err
	}
	n, _ := io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return time.Since(start), int(n), resp.StatusCode, nil
}

// watchTTFB opens a watch and measures the time until the response headers and until the first
// byte of the first event arrive.
func watchTTFB(client *http.Client, url string, headers map[string]string) (time.Duration, time.Duration, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var headersAt time.Time
	trace := &httptrace.ClientTrace{GotFirstResponseByte: func() { headersAt = time.Now() }}
	req, _ := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, url, nil)
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	buf := make([]byte, 1)
	if _, err := io.ReadFull(resp.Body, buf); err != nil {
		return 0, 0, err
	}
	return headersAt.Sub(start), time.Since(start), nil
}

func run(label string, client *http.Client, base string, headers map[string]string, n int) {
	paths := []string{"/api/v1/pods?limit=500", "/api/v1/namespaces"}
	fmt.Printf("\n== %s ==\n", label)
	for _, p := range paths {
		var ds []time.Duration
		var size, status int
		first, _, _, err := timeGET(client, base+p, headers) // includes connection set-up
		if err != nil {
			fmt.Printf("  %s: %v\n", p, err)
			return
		}
		for i := 0; i < n; i++ {
			d, sz, st, err := timeGET(client, base+p, headers)
			if err != nil {
				fmt.Printf("  %s: %v\n", p, err)
				return
			}
			ds = append(ds, d)
			size, status = sz, st
		}
		fmt.Printf("  GET %-28s status=%d body=%7d B  first=%s  p50=%s  p95=%s  min=%s  (n=%d)\n", p, status, size, fmtMs(first), fmtMs(pct(ds, 0.50)), fmtMs(pct(ds, 0.95)), fmtMs(pct(ds, 0)), n)
	}
	var hdrs, firsts []time.Duration
	for i := 0; i < 5; i++ {
		h, f, err := watchTTFB(client, base+"/api/v1/namespaces?watch=1&timeoutSeconds=15", headers)
		if err != nil {
			fmt.Printf("  watch: %v\n", err)
			return
		}
		hdrs, firsts = append(hdrs, h), append(firsts, f)
	}
	fmt.Printf("  WATCH namespaces (5 runs)        headers p50=%s  first event byte p50=%s  max=%s\n", fmtMs(pct(hdrs, 0.5)), fmtMs(pct(firsts, 0.5)), fmtMs(pct(firsts, 1)))
}

func main() {
	kubeContext := flag.String("context", "", "kubeconfig context")
	n := flag.Int("n", 30, "requests per path")
	http2 := flag.Bool("http2", true, "direct path: negotiate HTTP/2 (false = HTTP/1.1 over TLS)")
	directFirst := flag.Bool("direct-first", false, "measure the direct path before the proxy")
	flag.Parse()
	if *kubeContext == "" {
		fmt.Fprintln(os.Stderr, "-context is required")
		os.Exit(2)
	}

	viaProxy := func() {
		px, err := startProxy(*kubeContext)
		if err != nil {
			fmt.Fprintln(os.Stderr, "proxy:", err)
			os.Exit(1)
		}
		defer func() { _ = px.cmd.Process.Kill() }()
		fmt.Printf("\nkubectl proxy ready in %s, RSS after start %d MB\n", px.startup.Round(time.Millisecond), rssKB(px.cmd.Process.Pid)/1024)
		client := &http.Client{Transport: &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 16, IdleConnTimeout: 90 * time.Second, DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext}}
		run("via kubectl proxy (Rubban today)", client, px.baseURL, nil, *n)
		fmt.Printf("  kubectl proxy RSS after requests %d MB\n", rssKB(px.cmd.Process.Pid)/1024)
	}
	direct := func() {
		server, ca, insecure, token, err := loadContext(*kubeContext)
		if err != nil {
			fmt.Fprintln(os.Stderr, "direct:", err)
			os.Exit(1)
		}
		tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecure} // #nosec G402 -- mirrors the kubeconfig's own setting
		if len(ca) > 0 {
			pool := x509.NewCertPool()
			pool.AppendCertsFromPEM(ca)
			tlsCfg.RootCAs = pool
		}
		tr := &http.Transport{TLSClientConfig: tlsCfg, ForceAttemptHTTP2: *http2, MaxIdleConnsPerHost: 16, IdleConnTimeout: 90 * time.Second, DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext}
		proto := "HTTP/2"
		if !*http2 {
			tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{} // disables HTTP/2 negotiation
			proto = "HTTP/1.1"
		}
		client := &http.Client{Transport: tr}
		run("direct HTTPS to "+server+" (exec plugin token, "+proto+")", client, strings.TrimRight(server, "/"), map[string]string{"Authorization": "Bearer " + token}, *n)
	}
	if *directFirst {
		direct()
		viaProxy()
	} else {
		viaProxy()
		direct()
	}
}
