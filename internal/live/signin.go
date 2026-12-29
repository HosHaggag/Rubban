package live

import "sync"

// signIns knows the contexts whose credentials stopped working. Every request to such a cluster runs
// the credential plugin again (a gcloud start each time, or a browser window), so one watch of the
// context goes on trying and the others wait until a request has worked, or until the user signed in.
type signIns struct {
	mu sync.Mutex
	// waiting holds the contexts that wait for a sign-in and the watch that tries (nil: the next one that
	// asks takes over).
	waiting map[string]*ResourceWatch
}

// probes reports whether w is the watch that goes on trying for its context.
func (s *signIns) probes(w *ResourceWatch) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.waiting[w.context] == nil {
		if s.waiting == nil {
			s.waiting = map[string]*ResourceWatch{}
		}
		s.waiting[w.context] = w
	}
	return s.waiting[w.context] == w
}

// leave lets another watch try: w stopped, or fails for another reason now.
func (s *signIns) leave(w *ResourceWatch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.waiting[w.context] == w {
		s.waiting[w.context] = nil
	}
}

// waitForSignIn pauses a watch whose credentials failed until its next try is due: soon at first and
// once a minute in the end for the one that tries, when the credentials work again for the others.
func (w *ResourceWatch) waitForSignIn(attempt int) {
	for !w.signIns.probes(w) {
		if !w.backOff(w.tm.SignInProbe) {
			return
		}
	}
	w.backOff(backoff(attempt, w.tm.SignInProbe))
}

// done ends the wait of a context; it reports whether there was one.
func (s *signIns) done(kubeContext string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, waited := s.waiting[kubeContext]
	delete(s.waiting, kubeContext)
	return waited
}

// answered is called for every request a cluster has answered as asked: the credentials work, so the
// watches that wait for a sign-in go on.
func (l *Live) answered(kubeContext string) {
	l.works(kubeContext)
	if l.signIns.done(kubeContext) {
		l.wake(kubeContext)
	}
}

// wake lets the watches of a context that sit out a retry delay try again now.
func (l *Live) wake(kubeContext string) {
	for _, w := range l.watchesOf(kubeContext) {
		w.wake()
	}
}

func (l *Live) watchesOf(kubeContext string) []*ResourceWatch {
	l.mu.Lock()
	defer l.mu.Unlock()
	var watches []*ResourceWatch
	for _, w := range l.watches {
		if w.context == kubeContext {
			watches = append(watches, w)
		}
	}
	return watches
}
