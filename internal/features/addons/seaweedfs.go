package addons

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/features/consolelogin"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
	"github.com/HosHaggag/rubban/internal/validate"
)

// The SeaweedFS page: GET /api/addons/seaweedfs answers each installation's components and addresses,
// from its workloads and Services, and its health, from the metrics pages of its master and volume
// server pods. Those are read through the API server's pod proxy (get on pods/proxy), so nothing has to
// be forwarded and SeaweedFS' own security settings, which close its status pages, do not matter.

const (
	seaweedVolumePods  = 20 // volume servers read at most, the first by name
	seaweedParallel    = 6
	seaweedMetricsPort = 9327 // the chart's; a container port called metrics says otherwise
)

// seaweedPodTimeout bounds one metrics page (a variable for the tests).
var seaweedPodTimeout = 5 * time.Second

type seaweedReader interface {
	server.Cluster
	server.TextReader
}

type seaweedInstance struct {
	Namespace  string             `json:"namespace"`
	Name       string             `json:"name"`
	Version    string             `json:"version"`
	Components []seaweedComponent `json:"components"`
	Endpoints  []seaweedEndpoint  `json:"endpoints"`
	Health     *seaweedHealth     `json:"health"` // nil when no pod could be read; Notes says why
	Notes      []string           `json:"notes"`

	masters, volumes []kobj.Obj // the pods
	services         []kobj.Obj
}

type seaweedComponent struct {
	Component string `json:"component"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Ready     int    `json:"ready"`
	Desired   int    `json:"desired"`
}

type seaweedEndpoint struct {
	What    string `json:"what"`
	Address string `json:"address"`
}

// seaweedHealth is what the pods say. What is not known is nil: the leader when a master could not be
// read and no other one leads, the counts without the leader's page.
type seaweedHealth struct {
	Leader          *string         `json:"leader"` // the master pod that leads, "" when none does
	GrowthFrozen    bool            `json:"growthFrozen"`
	UnderReplicated *int            `json:"underReplicated"`
	Writable        *int            `json:"writable"`
	Crowded         *int            `json:"crowded"`
	VolumeServers   []seaweedVolume `json:"volumeServers"`
	Notes           []string        `json:"notes"`
}

type seaweedVolume struct {
	Pod           string `json:"pod"`
	Volumes       int    `json:"volumes"`
	MaxVolumes    int    `json:"maxVolumes"`
	ReadOnly      int    `json:"readOnly"`
	DiskBytes     int64  `json:"diskBytes"`
	DiskUsedBytes int64  `json:"diskUsedBytes"`
	DiskErrors    int    `json:"diskErrors"`
	Quarantined   int    `json:"quarantined"`
}

// seaweedParts is the order the components are listed in; a group of volume servers ("volume-fast")
// goes with them.
var seaweedParts = []string{"master", "volume", "filer", "s3", "admin", "worker"}

func seaweedPart(component string) int {
	for i, part := range seaweedParts {
		if component == part || strings.HasPrefix(component, part+"-") {
			return i
		}
	}
	return len(seaweedParts)
}

const allInOne = "all-in-one" // one pod that is everything (component seaweedfs-all-in-one)

func routeSeaweed(b seaweedReader, q *server.Request) (any, error) {
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, err
	}
	namespace, err := validate.Namespace(q.Q("namespace"), true)
	if err != nil {
		return nil, err
	}
	if namespace == "" {
		namespace = "*"
	}
	instances, err := seaweedInstances(q.Ctx, b, kubeContext, namespace)
	if err != nil {
		return nil, err
	}
	if instances == nil {
		instances = []*seaweedInstance{} // [] in the answer, not null
	}
	return kobj.Obj{"instances": instances}, nil
}

// seaweedInstances finds the installations and reads the health of each.
func seaweedInstances(ctx context.Context, b seaweedReader, kubeContext, namespace string) ([]*seaweedInstance, error) {
	instances, err := findSeaweed(ctx, b, kubeContext, namespace, "seaweedfs")
	if err != nil {
		return nil, err
	}
	if len(instances) == 0 {
		// A chart with another name (nameOverride) still calls its ports swfs-…, as the catalog knows.
		services, err := b.ListObjects(ctx, kubeContext, "services", namespace, server.ListOptions{})
		if err != nil {
			return nil, err
		}
		byPort := addonByID("seaweedfs").Detect.Services[0]
		names := map[string]bool{}
		for _, item := range kobj.ListOf(services["items"]) {
			service := kobj.ObjOf(item)
			name := labelsOf(kobj.ObjOf(service["metadata"]))["app.kubernetes.io/name"]
			if _, ok := byPort.matches(service); !ok || name == "" || names[name] {
				continue
			}
			names[name] = true
			more, err := findSeaweed(ctx, b, kubeContext, namespace, name)
			if err != nil {
				return nil, err
			}
			instances = append(instances, more...)
		}
	}
	slices.SortFunc(instances, func(a, b *seaweedInstance) int {
		return slices.Compare([]string{a.Namespace, a.Name}, []string{b.Namespace, b.Name})
	})
	limit := make(chan struct{}, seaweedParallel)
	var wg sync.WaitGroup
	for _, i := range instances {
		wg.Add(1)
		go func() {
			defer wg.Done()
			i.readHealth(ctx, b, kubeContext, limit)
		}()
	}
	wg.Wait()
	return instances, nil
}

// findSeaweed lists the workloads, Services and pods with one app.kubernetes.io/name and sorts them by
// namespace and release. What may not be listed is a note; it fails only when nothing could be.
func findSeaweed(ctx context.Context, b server.Cluster, kubeContext, namespace, name string) ([]*seaweedInstance, error) {
	sources := []struct{ kind, resource, title string }{
		{"StatefulSet", "statefulsets.apps", "StatefulSets"}, {"Deployment", "deployments.apps", "Deployments"}, {"DaemonSet", "daemonsets.apps", "DaemonSets"},
		{"Service", "services", "Services"}, {"Pod", "pods", "Pods"},
	}
	lists := make([][]any, len(sources))
	errs := make([]error, len(sources))
	var wg sync.WaitGroup
	for i, source := range sources {
		wg.Add(1)
		go func() {
			defer wg.Done()
			list, err := b.ListObjects(ctx, kubeContext, source.resource, namespace, server.ListOptions{LabelSelector: "app.kubernetes.io/name=" + name})
			lists[i], errs[i] = kobj.ListOf(list["items"]), err
		}()
	}
	wg.Wait()
	if !slices.Contains(errs, nil) {
		return nil, errs[0]
	}
	found := map[string]*seaweedInstance{}
	var out []*seaweedInstance
	for i, source := range sources {
		for _, item := range lists[i] {
			object := kobj.ObjOf(item)
			meta := kobj.ObjOf(object["metadata"])
			labels := labelsOf(meta)
			ns, release, component := kobj.StrOf(meta["namespace"]), labels["app.kubernetes.io/instance"], labels["app.kubernetes.io/component"]
			if release == "" {
				release = name
			}
			in := found[ns+"/"+release]
			if in == nil {
				in = &seaweedInstance{Namespace: ns, Name: release, Components: []seaweedComponent{}, Notes: []string{}}
				found[ns+"/"+release] = in
				out = append(out, in)
			}
			switch source.kind {
			case "Service":
				in.services = append(in.services, object)
			case "Pod":
				one := strings.Contains(component, allInOne)
				if component == "master" || one {
					in.masters = append(in.masters, object)
				}
				if component == "volume" || strings.HasPrefix(component, "volume-") || one {
					in.volumes = append(in.volumes, object)
				}
			default:
				in.Components = append(in.Components, componentRow(source.kind, component, object))
				if in.Version == "" {
					in.Version = workload{labels: labels}.version()
				}
			}
		}
	}
	for _, in := range out {
		in.Endpoints = seaweedEndpoints(in.services)
		slices.SortFunc(in.Components, func(a, b seaweedComponent) int {
			return cmp.Or(seaweedPart(a.Component)-seaweedPart(b.Component), strings.Compare(a.Name, b.Name))
		})
		for i, source := range sources {
			if errs[i] != nil {
				in.Notes = append(in.Notes, fmt.Sprintf("%s could not be listed: %s", source.title, apierr.FirstLine(apierr.ShortError(errs[i]))))
			}
		}
	}
	return out, nil
}

func componentRow(kind, component string, object kobj.Obj) seaweedComponent {
	row := seaweedComponent{Component: component, Kind: kind, Name: kobj.StrOf(kobj.ObjOf(object["metadata"])["name"]), Desired: 1}
	status := kobj.ObjOf(object["status"])
	if kind == "DaemonSet" {
		row.Ready, _ = consolelogin.Int(status["numberReady"])
		row.Desired, _ = consolelogin.Int(status["desiredNumberScheduled"])
		return row
	}
	row.Ready, _ = consolelogin.Int(status["readyReplicas"])
	if n, ok := consolelogin.Int(kobj.ObjOf(object["spec"])["replicas"]); ok {
		row.Desired = n
	}
	return row
}

// seaweedEndpoints are the addresses programs in the cluster use: S3, the filer and the master.
func seaweedEndpoints(services []kobj.Obj) []seaweedEndpoint {
	out := []seaweedEndpoint{}
	for _, want := range []struct {
		what, scheme string
		ports        []string // the chart's name of the port, then the operator's
	}{
		{"S3", "http://", []string{"swfs-s3", "s3-http", "filer-s3"}}, {"S3 with TLS", "https://", []string{"swfs-s3-tls", "s3-https"}},
		{"Filer", "http://", []string{"swfs-filer", "filer-http"}}, {"Master", "", []string{"swfs-master", "master-http"}},
	} {
		best, address := -1, ""
		for _, service := range services {
			meta := kobj.ObjOf(service["metadata"])
			name := kobj.StrOf(meta["name"])
			// Several Services can carry one port: S3 inside the filer is on the filer's headless ones
			// too, and of those the one called …-client is for programs.
			score := 0
			if kobj.StrOf(kobj.ObjOf(service["spec"])["clusterIP"]) != "None" {
				score += 2
			}
			if strings.HasSuffix(name, "-client") {
				score++
			}
			for _, item := range kobj.ListOf(kobj.ObjOf(service["spec"])["ports"]) {
				if port := kobj.ObjOf(item); slices.Contains(want.ports, kobj.StrOf(port["name"])) && score > best {
					number, _ := consolelogin.Int(port["port"])
					best, address = score, fmt.Sprintf("%s%s.%s:%d", want.scheme, name, kobj.StrOf(meta["namespace"]), number)
				}
			}
		}
		if best >= 0 {
			out = append(out, seaweedEndpoint{want.what, address})
		}
	}
	return out
}

// --- health ----------------------------------------------------------------------------------

// seaweedPage is the metrics page of one pod, or why it was not read.
type seaweedPage struct {
	pod     string
	metrics metrics
	err     error
}

// readHealth reads the pods and adds the numbers up.
func (in *seaweedInstance) readHealth(ctx context.Context, b server.TextReader, kubeContext string, limit chan struct{}) {
	nameOf := func(pod kobj.Obj) string { return kobj.StrOf(kobj.ObjOf(pod["metadata"])["name"]) }
	byName := func(a, b kobj.Obj) int { return strings.Compare(nameOf(a), nameOf(b)) }
	slices.SortFunc(in.masters, byName)
	slices.SortFunc(in.volumes, byName)
	volumes := in.volumes[:min(len(in.volumes), seaweedVolumePods)]
	pages := map[string]*seaweedPage{} // a pod that is master and volume server is read once
	var order []*seaweedPage
	var wg sync.WaitGroup
	for _, pod := range slices.Concat(in.masters, volumes) {
		if pages[nameOf(pod)] != nil {
			continue
		}
		page := &seaweedPage{pod: nameOf(pod)}
		pages[page.pod], order = page, append(order, page)
		wg.Add(1)
		go func() {
			defer wg.Done()
			limit <- struct{}{}
			defer func() { <-limit }()
			page.metrics, page.err = readSeaweedPod(ctx, b, kubeContext, in.Namespace, pod)
		}()
	}
	wg.Wait()

	health := &seaweedHealth{VolumeServers: []seaweedVolume{}, Notes: []string{}}
	read, refusals := 0, 0
	for _, page := range order {
		switch {
		case page.err == nil:
			read++
			if v := page.metrics.label("SeaweedFS_build_info", "version"); v != "" {
				in.Version = v
			}
		case refused(page.err):
			refusals++
		default:
			health.note("%s could not be read: %s", page.pod, apierr.FirstLine(apierr.ShortError(page.err)))
		}
	}
	if refusals > 0 {
		health.note("The numbers come from the pods' metrics pages, which this sign-in may not read: it needs get on pods/proxy in namespace %s.", in.Namespace)
	}
	if len(volumes) < len(in.volumes) {
		health.note("Only the first %d of %d volume servers were read.", len(volumes), len(in.volumes))
	}
	if read == 0 {
		if len(order) == 0 {
			health.note("No master or volume server pod was found.")
		}
		in.Notes = append(in.Notes, health.Notes...)
		return
	}
	in.Health = health
	masters := make([]*seaweedPage, 0, len(in.masters))
	for _, pod := range in.masters {
		masters = append(masters, pages[nameOf(pod)])
	}
	health.addMasters(masters)
	for _, pod := range volumes {
		if page := pages[nameOf(pod)]; page.err == nil {
			health.VolumeServers = append(health.VolumeServers, volumeServer(page))
		}
	}
}

func (h *seaweedHealth) note(format string, args ...any) {
	h.Notes = append(h.Notes, fmt.Sprintf(format, args...))
}

// addMasters takes the numbers of the whole cluster from the master that leads: the others know them
// late or not at all.
func (h *seaweedHealth) addMasters(pages []*seaweedPage) {
	unread := len(pages) == 0
	for _, page := range pages {
		if page.err != nil {
			unread = true
			continue
		}
		if page.metrics.sum("SeaweedFS_master_volume_growth_frozen") > 0 {
			h.GrowthFrozen = true
		}
		if h.Leader != nil || page.metrics.sum("SeaweedFS_master_is_leader") == 0 {
			continue
		}
		h.Leader = &page.pod
		h.UnderReplicated = page.metrics.known("SeaweedFS_master_under_replicated_volumes")
		h.Writable = page.metrics.known("SeaweedFS_master_volume_layout_writable")
		h.Crowded = page.metrics.known("SeaweedFS_master_volume_layout_crowded")
	}
	if h.Leader == nil && !unread {
		h.Leader = new(string)
	}
}

func volumeServer(page *seaweedPage) seaweedVolume {
	m := page.metrics
	return seaweedVolume{
		Pod:           page.pod,
		Volumes:       m.count("SeaweedFS_volumeServer_volumes", "type", "volume"),
		MaxVolumes:    m.count("SeaweedFS_volumeServer_max_volumes"),
		ReadOnly:      m.count("SeaweedFS_volumeServer_read_only_volumes", "type", "IsReadOnly"),
		DiskBytes:     int64(m.count("SeaweedFS_volumeServer_resource", "type", "all")),
		DiskUsedBytes: int64(m.count("SeaweedFS_volumeServer_resource", "type", "used")),
		DiskErrors:    m.count("SeaweedFS_volumeServer_disk_error_status"),
		Quarantined:   m.count("SeaweedFS_volumeServer_io_quarantine"),
	}
}

func readSeaweedPod(ctx context.Context, b server.TextReader, kubeContext, namespace string, pod kobj.Obj) (metrics, error) {
	if phase := kobj.StrOf(kobj.ObjOf(pod["status"])["phase"]); phase != "Running" {
		return nil, fmt.Errorf("the pod is %s", phase)
	}
	path := fmt.Sprintf("/api/v1/namespaces/%s/pods/%s:%d/proxy/metrics", url.PathEscape(namespace), url.PathEscape(kobj.StrOf(kobj.ObjOf(pod["metadata"])["name"])), metricsPort(pod))
	ctx, cancel := context.WithTimeout(ctx, seaweedPodTimeout)
	defer cancel()
	text, err := b.RawText(ctx, kubeContext, path, server.RawOptions{TimeoutMs: int(seaweedPodTimeout / time.Millisecond)})
	if err != nil && (ctx.Err() != nil || apierr.StatusOf(err) == 504) {
		return nil, fmt.Errorf("no answer in %d s", int(seaweedPodTimeout.Seconds()))
	}
	return parseMetrics(text, "SeaweedFS_"), err
}

// metricsPort is the container port called metrics (…-metrics when the operator made the pod).
func metricsPort(pod kobj.Obj) int {
	for _, c := range kobj.ListOf(kobj.ObjOf(pod["spec"])["containers"]) {
		for _, p := range kobj.ListOf(kobj.ObjOf(c)["ports"]) {
			port := kobj.ObjOf(p)
			if name := kobj.StrOf(port["name"]); name == "metrics" || strings.HasSuffix(name, "-metrics") {
				if n, ok := consolelogin.Int(port["containerPort"]); ok {
					return n
				}
			}
		}
	}
	return seaweedMetricsPort
}

// --- the Prometheus text format ----------------------------------------------------------------

// metrics are the samples of a page by metric name.
type metrics map[string][]sample

type sample struct {
	labels map[string]string
	value  float64
}

// sum adds the samples up whose label has the value, or all of them.
func (m metrics) sum(name string, label ...string) float64 {
	total := 0.0
	for _, s := range m[name] {
		if (len(label) < 2 || s.labels[label[0]] == label[1]) && !math.IsNaN(s.value) && !math.IsInf(s.value, 0) {
			total += s.value
		}
	}
	return total
}

func (m metrics) count(name string, label ...string) int {
	return int(math.Round(m.sum(name, label...)))
}

// known is count, or nil when the page has no such metric.
func (m metrics) known(name string) *int {
	if m[name] == nil {
		return nil
	}
	n := m.count(name)
	return &n
}

func (m metrics) label(name, label string) string {
	for _, s := range m[name] {
		if v := s.labels[label]; v != "" {
			return v
		}
	}
	return ""
}

// parseMetrics reads the samples whose name starts with prefix. A line it cannot read is passed over.
func parseMetrics(text, prefix string) metrics {
	out := metrics{}
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, prefix) { // comments and other programs' metrics
			continue
		}
		end := strings.IndexAny(line, "{ \t")
		if end < 0 {
			continue
		}
		name, rest := line[:end], line[end:]
		s := sample{labels: map[string]string{}}
		if rest[0] == '{' {
			var ok bool
			if rest, ok = s.readLabels(rest[1:]); !ok {
				continue
			}
		}
		fields := strings.Fields(rest) // the value, then perhaps a timestamp
		if len(fields) == 0 {
			continue
		}
		value, err := strconv.ParseFloat(fields[0], 64)
		if err != nil {
			continue
		}
		s.value = value
		out[name] = append(out[name], s)
	}
	return out
}

// readLabels reads name="value" pairs up to the closing brace and returns what follows it.
func (s *sample) readLabels(rest string) (string, bool) {
	for {
		rest = strings.TrimLeft(rest, " \t,")
		if strings.HasPrefix(rest, "}") {
			return rest[1:], true
		}
		name, after, ok := strings.Cut(rest, `="`)
		if !ok {
			return "", false
		}
		var value strings.Builder
		i := 0
		for ; i < len(after) && after[i] != '"'; i++ {
			if after[i] == '\\' && i+1 < len(after) {
				i++
				if after[i] == 'n' {
					value.WriteByte('\n')
					continue
				}
			}
			value.WriteByte(after[i])
		}
		if i == len(after) {
			return "", false
		}
		s.labels[strings.TrimSpace(name)] = value.String()
		rest = after[i+1:]
	}
}
