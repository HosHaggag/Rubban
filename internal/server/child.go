package server

import (
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/procutil"
)

// Child processes are long-running kubectl commands whose output a feature reads as it arrives
// (port forwards, log readers). They are tracked so Close kills them.

// ChildHooks receive what a spawned child does. Output is called for every chunk of stdout and
// stderr; Exited is called once, after the output has ended.
type ChildHooks struct {
	Output func(chunk string)
	Exited func(code int)
}

// ChildProc is a running child process.
type ChildProc interface{ Kill() }

// ChildSpawner starts a child process. Feature tests inject one to fake kubectl.
type ChildSpawner func(command string, args, env []string, hooks ChildHooks) (ChildProc, error)

type execChild struct {
	proc   *os.Process
	once   sync.Once
	exited atomic.Bool
}

// Kill ends the child and what it started. It does nothing once the child has exited: a feature may
// keep a finished child for hours, and its process number can belong to another program by then.
func (c *execChild) Kill() {
	if !c.exited.Load() {
		c.once.Do(func() { procutil.Kill(c.proc) })
	}
}

// SpawnChild is the real spawner: no shell, own process group, tracked so Backend.Close kills it.
func (b *Backend) SpawnChild(command string, args, env []string, hooks ChildHooks) (ChildProc, error) {
	if b.IsClosed() {
		return nil, apierr.New("Backend is closed", 503)
	}
	for _, a := range append([]string{command}, args...) {
		if strings.ContainsRune(a, 0) {
			return nil, apierr.Bad("Invalid process arguments")
		}
	}
	cmd := exec.Command(command, args...)
	procutil.Configure(cmd)
	cmd.Env = env
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	b.procs.add(cmd.Process)
	child := &execChild{proc: cmd.Process}
	var readers sync.WaitGroup
	for _, stream := range []interface{ Read([]byte) (int, error) }{stdout, stderr} {
		readers.Add(1)
		go func() {
			defer readers.Done()
			buf := make([]byte, 4096)
			for {
				n, err := stream.Read(buf)
				if n > 0 {
					hooks.Output(string(buf[:n]))
				}
				if err != nil {
					return
				}
			}
		}()
	}
	go func() {
		readers.Wait()
		code := 0
		if err := cmd.Wait(); err != nil {
			code = -1
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			}
		}
		child.exited.Store(true)
		b.procs.remove(cmd.Process)
		hooks.Exited(code)
	}()
	return child, nil
}
