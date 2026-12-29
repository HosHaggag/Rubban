// Package validate checks the values the API receives from the browser: names, namespaces,
// selectors, numbers, chart references and whole manifests. Every failure is an apierr.Problem
// with status 400, so handlers can return it as is.
package validate

import (
	"bytes"
	"errors"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/HosHaggag/rubban/internal/apierr"
)

var (
	nameRE      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@-]*$`)
	resourceRE  = regexp.MustCompile(`^[a-z][a-z0-9.-]*$`)
	namespaceRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)
	intRE       = regexp.MustCompile(`^-?\d+$`)
	driveRE     = regexp.MustCompile(`^[A-Za-z]:`)
	chartRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	urlChartRE  = regexp.MustCompile(`(?i)^(?:https?|oci)://`)
	// SelectorRE is the character set a label or field selector may use.
	SelectorRE = regexp.MustCompile(`^[A-Za-z0-9_./=,!() -]+$`)
	optionRE   = regexp.MustCompile(`(?:^|[=,!() ])-`) // a word that starts with a hyphen

	imageRE      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]*$`)
	pathPrefixRE = regexp.MustCompile(`^/[A-Za-z0-9._~\-/]*$`)
)

// IsImage reports whether s is a plain image reference (registry/name:tag or @digest), the only
// form the node shell passes to kubectl: no spaces, no leading dash, no shell characters.
func IsImage(s string) bool { return len(s) <= 300 && imageRE.MatchString(s) }

// IsPathPrefix reports whether s is a URL path prefix such as /prometheus: it starts with a slash,
// uses path characters only and has no "." or ".." segment.
func IsPathPrefix(s string) bool {
	if !pathPrefixRE.MatchString(s) {
		return false
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func hasControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// TextOpt is a string of at most max characters without control characters. A missing or empty
// value is an error only when required.
func TextOpt(v any, label string, required bool, max int) (string, error) {
	if v == nil {
		if required {
			return "", apierr.Bad(label + " is required")
		}
		return "", nil
	}
	s, ok := v.(string)
	if ok && s == "" {
		if required {
			return "", apierr.Bad(label + " is required")
		}
		return "", nil
	}
	if !ok || len([]rune(s)) > max || hasControl(s) {
		return "", apierr.Bad("Invalid " + label)
	}
	return s, nil
}

// Text is a required string of at most 512 characters.
func Text(v any, label string) (string, error) { return TextOpt(v, label, true, 512) }

// Name is a Kubernetes object name.
func Name(v any, label string) (string, error) {
	s, err := TextOpt(v, label, true, 253)
	if err != nil {
		return "", err
	}
	if !nameRE.MatchString(s) {
		return "", apierr.Bad("Invalid " + label)
	}
	return s, nil
}

// Resource is a resource name such as "pods" or "deployments.apps".
func Resource(v any) (string, error) {
	s, err := TextOpt(v, "resource", true, 253)
	if err != nil {
		return "", err
	}
	if !resourceRE.MatchString(s) {
		return "", apierr.Bad("Invalid resource")
	}
	return s, nil
}

// Namespace is a namespace name, "" for the default, or "*" for all namespaces when all is set.
func Namespace(v any, all bool) (string, error) {
	s, err := TextOpt(v, "namespace", false, 63)
	if err != nil {
		return "", err
	}
	if s == "" {
		return "", nil
	}
	if s == "*" {
		if !all {
			return "", apierr.Bad("Choose one namespace for this action")
		}
		return s, nil
	}
	if !namespaceRE.MatchString(s) {
		return "", apierr.Bad("Invalid namespace")
	}
	return s, nil
}

// ContextArgs is the kubectl --context flag for a validated context name.
func ContextArgs(v any) ([]string, error) {
	s, err := Text(v, "context")
	if err != nil {
		return nil, err
	}
	return []string{"--context=" + s}, nil
}

// NamespaceArgs is the kubectl namespace flag for a validated namespace: --namespace=<ns>,
// --all-namespaces for "*" or "" when all is set, nothing otherwise.
func NamespaceArgs(v any, all bool) ([]string, error) {
	ns, err := Namespace(v, all)
	if err != nil {
		return nil, err
	}
	if ns == "" || ns == "*" {
		if all {
			return []string{"--all-namespaces"}, nil
		}
		return nil, nil
	}
	return []string{"--namespace=" + ns}, nil
}

// Integer accepts a JSON number or a decimal string within [min, max]. When the value is empty and
// fallback is set, fallback is returned.
func Integer(v any, label string, min, max int64, fallback *int64) (int64, error) {
	if (v == nil || v == "") && fallback != nil {
		return *fallback, nil
	}
	var n int64
	switch t := v.(type) {
	case float64:
		if t != float64(int64(t)) || t > 9007199254740991 || t < -9007199254740991 {
			return 0, apierr.Bad("Invalid " + label)
		}
		n = int64(t)
	case int:
		n = int64(t)
	case int64:
		n = t
	case string:
		if !intRE.MatchString(t) {
			return 0, apierr.Bad("Invalid " + label)
		}
		p, err := strconv.ParseInt(t, 10, 64)
		if err != nil || p > 9007199254740991 || p < -9007199254740991 {
			return 0, apierr.Bad("Invalid " + label)
		}
		n = p
	default:
		return 0, apierr.Bad("Invalid " + label)
	}
	if n < min || n > max {
		return 0, apierr.Bad("Invalid " + label)
	}
	return n, nil
}

// Fallback is the pointer form Integer takes for its default.
func Fallback(n int64) *int64 { return &n }

// Selector is a label or field selector. It reaches kubectl as part of one argument (--selector=…), so
// the hyphens inside a value (pr-42--checkout, a shortened node name) are only text; a word that
// starts with one is in no selector.
func Selector(v any, label string) (string, error) {
	s, err := TextOpt(v, label, true, 2000)
	if err != nil {
		return "", err
	}
	if !SelectorRE.MatchString(s) || optionRE.MatchString(s) {
		return "", apierr.Bad("Invalid " + label)
	}
	return s, nil
}

// CountAliases counts the YAML aliases in a node tree; manifests with too many are refused.
func CountAliases(n *yaml.Node) int {
	if n == nil {
		return 0
	}
	c := 0
	if n.Kind == yaml.AliasNode {
		c++
	}
	for _, child := range n.Content {
		c += CountAliases(child)
	}
	return c
}

func mappingValue(n *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func isStringScalar(n *yaml.Node) bool {
	if n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n != nil && n.Kind == yaml.ScalarNode && n.ShortTag() == "!!str"
}

// YAML checks a (multi-document) Kubernetes manifest the same way the Node backend did.
func YAML(source any) (string, error) {
	s, ok := source.(string)
	if !ok || strings.TrimSpace(s) == "" || len(s) > 1024*1024 {
		return "", apierr.Bad("YAML must contain between 1 byte and 1 MiB")
	}
	dec := yaml.NewDecoder(bytes.NewReader([]byte(s)))
	found := false
	for {
		var node yaml.Node
		err := dec.Decode(&node)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", apierr.Bad("Invalid YAML: " + apierr.FirstLine(err.Error()))
		}
		if CountAliases(&node) > 100 {
			return "", apierr.Bad("Invalid YAML: too many aliases")
		}
		var decoded any
		if err := node.Decode(&decoded); err != nil {
			return "", apierr.Bad("Invalid YAML: " + apierr.FirstLine(err.Error()))
		}
		if decoded == nil {
			continue
		}
		root := &node
		if root.Kind == yaml.DocumentNode && len(root.Content) == 1 {
			root = root.Content[0]
		}
		if root.Kind == yaml.AliasNode {
			root = root.Alias
		}
		if root.Kind != yaml.MappingNode || !isStringScalar(mappingValue(root, "apiVersion")) || !isStringScalar(mappingValue(root, "kind")) {
			return "", apierr.Bad("Each YAML document must be a Kubernetes object with apiVersion and kind")
		}
		found = true
	}
	if !found {
		return "", apierr.Bad("YAML contains no resource")
	}
	return s, nil
}

// Chart is a Helm chart reference: repository/chart, an HTTPS chart URL or an OCI reference.
func Chart(v any) (string, error) {
	chart, err := TextOpt(v, "chart", true, 2048)
	if err != nil {
		return "", err
	}
	if urlChartRE.MatchString(chart) {
		u, err := url.Parse(chart)
		if err != nil {
			return "", apierr.Bad("Invalid chart URL")
		}
		if u.User != nil || u.Fragment != "" || strings.Contains(chart, "#") {
			return "", apierr.Bad("Chart URLs must not contain credentials or fragments")
		}
		return chart, nil
	}
	if !chartRE.MatchString(chart) || driveRE.MatchString(chart) {
		return "", apierr.Bad("Use a repository chart reference, HTTPS chart URL, or OCI reference")
	}
	for _, part := range strings.Split(chart, "/") {
		if part == ".." {
			return "", apierr.Bad("Use a repository chart reference, HTTPS chart URL, or OCI reference")
		}
	}
	return chart, nil
}
