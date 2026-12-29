package consolelogin

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/features/forwards"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/server"
)

// Login says where a product keeps the login of its console, and how its own sign-in page works.
type Login struct {
	UserEnv, PassEnv []string      // variables of the container, looked up as FromEnv does
	User             string        // the user name when the environment names only a password
	Secrets          []SecretLogin // tried in order when the environment gives nothing
	Form             forwards.LoginForm
}

// SecretLogin is a Secret a product keeps its login in, by its name or by the volume of the pod it is
// mounted as. Name may hold {service}, the name of the console's Service, and {instance}, its
// app.kubernetes.io/instance label.
type SecretLogin struct {
	Name, Volume     string
	UserKey, PassKey string
	User             string // the user name when the Secret holds only a password
}

// Target is the console whose login is looked for: its Service, and the pod and container behind it
// (nil when there are none).
type Target struct {
	Service, Pod, Container kobj.Obj
}

// Where says where the two parts of a login come from, without their values.
type Where struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// Credentials is a login that was read.
type Credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Source   Where  `json:"source"`
}

// ErrNone is the answer when no login is known or none of the places has one.
var ErrNone = apierr.New("This console has no saved login.", 404)

// place is one spot a login may be kept in.
type place struct {
	user, password *Source
	maybe          bool // a Secret of envFrom, which may hold anything
}

func (p place) where() Where { return Where{describe(p.user), describe(p.password)} }

func describe(s *Source) string {
	if s != nil && s.Type == "default" {
		return "the default user"
	}
	return s.Describe()
}

// places lists where the login may be: the environment first, since that is what the process uses.
func (l *Login) places(t Target) []place {
	var out []place
	fallback := func(s *Source) *Source {
		if s == nil && l.User != "" {
			return &Source{Type: "default", Value: l.User}
		}
		return s
	}
	user, password := fromVariables(t.Pod, t.Container, l.UserEnv), fromVariables(t.Pod, t.Container, l.PassEnv)
	if password != nil {
		if user = fallback(user); user != nil {
			out = append(out, place{user: user, password: password})
		}
	} else if len(l.PassEnv) > 0 {
		names := fromEnvFrom(t.Container, l.UserEnv)
		for i, secret := range fromEnvFrom(t.Container, l.PassEnv) {
			from := user
			if from == nil && i < len(names) {
				from = names[i]
				from.Fallback = l.User
			}
			if from = fallback(from); from != nil {
				out = append(out, place{user: from, password: secret, maybe: true})
			}
		}
	}
	meta := kobj.ObjOf(t.Service["metadata"])
	service, instance := kobj.StrOf(meta["name"]), kobj.StrOf(kobj.ObjOf(meta["labels"])["app.kubernetes.io/instance"])
	seen := map[string]bool{}
	for _, s := range l.Secrets {
		if (strings.Contains(s.Name, "{instance}") && instance == "") || (strings.Contains(s.Name, "{service}") && service == "") {
			continue
		}
		name := strings.NewReplacer("{service}", service, "{instance}", instance).Replace(s.Name)
		if s.Volume != "" {
			name = secretOfVolume(t.Pod, s.Volume)
		}
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		user := &Source{Type: "secret", Secret: name, Key: s.UserKey}
		if s.UserKey == "" {
			user = &Source{Type: "default", Value: s.User}
		}
		out = append(out, place{user: user, password: &Source{Type: "secret", Secret: name, Key: s.PassKey}})
	}
	return out
}

// secretOfVolume is the Secret a volume of the pod holds, "" when there is none of that name.
func secretOfVolume(pod kobj.Obj, name string) string {
	for _, item := range kobj.ListOf(kobj.ObjOf(pod["spec"])["volumes"]) {
		if volume := kobj.ObjOf(item); volume["name"] == name {
			return kobj.StrOf(kobj.ObjOf(volume["secret"])["secretName"])
		}
	}
	return ""
}

// Where says where the login is expected, reading nothing. It is nil when no place is known.
func (l *Login) Where(t Target) *Where {
	places := l.places(t)
	for _, p := range places {
		if !p.maybe {
			w := p.where()
			return &w
		}
	}
	if len(places) > 0 {
		w := places[0].where()
		return &w
	}
	return nil
}

// Read reads the login from the first place that has one. A Secret that does not exist, or has not the
// key, is passed over; one that may not be read ends the search, and the error names it. ErrNone means
// that no place had it.
func (l *Login) Read(ctx context.Context, b server.Secrets, kubeContext string, t Target) (Credentials, error) {
	namespace := kobj.StrOf(kobj.ObjOf(t.Service["metadata"])["namespace"])
	resolve := func(s *Source) (string, error) {
		s.ReadLiteral(t.Container)
		value, err := Resolve(ctx, b, kubeContext, namespace, s)
		if err == nil {
			return value, nil
		}
		switch kubeStatus(err) {
		case 404:
			return "", nil
		case 403:
			return "", apierr.New(fmt.Sprintf("Secret %s in %s may not be read with this sign-in: it needs get on secrets in that namespace.", s.Secret, namespace), 403)
		}
		return "", err
	}
	for _, p := range l.places(t) {
		password, err := resolve(p.password)
		if err != nil {
			return Credentials{}, err
		}
		if password == "" {
			continue
		}
		user, err := resolve(p.user)
		if err != nil {
			return Credentials{}, err
		}
		if user == "" {
			continue
		}
		return Credentials{Username: user, Password: password, Source: p.where()}, nil
	}
	return Credentials{}, ErrNone
}

// kubeStatus is the HTTP status behind an error: the live layer's own, or the one kubectl names.
func kubeStatus(err error) int {
	var run *server.RunError
	if errors.As(err, &run) {
		switch {
		case strings.Contains(run.Msg, "(NotFound)"):
			return 404
		case strings.Contains(run.Msg, "(Forbidden)"):
			return 403
		}
	}
	return apierr.StatusOf(err)
}

// ContainerBehind picks the container of a pod a login is read from: the one that listens on the
// Service's target port, unless only another one names the login. A nil login just asks for the port.
func (l *Login) ContainerBehind(pod kobj.Obj, targetPort any) kobj.Obj {
	var containers []kobj.Obj
	for _, c := range kobj.ListOf(kobj.ObjOf(pod["spec"])["containers"]) {
		if m := kobj.ObjOf(c); m != nil {
			containers = append(containers, m)
		}
	}
	if len(containers) == 0 {
		return nil
	}
	first := 0
	number, isNumber := Int(targetPort)
	for i, c := range containers {
		for _, p := range kobj.ListOf(c["ports"]) {
			port := kobj.ObjOf(p)
			if (isNumber && IsInt(port["containerPort"], number)) || (!isNumber && kobj.StrOf(targetPort) != "" && port["name"] == targetPort) {
				first = i
			}
		}
	}
	if l == nil {
		return containers[first]
	}
	for _, c := range append([]kobj.Obj{containers[first]}, containers...) {
		if fromVariables(pod, c, l.PassEnv) != nil || len(fromEnvFrom(c, l.PassEnv)) > 0 {
			return c
		}
	}
	return containers[first]
}
