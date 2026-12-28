package forwards

import (
	"context"
	"fmt"

	"github.com/HosHaggag/rubban/internal/apierr"
)

// An embedded console is a proxy with a port of its own (see embedproxy.go) in front of a port
// forward. The proxy keeps its port - the iframe's origin - for as long as the console is open,
// while the kubectl behind it is restarted on the next request when it dies (kubectl exits with
// "lost connection to pod" when the API server stalls), so the page keeps working instead of
// needing a reconnect.

// fwdConsole is one embedded console and the forward behind it.
type fwdConsole struct {
	forward    *portForward
	embed      *embedProxy
	restarting *fwdRestart
}

// fwdRestart lets every request that arrives while a forward is being restarted share that restart.
type fwdRestart struct {
	done chan struct{}
	port int
	err  error
}

// ConsoleSpec describes a console to open.
type ConsoleSpec struct {
	Spec
	Scheme      string
	Credentials func(ctx context.Context) (any, error)
	Login       *LoginForm // the console's own sign-in page; nil: Rubban does not sign in
	Path        string     // where the console starts, "" means "/"
	PageScript  string     // what the bridge does for one product's page: "" or "rabbitmq"
	ReadOnly    bool       // only GET and HEAD are passed on
	Paths       []string   // the path prefixes passed on, "/x$" for exactly /x; empty means all
}

// LoginForm tells the bridge how a console's own sign-in page works. Every field is a CSS selector
// except FailedText.
type LoginForm struct {
	User, Password, Submit string // Submit "" means the form's own submit button
	SignedIn               string // an element that exists only once signed in
	Failed, FailedText     string // the element that shows a refusal, and a regexp its text matches ("" = any text)
	Script                 bool   // the page's own script handles the form (RabbitMQ), not a form post
}

func (s *fwdState) consoleKey(spec Spec) string {
	return fmt.Sprintf("%q|%q|%q|%q|%d", spec.Context, spec.Namespace, spec.Resource, spec.Name, spec.RemotePort)
}

// target is asked by the proxy on every request: the live forward's port, or a restarted one. One
// restart serves every request that arrives while it is in progress.
func (s *fwdState) target(ctx context.Context, entry *fwdConsole, spec Spec) (int, error) {
	s.mu.Lock()
	if entry.forward.status == "ready" {
		port := entry.forward.localPort
		s.mu.Unlock()
		return port, nil
	}
	if entry.restarting == nil {
		restart := &fwdRestart{done: make(chan struct{})}
		entry.restarting = restart
		go func() {
			next, err := s.ready(context.Background(), spec)
			s.mu.Lock()
			if err == nil {
				if next != entry.forward && !entry.forward.keep {
					// The dead one leaves Port Forwarding, unless the user made it: that one restarts by itself.
					s.removeLocked(entry.forward.id)
				}
				entry.forward = next
				restart.port = next.localPort
			}
			restart.err = err
			entry.restarting = nil
			s.mu.Unlock()
			close(restart.done)
		}()
	}
	restart := entry.restarting
	s.mu.Unlock()
	select {
	case <-restart.done:
		return restart.port, restart.err
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

type Opened struct {
	ForwardID string `json:"forwardId"`
	LocalPort int    `json:"localPort"`
	URL       string `json:"url"`
	Origin    string `json:"origin"`
}

// OpenEmbedded opens (or reuses) the console for one forwarded service: one console per
// [context, namespace, resource, name, remotePort].
func OpenEmbedded(b Backend, ctx context.Context, c ConsoleSpec) (Opened, error) {
	s := stateOf(b)
	key := s.consoleKey(c.Spec)
	s.mu.Lock()
	entry := s.console[key]
	s.mu.Unlock()
	if entry == nil {
		forward, err := s.ready(ctx, c.Spec)
		if err != nil {
			return Opened{}, err
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return Opened{}, apierr.New("Backend is closed", 503)
		}
		entry = s.console[key]
		if entry == nil {
			created := &fwdConsole{forward: forward}
			origins := []string{fmt.Sprintf("http://127.0.0.1:%d", b.Port()), fmt.Sprintf("http://localhost:%d", b.Port())}
			embed, err := newEmbedProxy(embedProxyOptions{
				target:        func(ctx context.Context) (int, error) { return s.target(ctx, created, c.Spec) },
				parentOrigins: origins,
				upstreamTLS:   c.Scheme == "https",
				credentials:   c.Credentials,
				login:         c.Login,
				pageScript:    c.PageScript,
				readOnly:      c.ReadOnly,
				paths:         c.Paths,
				log:           func(message string) { b.Logger().Warn(message, nil) },
			})
			if err != nil {
				s.mu.Unlock()
				return Opened{}, err
			}
			created.embed = embed
			s.console[key] = created
			entry = created
		}
		s.mu.Unlock()
	} else if _, err := s.target(ctx, entry, c.Spec); err != nil {
		return Opened{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	port := entry.embed.port
	return Opened{ForwardID: entry.forward.id, LocalPort: entry.forward.localPort, URL: fmt.Sprintf("http://127.0.0.1:%d/", port), Origin: fmt.Sprintf("http://127.0.0.1:%d", port)}, nil
}

func (s *fwdState) closeConsoleOf(forwardID string) {
	s.mu.Lock()
	var closing []*fwdConsole
	for key, c := range s.console {
		if c.forward.id == forwardID {
			delete(s.console, key)
			closing = append(closing, c)
		}
	}
	s.mu.Unlock()
	for _, c := range closing {
		c.embed.close()
	}
}
