package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/textutil"
	"github.com/HosHaggag/rubban/internal/validate"
	"gopkg.in/yaml.v3"
)

func init() {
	RegisterRoutes(func(b *Backend, q *Request) (any, int, bool, error) {
		var (
			v   any
			err error
		)
		switch {
		case q.Method == "POST" && q.Route == "/api/node":
			v, err = b.routeNode(q)
		case q.Method == "POST" && q.Route == "/api/evict":
			v, err = b.routeEvict(q)
		case q.Method == "POST" && q.Route == "/api/cronjob":
			v, err = b.routeCronJob(q)
		case q.Method == "POST" && q.Route == "/api/rollout-undo":
			v, err = b.routeRolloutUndo(q)
		case q.Method == "POST" && q.Route == "/api/patch":
			v, err = b.routePatch(q)
		case q.Method == "POST" && q.Route == "/api/patch/preview":
			v, err = b.routePatchPreview(q)
		case q.Method == "POST" && (q.Route == "/api/default-class" || q.Route == "/api/ingressclass-default"):
			v, err = b.routeDefaultClass(q)
		case q.Method == "GET" && q.Route == "/api/secret-data":
			v, err = b.routeSecretData(q)
		case q.Method == "POST" && q.Route == "/api/serviceaccount-kubeconfig":
			v, err = b.routeServiceAccountKubeconfig(q)
		default:
			return nil, 0, false, nil
		}
		return v, 200, true, err
	})
}

var multiDotRE = regexp.MustCompile(`\.+`)

func (b *Backend) kubeOutput(ctx context.Context, args []string, opts RunOptions) (any, error) {
	res, err := b.Kube(ctx, args, opts)
	if err != nil {
		return nil, err
	}
	return kobj.Obj{"output": TrimOutput(res)}, nil
}

func (b *Backend) routeNode(q *Request) (any, error) {
	body := q.Body
	kubeContext, err := validate.Text(body["context"], "context")
	if err != nil {
		return nil, err
	}
	name, err := validate.Name(body["name"], "node")
	if err != nil {
		return nil, err
	}
	ctxArgs, _ := validate.ContextArgs(kubeContext)
	action, _ := body["action"].(string)
	var args []string
	var opts RunOptions
	switch action {
	case "cordon", "uncordon":
		args = append(ctxArgs, action, name)
	case "drain":
		timeout, err := validate.Integer(body["timeoutSeconds"], "drain timeout", 10, 3600, validate.Fallback(300))
		if err != nil {
			return nil, err
		}
		args = append(ctxArgs, "drain", name,
			fmt.Sprintf("--timeout=%ds", timeout),
			fmt.Sprintf("--ignore-daemonsets=%t", body["ignoreDaemonsets"] != false),
			fmt.Sprintf("--delete-emptydir-data=%t", body["deleteEmptyDirData"] != false),
			fmt.Sprintf("--force=%t", body["force"] == true))
		if grace, present := body["gracePeriodSeconds"]; present && grace != "" {
			n, err := validate.Integer(grace, "grace period", -1, 3600, nil)
			if err != nil {
				return nil, err
			}
			args = append(args, fmt.Sprintf("--grace-period=%d", n))
		}
		opts.Timeout = time.Duration(timeout+30) * time.Second
	default:
		return nil, apierr.Bad("Node actions are cordon, uncordon and drain")
	}
	return b.kubeOutput(q.Ctx, args, opts)
}

func (b *Backend) routeEvict(q *Request) (any, error) {
	body := q.Body
	kubeContext, err := validate.Text(body["context"], "context")
	if err != nil {
		return nil, err
	}
	namespace, err := validate.Namespace(body["namespace"], false)
	if err != nil {
		return nil, err
	}
	name, err := validate.Name(body["name"], "pod")
	if err != nil {
		return nil, err
	}
	if !liveReady(b) {
		return nil, apierr.New("Eviction needs the live cluster connection", 503)
	}
	eviction := kobj.Obj{"apiVersion": "policy/v1", "kind": "Eviction", "metadata": kobj.Obj{"name": name, "namespace": namespace}}
	apiPath := "/api/v1/namespaces/" + pathEscape(namespace) + "/pods/" + pathEscape(name) + "/eviction"
	raw, status, err := liveSend(b, q.Ctx, kubeContext, "POST", apiPath, eviction, RawOptions{})
	if err := liveFailure(raw, status, err); err != nil {
		return nil, err
	}
	return kobj.Obj{"output": "pod/" + name + " evicted"}, nil
}

func (b *Backend) routeCronJob(q *Request) (any, error) {
	body := q.Body
	kubeContext, err := validate.Text(body["context"], "context")
	if err != nil {
		return nil, err
	}
	namespace, err := validate.Namespace(body["namespace"], false)
	if err != nil {
		return nil, err
	}
	name, err := validate.Name(body["name"], "CronJob")
	if err != nil {
		return nil, err
	}
	ctxArgs, _ := validate.ContextArgs(kubeContext)
	nsArgs, _ := validate.NamespaceArgs(namespace, false)
	args := append(append([]string{}, ctxArgs...), nsArgs...)
	switch body["action"] {
	case "trigger":
		suffix := make([]byte, 3)
		_, _ = rand.Read(suffix)
		job := multiDotRE.ReplaceAllString(name[:min(len(name), 44)]+"-manual-"+hex.EncodeToString(suffix), "-")
		args = append(args, "create", "job", job, "--from=cronjob/"+name)
	case "suspend", "resume":
		patch := textutil.CompactJSON(kobj.Obj{"spec": kobj.Obj{"suspend": body["action"] == "suspend"}})
		args = append(args, "patch", "cronjob", name, "--type=merge", "--patch="+patch)
	default:
		return nil, apierr.Bad("CronJob actions are trigger, suspend and resume")
	}
	return b.kubeOutput(q.Ctx, args, RunOptions{})
}

func (b *Backend) routeRolloutUndo(q *Request) (any, error) {
	body := q.Body
	kubeContext, err := validate.Text(body["context"], "context")
	if err != nil {
		return nil, err
	}
	namespace, err := validate.Namespace(body["namespace"], false)
	if err != nil {
		return nil, err
	}
	resource, err := validate.Resource(body["resource"])
	if err != nil {
		return nil, err
	}
	if !restartRE.MatchString(resource) {
		return nil, apierr.Bad("Rollback supports Deployments, DaemonSets and StatefulSets")
	}
	name, err := validate.Name(body["name"], "name")
	if err != nil {
		return nil, err
	}
	revision, err := validate.Integer(body["revision"], "revision", 1, 1e9, nil)
	if err != nil {
		return nil, err
	}
	ctxArgs, _ := validate.ContextArgs(kubeContext)
	nsArgs, _ := validate.NamespaceArgs(namespace, false)
	args := append(append(append([]string{}, ctxArgs...), nsArgs...), "rollout", "undo", resource+"/"+name, fmt.Sprintf("--to-revision=%d", revision))
	return b.kubeOutput(q.Ctx, args, RunOptions{})
}

// patchRequest is a validated patch of one object: kubectl's flags for the cluster and namespace, the
// object, and the arguments that carry the change.
type patchRequest struct {
	where, object, change []string
	hash                  string // binds a review to exactly this patch of this object
}

func readPatch(body map[string]any) (patchRequest, error) {
	kubeContext, err := validate.Text(body["context"], "context")
	if err != nil {
		return patchRequest{}, err
	}
	namespace, err := validate.Namespace(body["namespace"], false)
	if err != nil {
		return patchRequest{}, err
	}
	resource, err := validate.Resource(body["resource"])
	if err != nil {
		return patchRequest{}, err
	}
	name, err := validate.Name(body["name"], "name")
	if err != nil {
		return patchRequest{}, err
	}
	patchType := "merge"
	if t, _ := body["type"].(string); t == "merge" || t == "strategic" || t == "json" {
		patchType = t
	}
	switch body["patch"].(type) {
	case map[string]any, []any:
	default:
		return patchRequest{}, apierr.Bad("Patch must be a JSON object or array")
	}
	patch := textutil.CompactJSON(body["patch"])
	if len(patch) > 1024*1024 {
		return patchRequest{}, apierr.New("Patch is too large", 413)
	}
	ctxArgs, _ := validate.ContextArgs(kubeContext)
	nsArgs, _ := validate.NamespaceArgs(namespace, false)
	return patchRequest{
		where:  append(append([]string{}, ctxArgs...), nsArgs...),
		object: []string{resource, name},
		change: []string{"--type=" + patchType, "--patch=" + patch},
		hash:   manifestHash(kubeContext, namespace, strings.Join([]string{resource, name, patchType, patch}, "\x00")),
	}, nil
}

// args is the kubectl command line of verb on the object.
func (p patchRequest) args(verb string, rest ...string) []string {
	return slices.Concat(p.where, []string{verb}, p.object, rest)
}

func (b *Backend) routePatch(q *Request) (any, error) {
	patch, err := readPatch(q.Body)
	if err != nil {
		return nil, err
	}
	args := patch.args("patch", patch.change...)
	// A patch that was reviewed (/api/patch/preview) names its review, and only that patch is applied.
	if hash, reviewed := q.Body["previewHash"].(string); reviewed {
		if hash != patch.hash {
			return nil, apierr.New("The change is not the one that was reviewed", 409)
		}
		args = append(args, fieldManager)
	}
	return b.kubeOutput(q.Ctx, args, RunOptions{})
}

const betaDefaultClass = "storageclass.beta.kubernetes.io/is-default-class"

// routeDefaultClass marks one IngressClass or StorageClass as the cluster default and clears the flag
// on the others.
func (b *Backend) routeDefaultClass(q *Request) (any, error) {
	body := q.Body
	kubeContext, err := validate.Text(body["context"], "context")
	if err != nil {
		return nil, err
	}
	kind, _ := body["kind"].(string)
	if q.Route == "/api/ingressclass-default" {
		kind = "ingressclasses"
	}
	if kind != "ingressclasses" && kind != "storageclasses" {
		return nil, apierr.Bad("Default class applies to ingressclasses or storageclasses")
	}
	label := "StorageClass"
	if kind == "ingressclasses" {
		label = "IngressClass"
	}
	name, err := validate.Name(body["name"], label)
	if err != nil {
		return nil, err
	}
	classes, err := b.ListObjects(q.Ctx, kubeContext, kind, "*", ListOptions{})
	if err != nil {
		return nil, err
	}
	var items []kobj.Obj
	selected := -1
	for _, it := range kobj.ListOf(classes["items"]) {
		item := kobj.ObjOf(it)
		if item == nil {
			continue
		}
		if selected < 0 && kobj.StrOf(kobj.ObjOf(item["metadata"])["name"]) == name {
			selected = len(items)
		}
		items = append(items, item)
	}
	if selected < 0 {
		return nil, apierr.New(name+" was not found", 404)
	}
	key := "ingressclass.kubernetes.io/is-default-class"
	if kind == "storageclasses" {
		key = "storageclass.kubernetes.io/is-default-class"
	}
	ctxArgs, _ := validate.ContextArgs(kubeContext)
	var outputs []string
	// Set the new default first. If that write is forbidden or fails, keep the existing default.
	// Kubernetes allows multiple defaults while the remaining annotations are cleared.
	ordered := []kobj.Obj{items[selected]}
	for i, item := range items {
		if i != selected {
			ordered = append(ordered, item)
		}
	}
	for _, item := range ordered {
		itemName := kobj.StrOf(kobj.ObjOf(item["metadata"])["name"])
		annotations := kobj.ObjOf(kobj.ObjOf(item["metadata"])["annotations"])
		current := annotations[key] == "true" || (kind == "storageclasses" && annotations[betaDefaultClass] == "true")
		wanted := itemName == name
		if current == wanted {
			continue
		}
		args := append(append([]string{}, ctxArgs...), "annotate", kind, itemName, fmt.Sprintf("%s=%t", key, wanted), "--overwrite")
		if !wanted && textutil.Truthy(annotations[betaDefaultClass]) {
			args = append(args, betaDefaultClass+"-")
		}
		res, err := b.Kube(q.Ctx, args, RunOptions{})
		if err != nil {
			return nil, err
		}
		outputs = append(outputs, strings.TrimSpace(res.Stdout))
	}
	if len(outputs) == 0 {
		return kobj.Obj{"output": name + " is already the default"}, nil
	}
	return kobj.Obj{"output": strings.Join(outputs, "\n")}, nil
}

// routeSecretData is the explicit, per-request reveal of one Secret's data (lists and watches never
// carry values).
func (b *Backend) routeSecretData(q *Request) (any, error) {
	kubeContext, err := validate.Text(q.Q("context"), "context")
	if err != nil {
		return nil, err
	}
	namespace, err := validate.Namespace(q.Q("namespace"), false)
	if err != nil {
		return nil, err
	}
	name, err := validate.Name(q.Q("name"), "secret")
	if err != nil {
		return nil, err
	}
	raw, err := b.RawGet(q.Ctx, kubeContext, "/api/v1/namespaces/"+pathEscape(namespace)+"/secrets/"+pathEscape(name), RawOptions{})
	if err != nil {
		return nil, err
	}
	secret := kobj.ObjOf(raw)
	secretType := kobj.StrOf(secret["type"])
	if secretType == "" {
		secretType = "Opaque"
	}
	data := kobj.ObjOf(secret["data"])
	if data == nil {
		data = kobj.Obj{}
	}
	return kobj.Obj{"type": secretType, "data": data, "resourceVersion": kobj.StrOf(kobj.ObjOf(secret["metadata"])["resourceVersion"])}, nil
}

type kubeconfigCluster struct {
	Server                string `yaml:"server"`
	CertificateAuthority  string `yaml:"certificate-authority-data,omitempty"`
	InsecureSkipTLSVerify bool   `yaml:"insecure-skip-tls-verify,omitempty"`
	TLSServerName         string `yaml:"tls-server-name,omitempty"`
}

type kubeconfigClusterEntry struct {
	Name    string            `yaml:"name"`
	Cluster kubeconfigCluster `yaml:"cluster"`
}

type kubeconfigUserEntry struct {
	Name string `yaml:"name"`
	User struct {
		Token string `yaml:"token"`
	} `yaml:"user"`
}

type kubeconfigContextEntry struct {
	Name    string `yaml:"name"`
	Context struct {
		Cluster   string `yaml:"cluster"`
		User      string `yaml:"user"`
		Namespace string `yaml:"namespace"`
	} `yaml:"context"`
}

type kubeconfigDoc struct {
	APIVersion     string                   `yaml:"apiVersion"`
	Kind           string                   `yaml:"kind"`
	Preferences    map[string]any           `yaml:"preferences"`
	Clusters       []kubeconfigClusterEntry `yaml:"clusters"`
	Users          []kubeconfigUserEntry    `yaml:"users"`
	Contexts       []kubeconfigContextEntry `yaml:"contexts"`
	CurrentContext string                   `yaml:"current-context"`
}

func (b *Backend) routeServiceAccountKubeconfig(q *Request) (any, error) {
	body := q.Body
	kubeContext, err := validate.Text(body["context"], "context")
	if err != nil {
		return nil, err
	}
	namespace, err := validate.Namespace(body["namespace"], false)
	if err != nil {
		return nil, err
	}
	name, err := validate.Name(body["name"], "service account")
	if err != nil {
		return nil, err
	}
	hours, err := validate.Integer(body["hours"], "token lifetime (hours)", 1, 8760, validate.Fallback(24))
	if err != nil {
		return nil, err
	}
	ctxArgs, _ := validate.ContextArgs(kubeContext)
	nsArgs, _ := validate.NamespaceArgs(namespace, false)
	r := Settle(
		func() (Result, error) {
			args := append(append(append([]string{}, ctxArgs...), nsArgs...), "create", "token", name, fmt.Sprintf("--duration=%dh", hours))
			return b.Kube(q.Ctx, args, RunOptions{})
		},
		func() (Result, error) {
			return b.Kube(q.Ctx, []string{"config", "view", "--raw", "--minify", "--flatten", "--context=" + kubeContext, "--output=json"}, RunOptions{})
		},
	)
	for _, s := range r {
		if s.Err != nil {
			return nil, s.Err
		}
	}
	config, err := parseObject(r[1].Res, "kubectl")
	if err != nil {
		return nil, err
	}
	clusters := kobj.ListOf(config["clusters"])
	var entry, spec kobj.Obj
	if len(clusters) > 0 {
		entry = kobj.ObjOf(clusters[0])
		spec = kobj.ObjOf(entry["cluster"])
	}
	server := kobj.StrOf(spec["server"])
	if server == "" {
		return nil, apierr.New("Could not read the cluster endpoint for this context", 502)
	}
	clusterName := kobj.StrOf(entry["name"])
	cluster := kubeconfigCluster{Server: server, CertificateAuthority: kobj.StrOf(spec["certificate-authority-data"]), TLSServerName: kobj.StrOf(spec["tls-server-name"])}
	cluster.InsecureSkipTLSVerify = textutil.Truthy(spec["insecure-skip-tls-verify"])
	user := name + "@" + namespace
	contextName := user + "-" + clusterName
	doc := kubeconfigDoc{APIVersion: "v1", Kind: "Config", Preferences: map[string]any{}, CurrentContext: contextName}
	doc.Clusters = []kubeconfigClusterEntry{{Name: clusterName, Cluster: cluster}}
	var u kubeconfigUserEntry
	u.Name, u.User.Token = user, strings.TrimSpace(r[0].Res.Stdout)
	doc.Users = []kubeconfigUserEntry{u}
	var c kubeconfigContextEntry
	c.Name, c.Context.Cluster, c.Context.User, c.Context.Namespace = contextName, clusterName, user, namespace
	doc.Contexts = []kubeconfigContextEntry{c}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	_ = enc.Close()
	return kobj.Obj{"kubeconfig": out.String(), "expiresInHours": hours}, nil
}
