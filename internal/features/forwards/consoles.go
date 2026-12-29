package forwards

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
)

// An embedded console is a proxy with a port of its own (embedproxy.go) in front of a port forward,
// its tunnel. The proxy keeps its port, which is the console's origin in the browser, for as long as
// the console is open, and has it again after a restart of Rubban (consoleports.go). The kubectl
// behind it dies now and then (it exits with "lost connection to pod" when the API server stalls) and
// is started again:
//   - at once when the page was used lately, else with its next request;
//   - after a failed start with a pause of 1, 2, 4, 8, then 10 seconds. Every request shares the start
//     in progress and waits for it, but not for long, so nothing can spin;
//   - never onto another cluster: a console belongs to the server its context meant when it was
//     opened, and opening it again after the name moved makes another console.

const (
	consoleIdle   = 15 * time.Minute // used within this time, a console gets its tunnel back unasked
	consoleWait   = 10 * time.Second // the longest a request waits for the tunnel
	consoleSteady = 10 * time.Second // a tunnel that dies sooner counts as a failed start

	tunnelAnswer = 2500 * time.Millisecond // a new tunnel that is silent for this long gets a rival
	tunnelRivals = 4                       // tunnels tried for one start
)

// answering starts a tunnel and returns the first one that brings an answer from the console.
//
// "Forwarding from" only says that kubectl listens. The API server reaches the pod through one of
// several relays in the cluster and a port forward keeps the one it got for life, so where one relay
// hangs (its node is overloaded) a tunnel is good or bad from the start: every request on a bad one is
// cut off after half a minute, while the next tunnel answers at once. When none answers in time the
// last one is returned: the console may be starting, and its page then says what it waits for.
func (s *fwdState) answering(ctx context.Context, spec ConsoleSpec, avoid *portForward) (*portForward, error) {
	type try struct {
		f        *portForward
		err      error
		answered bool
	}
	silent := tunnelAnswer
	if s.tunnelAnswer > 0 {
		silent = s.tunnelAnswer
	}
	tries := make(chan try, tunnelRivals)
	begin := func(first bool) {
		// The first may be a forward that runs already; a rival has to be a tunnel of its own.
		f, err := s.readyTunnel(ctx, spec.Spec, first, avoid)
		if err != nil {
			tries <- try{err: err}
			return
		}
		tries <- try{f: f, answered: tunnelAnswers(ctx, f.localPort, spec.Scheme == "https", silent*tunnelRivals)}
	}
	go begin(true)
	started, waiting := 1, 1
	var silentOnes []*portForward
	var last error
	// A rival starts when the newest tunnel had its time to connect and to answer.
	next := time.NewTimer(silent + 2*time.Second)
	defer next.Stop()
	finish := func(chosen *portForward) *portForward {
		drop := func(f *portForward) {
			if f == nil || f == chosen || f.keep {
				return
			}
			s.mu.Lock()
			used := slices.ContainsFunc(s.consoles, func(c *fwdConsole) bool { return c.forward == f })
			s.mu.Unlock()
			if !used { // stopping a forward closes its console
				_ = s.stop(context.Background(), f.id)
			}
		}
		for _, f := range silentOnes {
			drop(f)
		}
		go func(left int) {
			for ; left > 0; left-- {
				drop((<-tries).f)
			}
		}(waiting)
		return chosen
	}
	for {
		select {
		case t := <-tries:
			waiting--
			switch {
			case t.answered:
				return finish(t.f), nil
			case t.f != nil:
				silentOnes = append(silentOnes, t.f)
			default:
				last = t.err
			}
			if waiting > 0 {
				continue
			}
			if n := len(silentOnes); n > 0 && started >= tunnelRivals {
				chosen := silentOnes[n-1]
				return finish(chosen), nil
			}
			if len(silentOnes) == 0 {
				return nil, last // kubectl itself did not start it: the caller's pause applies
			}
		case <-next.C:
		}
		if started < tunnelRivals {
			started++
			waiting++
			go begin(false)
			next.Reset(silent + time.Second)
		}
	}
}

// tunnelAnswers reports whether anything at all comes back through the tunnel. A port nobody listens
// on is not silence (kubectl has just ended, and its exit is news of its own): that counts as yes.
func tunnelAnswers(ctx context.Context, port int, useTLS bool, limit time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	scheme, transport := "http", &http.Transport{DisableKeepAlives: true}
	if useTLS {
		scheme = "https"
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12} // #nosec G402 -- as in newEmbedProxy
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, fmt.Sprintf("%s://127.0.0.1:%d/", scheme, port), nil)
	if err != nil {
		return true
	}
	res, err := transport.RoundTrip(req)
	if err != nil {
		var op *net.OpError
		return errors.As(err, &op) && op.Op == "dial" && ctx.Err() == nil
	}
	_ = res.Body.Close()
	return true
}

// consolePause is the wait before the next start after n failed ones in a row.
func consolePause(failures int) time.Duration {
	if failures <= 0 {
		return 0
	}
	return min(time.Second<<min(failures-1, 4), 10*time.Second)
}

// fwdConsole is one embedded console. Fields are guarded by fwdState.mu.
type fwdConsole struct {
	spec    ConsoleSpec
	server  string // the server behind the context name when the console was opened (ServerAt)
	embed   *embedProxy
	forward *portForward  // the tunnel, dead or alive
	avoid   *portForward  // a forward of the user's that answers nothing: not this console's tunnel any more
	used    time.Time     // the page's last request
	start   *consoleStart // the start in progress or waiting for its turn
	fails   int           // failed starts in a row
	after   time.Time     // the next start not before this
}

// consoleStart lets every request that arrives while the tunnel starts share that start.
type consoleStart struct {
	done chan struct{}
	port int
	err  error
}

// consoleMoved is the error of a console whose context does not mean its cluster any more.
type consoleMoved struct{ text string }

func (e consoleMoved) Error() string { return e.text }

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

// same reports whether two specs are the same console: the same service, shown by the same rules.
func (c ConsoleSpec) same(o ConsoleSpec) bool {
	c.Credentials, o.Credentials = nil, nil
	return reflect.DeepEqual(c, o)
}

// Opened is what the page needs to show a console.
type Opened struct {
	ForwardID string `json:"forwardId"`
	LocalPort int    `json:"localPort"` // of the tunnel: the console without Rubban's proxy, for the system browser
	EmbedPort int    `json:"embedPort"` // of the proxy, which stays while the tunnel changes
	URL       string `json:"url"`
	Origin    string `json:"origin"`
}

// OpenEmbedded opens the console, or answers with the one that is open. A console that is not open
// yet needs a tunnel first and says why when it gets none; one that is open is answered at once: its
// page waits for a lost tunnel by itself.
func OpenEmbedded(b Backend, ctx context.Context, spec ConsoleSpec) (Opened, error) {
	s := stateOf(b)
	c, err := s.openConsole(ctx, b.ServerNow(ctx, spec.Context), spec)
	if err != nil {
		return Opened{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c.used = time.Now()
	if !c.throughLocked() {
		s.startLocked(c)
	}
	origin := fmt.Sprintf("http://127.0.0.1:%d", c.embed.port)
	return Opened{ForwardID: c.forward.id, LocalPort: c.forward.localPort, EmbedPort: c.embed.port, URL: origin + "/", Origin: origin}, nil
}

// consoleOpening is a console being opened; every caller that asks for it meanwhile shares it.
type consoleOpening struct {
	server  string
	spec    ConsoleSpec
	done    chan struct{}
	console *fwdConsole
	err     error
}

// openConsole returns the console for spec on server, opening it when it is not open. A caller that
// goes away does not stop the opening: another one may be waiting for the same console.
func (s *fwdState) openConsole(ctx context.Context, server string, spec ConsoleSpec) (*fwdConsole, error) {
	s.mu.Lock()
	for _, c := range s.consoles {
		if c.spec.same(spec) && (c.server == server || c.server == "") {
			s.mu.Unlock()
			return c, nil
		}
	}
	var opening *consoleOpening
	for _, o := range s.opening {
		if o.server == server && o.spec.same(spec) {
			opening = o
		}
	}
	if opening == nil {
		opening = &consoleOpening{server: server, spec: spec, done: make(chan struct{})}
		s.opening = append(s.opening, opening)
		go s.runOpening(opening)
	}
	s.mu.Unlock()
	select {
	case <-opening.done:
		return opening.console, opening.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *fwdState) runOpening(o *consoleOpening) {
	defer close(o.done)
	forward, err := s.answering(context.Background(), o.spec, nil)
	defer func() {
		if o.console != nil {
			s.rememberConsole(o.console)
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opening = slices.DeleteFunc(s.opening, func(other *consoleOpening) bool { return other == o })
	if err != nil {
		o.err = err
		return
	}
	if s.closed {
		o.err = apierr.New("Backend is closed", 503)
		return
	}
	c := &fwdConsole{spec: o.spec, server: o.server, forward: forward, used: time.Now()}
	if c.embed, o.err = s.newConsoleProxy(c); o.err != nil {
		return
	}
	// The same console on the server its context name meant before cannot be reached any more.
	for _, other := range slices.Clone(s.consoles) {
		if other.spec.same(c.spec) {
			go s.dropConsole(other)
		}
	}
	s.consoles = append(s.consoles, c)
	o.console = c
	if forward.status != "ready" {
		s.lostLocked(forward) // it died before the console was in the list
	}
}

func (s *fwdState) newConsoleProxy(c *fwdConsole) (*embedProxy, error) {
	b := s.b
	opts := embedProxyOptions{
		listen:        func() (net.Listener, error) { return s.listenForConsole(c) },
		target:        func(ctx context.Context) (int, error) { return s.target(ctx, c) },
		stalled:       func(port int) { s.stalled(c, port) },
		parentOrigins: []string{fmt.Sprintf("http://127.0.0.1:%d", b.Port()), fmt.Sprintf("http://localhost:%d", b.Port())},
		upstreamTLS:   c.spec.Scheme == "https",
		login:         c.spec.Login,
		pageScript:    c.spec.PageScript,
		readOnly:      c.spec.ReadOnly,
		paths:         c.spec.Paths,
		name:          c.spec.Name,
		log:           func(message string) { b.Logger().Warn(message, nil) },
	}
	if c.spec.Credentials != nil {
		opts.credentials = func(ctx context.Context) (any, error) { return s.login(ctx, c) }
	}
	return newEmbedProxy(opts)
}

// login reads the login of a console. It is read by the context's name: after the name moved it would
// be the other cluster's.
func (s *fwdState) login(ctx context.Context, c *fwdConsole) (any, error) {
	if err := s.sameServer(ctx, c); err != nil {
		return nil, err
	}
	return c.spec.Credentials(ctx)
}

// loginOf reads the login of the open console whose proxy listens on port, for the person who looks at it.
func (s *fwdState) loginOf(ctx context.Context, port int) (any, error) {
	s.mu.Lock()
	at := slices.IndexFunc(s.consoles, func(c *fwdConsole) bool { return c.embed.port == port })
	if at < 0 || s.consoles[at].spec.Credentials == nil {
		s.mu.Unlock()
		return nil, apierr.New("This console is closed. Reload it to see its login.", 404)
	}
	c := s.consoles[at]
	s.mu.Unlock()
	login, err := s.login(ctx, c)
	var moved consoleMoved
	if errors.As(err, &moved) {
		return nil, apierr.New(moved.text, 409)
	}
	return login, err
}

// throughLocked reports whether the console's tunnel is up (requires s.mu). A forward restarted on
// the Port Forwarding page after its context moved is up, and leads to another cluster.
func (c *fwdConsole) throughLocked() bool {
	f := c.forward
	return f.status == "ready" && f != c.avoid && (c.server == "" || f.server == "" || f.server == c.server)
}

// target is asked by the proxy on every request: the local port of the console's tunnel. While there
// is none the request waits for the start in progress, which all requests share.
func (s *fwdState) target(ctx context.Context, c *fwdConsole) (int, error) {
	s.mu.Lock()
	c.used = time.Now()
	if c.throughLocked() {
		port := c.forward.localPort
		s.mu.Unlock()
		return port, nil
	}
	start, reason := s.startLocked(c), c.forward.lastError
	wait := consoleWait
	if s.consoleWait > 0 {
		wait = s.consoleWait
	}
	s.mu.Unlock()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-start.done:
		return start.port, start.err
	case <-timer.C:
		text := fmt.Sprintf("the port forward to %s/%s:%d is being started again", c.spec.Resource, c.spec.Name, c.spec.RemotePort)
		if reason != "" {
			text += " (" + reason + ")"
		}
		return 0, fmt.Errorf("%s", text)
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// startLocked starts the console's tunnel again, not before the pause after the failures so far is
// over (requires s.mu). It returns the start in progress when there is one.
func (s *fwdState) startLocked(c *fwdConsole) *consoleStart {
	if c.start == nil {
		c.start = &consoleStart{done: make(chan struct{})}
		go s.startTunnel(c, c.start, time.Until(c.after), c.avoid)
	}
	return c.start
}

func (s *fwdState) startTunnel(c *fwdConsole, start *consoleStart, pause time.Duration, avoid *portForward) {
	defer close(start.done)
	if pause > 0 {
		select {
		case <-time.After(pause):
		case <-s.quit:
		}
	}
	err := s.sameServer(context.Background(), c)
	moved := err != nil
	var next *portForward
	if !moved {
		next, err = s.answering(context.Background(), c.spec, avoid)
	}
	s.mu.Lock()
	c.start = nil
	open := slices.Contains(s.consoles, c)
	old := c.forward
	if err != nil {
		start.err = err
		if !old.keep {
			// Port Forwarding shows why the console has no connection.
			old.held, old.err, old.lastError = moved, err.Error(), lastLine(err.Error())
		}
		if !moved {
			c.fails++
			c.after = time.Now().Add(s.pauseAfter(c.fails))
			if open && time.Since(c.used) < consoleIdle {
				s.startLocked(c)
			}
		}
		s.mu.Unlock()
		return
	}
	if next != old && !old.keep {
		s.removeLocked(old.id) // the dead one leaves Port Forwarding; one the user made restarts by itself
	}
	c.forward, start.port = next, next.localPort
	if open && next.status != "ready" {
		s.lostLocked(next) // it died before the console knew it
	}
	s.mu.Unlock()
	if !open && !next.keep {
		_ = s.stop(context.Background(), next.id) // closed while its tunnel started
	}
}

func (s *fwdState) pauseAfter(failures int) time.Duration {
	if s.consolePause != nil {
		return s.consolePause(failures)
	}
	return consolePause(failures)
}

// lostLocked is told that f is not running any more: a console that was used lately gets another
// tunnel at once (requires s.mu).
func (s *fwdState) lostLocked(f *portForward) {
	for _, c := range s.consoles {
		if c.forward != f {
			continue
		}
		if !f.readyAt.IsZero() && time.Since(f.readyAt) < consoleSteady {
			c.fails++
		} else {
			c.fails = 0
		}
		c.after = time.Now().Add(s.pauseAfter(c.fails))
		if time.Since(c.used) < consoleIdle {
			s.startLocked(c)
		}
	}
}

// stalled is told by the proxy that the tunnel on this local port takes requests and answers none.
// The console gets another one; a forward the user made is left as it is.
func (s *fwdState) stalled(c *fwdConsole, port int) {
	s.mu.Lock()
	f := c.forward
	if !c.throughLocked() || f.localPort != port {
		s.mu.Unlock()
		return // another request has said so already
	}
	child := f.child
	if f.keep {
		c.avoid, child = f, nil
	} else {
		f.gen++ // its exit is not news
		f.child, f.status, f.err = nil, "error", "kubectl port-forward stopped answering"
		f.lastError = f.err
	}
	s.startLocked(c)
	s.mu.Unlock()
	if child != nil {
		child.Kill()
	}
}

// sameServer returns an error when the console's context does not mean the server the console was
// opened on any more.
func (s *fwdState) sameServer(ctx context.Context, c *fwdConsole) error {
	now := s.b.ServerNow(ctx, c.spec.Context)
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.server == "" {
		c.server = now // opened before the kubeconfig could be read
	}
	switch now {
	case c.server:
		return nil
	case "gone":
		return consoleMoved{fmt.Sprintf("“%s” is no longer in the kubeconfig, so this console has no cluster to connect to.", c.spec.Context)}
	}
	return consoleMoved{fmt.Sprintf("“%s” now points at another cluster than the one this console was opened on. Reload the console to open it there.", c.spec.Context)}
}

// closeConsole closes the console whose proxy listens on port, and its tunnel with it unless the user
// made that forward.
func (s *fwdState) closeConsole(port int) error {
	s.mu.Lock()
	at := slices.IndexFunc(s.consoles, func(c *fwdConsole) bool { return c.embed.port == port })
	if at < 0 {
		s.mu.Unlock()
		return apierr.New("Console not found", 404)
	}
	c := s.consoles[at]
	s.mu.Unlock()
	s.dropConsole(c)
	return nil
}

func (s *fwdState) dropConsole(c *fwdConsole) {
	s.mu.Lock()
	s.consoles = slices.DeleteFunc(s.consoles, func(other *fwdConsole) bool { return other == c })
	f := c.forward
	s.mu.Unlock()
	c.embed.close()
	if !f.keep {
		_ = s.stop(context.Background(), f.id)
	}
}

// closeConsolesOf closes the consoles behind a forward the user stopped.
func (s *fwdState) closeConsolesOf(forwardID string) {
	s.mu.Lock()
	var closing []*fwdConsole
	s.consoles = slices.DeleteFunc(s.consoles, func(c *fwdConsole) bool {
		if c.forward.id != forwardID {
			return false
		}
		closing = append(closing, c)
		return true
	})
	s.mu.Unlock()
	for _, c := range closing {
		c.embed.close()
	}
}
