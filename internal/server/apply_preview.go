package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/validate"
	"github.com/HosHaggag/rubban/internal/yamlutil"
)

// Apply with a review: no YAML reaches a cluster without the user having seen the exact change and the
// admission result. POST /api/apply/preview runs `kubectl diff` and a server-side dry-run apply, and
// answers with the diff, the objects it touches, kubectl's warnings and a hash of the manifest it
// looked at; POST /api/apply refuses a manifest whose hash is not the one that was previewed.
//
// POST /api/patch/preview is the same review for a patch of one object. A manifest puts every field it
// names on the object; a patch names only what changes, so a change to two fields stays that, whatever
// else moved on the object since its last kubectl apply.

const fieldManager = "--field-manager=rubban"

// manifestHash binds the reviewed text to the cluster and namespace it was reviewed against.
func manifestHash(context, namespace, yaml string) string {
	sum := sha256.Sum256([]byte(context + "\x00" + namespace + "\x00" + yaml))
	return hex.EncodeToString(sum[:])
}

// previewObject is one object of the manifest as the dry-run reports it.
type previewObject struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	Created   bool   `json:"created"`
	Changed   bool   `json:"changed"` // the diff has a section for it
}

// warningLines are the "Warning:" lines kubectl printed (deprecations, missing annotations), once each.
func warningLines(texts ...string) []string {
	warnings := []string{}
	seen := map[string]bool{}
	for _, text := range texts {
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "Warning:") && !seen[line] {
				seen[line] = true
				warnings = append(warnings, line)
			}
		}
	}
	return warnings
}

// diffHeaderRE matches the header kubectl diff prints per object: the file name is
// <group>.<version>.<Kind>.<namespace>.<name> (no namespace for cluster-scoped objects).
var diffHeaderRE = regexp.MustCompile(`^diff .* (\S+)$`)
var hunkNewRE = regexp.MustCompile(`^@@ -0,0 \+`)

// createdFiles reports, per diff file name, whether the object is new: its left side is empty.
func createdFiles(diff string) map[string]bool {
	created := map[string]bool{}
	current := ""
	for _, line := range strings.Split(diff, "\n") {
		if m := diffHeaderRE.FindStringSubmatch(line); m != nil {
			current = m[1]
			if i := strings.LastIndexAny(current, `/\`); i >= 0 {
				current = current[i+1:]
			}
			if _, ok := created[current]; !ok {
				created[current] = false
			}
		} else if current != "" && hunkNewRE.MatchString(line) {
			created[current] = true
		}
	}
	return created
}

// previewObjects lists the objects of a dry-run answer (one object, or a List of them) and marks the
// ones the diff shows as new.
func previewObjects(doc kobj.Obj, diff string) []previewObject {
	items := []kobj.Obj{doc}
	if kobj.StrOf(doc["kind"]) == "List" {
		items = nil
		for _, it := range kobj.ListOf(doc["items"]) {
			if m := kobj.ObjOf(it); m != nil {
				items = append(items, m)
			}
		}
	}
	files := createdFiles(diff)
	objects := []previewObject{}
	for _, item := range items {
		meta := kobj.ObjOf(item["metadata"])
		o := previewObject{Kind: kobj.StrOf(item["kind"]), Namespace: kobj.StrOf(meta["namespace"]), Name: kobj.StrOf(meta["name"])}
		suffix := "." + o.Kind + "." + o.Name
		if o.Namespace != "" {
			suffix = "." + o.Kind + "." + o.Namespace + "." + o.Name
		}
		for file, isNew := range files {
			if strings.HasSuffix(file, suffix) || file == suffix[1:] {
				o.Created, o.Changed = isNew, true
			}
		}
		objects = append(objects, o)
	}
	return objects
}

// inlineFailure turns a failed kubectl run into text for the review panel. Failures that are not about
// the manifest (credentials, a missing kubectl, a cancelled request) stay real errors.
func inlineFailure(err error) (string, bool) {
	var re *RunError
	if !errors.As(err, &re) || re.Code == "credentials" {
		return "", false
	}
	text := strings.TrimSpace(re.Result.Stderr)
	if text == "" {
		text = strings.TrimSpace(re.Result.Stdout)
	}
	if text == "" {
		text = re.Msg
	}
	var kept []string
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "Warning:") {
			kept = append(kept, line)
		}
	}
	text = strings.TrimSpace(strings.Join(kept, "\n"))
	if m := namespaceMismatchRE.FindStringSubmatch(text); m != nil {
		text = fmt.Sprintf("The manifest is for namespace %s, but this applies to namespace %s. Change metadata.namespace to %s or remove it, or pick %s in the namespace menu and create it from there.", m[1], m[2], m[2], m[1])
	}
	return text, true
}

// namespaceMismatchRE is kubectl's refusal of a manifest for another namespace; its advice is a
// --namespace flag, which cannot be passed in Rubban.
var namespaceMismatchRE = regexp.MustCompile(`the namespace from the provided object "([^"]+)" does not match the namespace "([^"]+)"`)

func (b *Backend) routeApplyPreview(q *Request) (any, int, error) {
	input, err := validate.YAML(q.Body["yaml"])
	if err != nil {
		return nil, 0, err
	}
	ctxArgs, err := validate.ContextArgs(q.Body["context"])
	if err != nil {
		return nil, 0, err
	}
	nsArgs, err := validate.NamespaceArgs(q.Body["namespace"], false)
	if err != nil {
		return nil, 0, err
	}
	base := append(append([]string{}, ctxArgs...), nsArgs...)
	answer := kobj.Obj{"diff": "", "changed": false, "objects": []previewObject{}, "warnings": []string{}, "error": ""}

	diffRes, err := b.Kube(q.Ctx, append(append([]string{}, base...), "diff", fieldManager, "--filename=-"), RunOptions{Input: input, AllowExit: []int{0, 1}})
	if err != nil {
		text, inline := inlineFailure(err)
		if !inline {
			return nil, 0, err
		}
		answer["error"] = text
		var re *RunError
		errors.As(err, &re)
		answer["warnings"] = warningLines(re.Result.Stderr)
		return answer, 200, nil
	}
	answer["diff"], answer["changed"] = diffRes.Stdout, diffRes.Code == 1

	dryRes, err := b.Kube(q.Ctx, append(append([]string{}, base...), "apply", "--dry-run=server", fieldManager, "--output=json", "--filename=-"), RunOptions{Input: input})
	if err != nil {
		text, inline := inlineFailure(err)
		if !inline {
			return nil, 0, err
		}
		answer["error"] = text
		var re *RunError
		errors.As(err, &re)
		answer["warnings"] = warningLines(diffRes.Stderr, re.Result.Stderr)
		return answer, 200, nil
	}
	doc, err := parseObject(dryRes, "kubectl")
	if err != nil {
		answer["error"] = err.Error()
		return answer, 200, nil
	}
	answer["objects"] = previewObjects(doc, diffRes.Stdout)
	answer["warnings"] = warningLines(diffRes.Stderr, dryRes.Stderr)
	answer["previewHash"] = manifestHash(q.Body["context"].(string), nsOf(q), input)
	return answer, 200, nil
}

// reviewText is an object as a review compares it: YAML, without a Secret's values and without what the
// cluster itself changes, also between the two reads of a review: the status, the version counters and
// managedFields.
func reviewText(doc kobj.Obj) (string, error) {
	if kobj.StrOf(doc["kind"]) == "Secret" {
		doc = kobj.RedactSecret(doc)
	}
	delete(doc, "status")
	for _, field := range []string{"managedFields", "resourceVersion", "generation"} {
		delete(kobj.ObjOf(doc["metadata"]), field)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	return yamlutil.ObjectYAML(raw)
}

// routePatchPreview answers with the object as it is and as a server-side dry run of the patch leaves
// it (before, after: YAML the page draws the difference of), and otherwise like routeApplyPreview.
func (b *Backend) routePatchPreview(q *Request) (any, error) {
	patch, err := readPatch(q.Body)
	if err != nil {
		return nil, err
	}
	answer := kobj.Obj{"before": "", "after": "", "changed": false, "objects": []previewObject{}, "warnings": []string{}, "error": ""}
	texts := [2]string{}
	var doc kobj.Obj
	for i, args := range [][]string{
		patch.args("get", "--output=json"),
		patch.args("patch", append(append([]string{}, patch.change...), "--dry-run=server", fieldManager, "--output=json")...),
	} {
		res, err := b.Kube(q.Ctx, args, RunOptions{})
		if err != nil {
			text, inline := inlineFailure(err)
			if !inline {
				return nil, err
			}
			var re *RunError
			errors.As(err, &re)
			answer["error"], answer["warnings"] = text, warningLines(re.Result.Stderr)
			return answer, nil
		}
		if doc, err = parseObject(res, "kubectl"); err == nil {
			texts[i], err = reviewText(doc)
		}
		if err != nil {
			return nil, err
		}
		answer["warnings"] = warningLines(res.Stderr)
	}
	changed := texts[0] != texts[1]
	meta := kobj.ObjOf(doc["metadata"])
	answer["before"], answer["after"], answer["changed"] = texts[0], texts[1], changed
	answer["objects"] = []previewObject{{Kind: kobj.StrOf(doc["kind"]), Namespace: kobj.StrOf(meta["namespace"]), Name: kobj.StrOf(meta["name"]), Changed: changed}}
	answer["previewHash"] = patch.hash
	return answer, nil
}

// nsOf is the validated namespace of a request ("" when none).
func nsOf(q *Request) string {
	ns, _ := q.Body["namespace"].(string)
	return ns
}
