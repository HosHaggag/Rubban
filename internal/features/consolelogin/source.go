// Package consolelogin finds the login a web console was deployed with: the Service in front of the
// console, the pod behind it, and where that pod's container gets its user name and password from (a
// literal in the environment, a Secret, a file of a mounted Secret). What it finds is a description
// without the value; the value is read only when the user reveals it or the console signs in.
package consolelogin

import (
	"context"
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
)

// Source says where a credential comes from, without its value.
type Source struct {
	Type         string // secret, secret-envfrom, literal, default
	Secret       string
	Key          string
	Via          string   // the environment variable that names it
	Value        string   // a default, or a literal once ReadLiteral has read it
	Alternatives []string // the keys an envFrom Secret may use
	Fallback     string   // what the product uses when the envFrom Secret has none of them
}

var substitutionRE = regexp.MustCompile(`\$\(`)

// FromEnv finds the first of the named variables in a container's environment: a secretKeyRef, a
// literal value, <name>_FILE pointing into a mounted Secret, else the first Secret of envFrom, which
// may or may not set one of them. It is nil when the environment says nothing.
func FromEnv(pod, container kobj.Obj, names []string) *Source {
	if s := fromVariables(pod, container, names); s != nil {
		return s
	}
	if all := fromEnvFrom(container, names); len(all) > 0 {
		return all[0]
	}
	return nil
}

// fromVariables is FromEnv without envFrom: what it finds is certain.
func fromVariables(pod, container kobj.Obj, names []string) *Source {
	var env []kobj.Obj
	for _, e := range kobj.ListOf(container["env"]) {
		if m := kobj.ObjOf(e); m != nil {
			env = append(env, m)
		}
	}
	findEnv := func(name string) kobj.Obj {
		for _, e := range env {
			if kobj.StrOf(e["name"]) == name {
				return e
			}
		}
		return nil
	}
	for _, name := range names {
		entry := findEnv(name)
		if ref := kobj.ObjOf(kobj.ObjOf(entry["valueFrom"])["secretKeyRef"]); ref != nil {
			return &Source{Type: "secret", Secret: kobj.StrOf(ref["name"]), Key: kobj.StrOf(ref["key"]), Via: name}
		}
		if value, ok := entry["value"].(string); entry != nil && ok && !substitutionRE.MatchString(value) {
			return &Source{Type: "literal", Via: name}
		}
		file := ""
		if f := findEnv(name + "_FILE"); f != nil {
			file = kobj.StrOf(f["value"])
		}
		if file == "" {
			continue
		}
		var mount kobj.Obj
		mountDir := ""
		for _, m := range kobj.ListOf(container["volumeMounts"]) {
			mm := kobj.ObjOf(m)
			dir := strings.TrimSuffix(kobj.StrOf(mm["mountPath"]), "/")
			if mm != nil && strings.HasPrefix(file, dir+"/") && (mount == nil || len(kobj.StrOf(mm["mountPath"])) > len(kobj.StrOf(mount["mountPath"]))) {
				mount, mountDir = mm, dir
			}
		}
		if mount == nil {
			continue
		}
		for _, v := range kobj.ListOf(kobj.ObjOf(pod["spec"])["volumes"]) {
			volume := kobj.ObjOf(v)
			if kobj.StrOf(volume["name"]) != kobj.StrOf(mount["name"]) {
				continue
			}
			secret := kobj.ObjOf(volume["secret"])
			if kobj.StrOf(secret["secretName"]) == "" {
				break
			}
			fileName := file[len(mountDir)+1:]
			key := fileName
			for _, i := range kobj.ListOf(secret["items"]) {
				if item := kobj.ObjOf(i); kobj.StrOf(item["path"]) == fileName {
					key = kobj.StrOf(item["key"])
					break
				}
			}
			return &Source{Type: "secret", Secret: kobj.StrOf(secret["secretName"]), Key: key, Via: name + "_FILE"}
		}
	}
	return nil
}

// fromEnvFrom lists the Secrets of a container's envFrom, each as the place one of the names may be in.
func fromEnvFrom(container kobj.Obj, names []string) []*Source {
	if len(names) == 0 {
		return nil
	}
	var out []*Source
	for _, item := range kobj.ListOf(container["envFrom"]) {
		ref := kobj.ObjOf(kobj.ObjOf(item)["secretRef"])
		if kobj.StrOf(ref["name"]) == "" {
			continue
		}
		prefix := kobj.StrOf(kobj.ObjOf(item)["prefix"])
		alternatives := make([]string, len(names))
		for i, n := range names {
			alternatives[i] = prefix + n
		}
		out = append(out, &Source{Type: "secret-envfrom", Secret: kobj.StrOf(ref["name"]), Key: prefix + names[0], Alternatives: alternatives, Via: "envFrom"})
	}
	return out
}

// Describe names the source for the user: "Secret orders-login › pass", "RABBITMQ_DEFAULT_USER on
// the container". A default is described by the product it belongs to, not here.
func (s *Source) Describe() string {
	switch {
	case s == nil:
		return "unknown"
	case s.Type == "secret" || s.Type == "secret-envfrom":
		return "Secret " + s.Secret + " › " + s.Key
	case s.Type == "literal":
		return s.Via + " on the container"
	}
	return "default (" + s.Value + ")"
}

// ReadLiteral takes the value of a literal variable from the container. Lists never do this, so a
// password written into a pod template does not travel with them.
func (s *Source) ReadLiteral(container kobj.Obj) {
	if s == nil || s.Type != "literal" {
		return
	}
	for _, e := range kobj.ListOf(container["env"]) {
		if m := kobj.ObjOf(e); kobj.StrOf(m["name"]) == s.Via {
			s.Value = kobj.StrOf(m["value"])
			return
		}
	}
}

// Resolve reads the credential a source names, from its Secret when it has one.
func Resolve(ctx context.Context, b server.Secrets, kubeContext, namespace string, source *Source) (string, error) {
	if source == nil {
		return "", nil
	}
	if source.Type == "default" || source.Type == "literal" {
		return source.Value, nil
	}
	data, err := b.ReadSecretData(ctx, kubeContext, namespace, source.Secret)
	if err != nil {
		return "", err
	}
	keys := source.Alternatives
	if keys == nil {
		keys = []string{source.Key}
	}
	key := ""
	for _, k := range keys {
		if _, ok := data[k]; ok {
			key = k
			break
		}
	}
	// envFrom Secrets may simply not set the variable; the product then uses its default.
	if key == "" && source.Type == "secret-envfrom" {
		return source.Fallback, nil
	}
	if key == "" {
		return "", apierr.New(fmt.Sprintf("Secret %s has no %s key", source.Secret, strings.Join(keys, " or ")), 404)
	}
	return decodeValue(data[key]), nil
}

// decodeValue decodes Secret data the way Buffer.from(value, 'base64') does: padding and line breaks are optional.
func decodeValue(value any) string {
	text, _ := value.(string)
	text = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, text)
	text = strings.TrimRight(text, "=")
	text = strings.NewReplacer("-", "+", "_", "/").Replace(text)
	data, _ := base64.RawStdEncoding.DecodeString(text)
	return strings.ToValidUTF8(string(data), "�")
}
