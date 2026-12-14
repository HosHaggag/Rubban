package logs

import (
	"sync"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/server"
)

// The fake child spawner the log-stream tests use; the forwards and rabbitmq packages have their own copies.
// fwdFakeChild stands in for one `kubectl port-forward` process.
type fwdFakeChild struct {
	args      []string
	hooks     server.ChildHooks
	mu        sync.Mutex
	killed    bool
	killCalls int
}

func (c *fwdFakeChild) Kill() {
	c.mu.Lock()
	c.killCalls++
	already := c.killed
	c.killed = true
	c.mu.Unlock()
	if !already {
		go c.hooks.Exited(-1)
	}
}

func (c *fwdFakeChild) wasKilled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.killed
}

// say writes to the child's stdout.
func (c *fwdFakeChild) say(text string) { c.hooks.Output(text) }

// exit ends the child on its own, as kubectl does when the connection to the pod is lost.
func (c *fwdFakeChild) exit(code int) { c.hooks.Exited(code) }

// fwdFakeSpawner records every child the forward code starts.
type fwdFakeSpawner struct {
	mu       sync.Mutex
	children []*fwdFakeChild
	command  string
}

func (s *fwdFakeSpawner) spawn(command string, args, env []string, hooks server.ChildHooks) (server.ChildProc, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	child := &fwdFakeChild{args: args, hooks: hooks}
	s.children = append(s.children, child)
	s.command = command
	return child, nil
}

func (s *fwdFakeSpawner) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.children)
}

func (s *fwdFakeSpawner) child(i int) *fwdFakeChild {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.children[i]
}

// fwdWaitFor polls a condition for up to three seconds.
func fwdWaitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
