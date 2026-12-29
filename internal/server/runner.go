package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/procutil"
)

const (
	outputLimit     = 12 * 1024 * 1024
	listOutputLimit = 64 * 1024 * 1024
	maxTimeout      = time.Hour
)

// RunOptions configures one command invocation.
type RunOptions struct {
	Timeout   time.Duration // default 60 s, max 1 h
	MaxBytes  int           // combined stdout+stderr cap, default 12 MiB, max 64 MiB
	AllowExit []int         // default {0}
	Input     string        // written to stdin, which is then closed
	Env       []string      // nil means the backend's kubectl environment
	Dir       string
}

// Result is the outcome of a finished command.
type Result struct {
	Stdout string
	Stderr string
	Code   int
}

// CommandRunner executes a program. The default implementation spawns a process; tests inject a fake.
type CommandRunner func(ctx context.Context, command string, args []string, opts RunOptions) (Result, error)

// processes tracks every child the backend started so Close can end them.
type processes struct {
	mu   sync.Mutex
	set  map[*os.Process]struct{}
	done bool
}

func (p *processes) add(proc *os.Process) {
	p.mu.Lock()
	if p.done {
		p.mu.Unlock()
		// Close has already ended the others: a child that started while it ran must not outlive it.
		// (Kill may start taskkill on Windows, so not under the lock.)
		procutil.Kill(proc)
		return
	}
	if p.set == nil {
		p.set = map[*os.Process]struct{}{}
	}
	p.set[proc] = struct{}{}
	p.mu.Unlock()
}

func (p *processes) remove(proc *os.Process) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.set, proc)
}

// track registers a child so Close can end it and returns the function that forgets it.
func (p *processes) track(proc *os.Process) func() {
	p.add(proc)
	return func() { p.remove(proc) }
}

func (p *processes) killAll() {
	p.mu.Lock()
	all := make([]*os.Process, 0, len(p.set))
	for proc := range p.set {
		all = append(all, proc)
	}
	p.set = nil
	p.done = true
	p.mu.Unlock()
	for _, proc := range all {
		procutil.Kill(proc)
	}
}

// limitedBuffer collects output and refuses to grow past max.
type limitedBuffer struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	max      int64
	exceeded atomic.Bool
	shared   *atomic.Int64 // combined size of stdout and stderr
	onLimit  func()
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.shared.Add(int64(len(p))) > l.max {
		if l.exceeded.CompareAndSwap(false, true) && l.onLimit != nil {
			go l.onLimit()
		}
		return len(p), nil
	}
	l.buf.Write(p)
	return len(p), nil
}

func (b *Backend) execRunner(ctx context.Context, command string, args []string, opts RunOptions) (Result, error) {
	cmd := exec.Command(command, args...)
	procutil.Configure(cmd)
	cmd.Env = opts.Env
	cmd.Dir = opts.Dir
	cmd.Stdin = strings.NewReader(opts.Input)
	var total atomic.Int64
	var once sync.Once
	kill := func() { once.Do(func() { procutil.Kill(cmd.Process) }) }
	out := &limitedBuffer{max: int64(opts.MaxBytes), shared: &total, onLimit: kill}
	errb := &limitedBuffer{max: int64(opts.MaxBytes), shared: &total, onLimit: kill}
	cmd.Stdout = out
	cmd.Stderr = errb
	if err := cmd.Start(); err != nil {
		return Result{}, apierr.New(fmt.Sprintf("Unable to start %s: %s", filepath.Base(command), err.Error()), 503)
	}
	b.procs.add(cmd.Process)
	defer b.procs.remove(cmd.Process)
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	select {
	case err := <-waited:
		if out.exceeded.Load() || errb.exceeded.Load() {
			return Result{}, apierr.New("Command output exceeded the configured limit", 502)
		}
		code := 0
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
			} else {
				return Result{}, apierr.New(fmt.Sprintf("Unable to run %s: %s", filepath.Base(command), err.Error()), 503)
			}
		}
		return Result{Stdout: out.buf.String(), Stderr: errb.buf.String(), Code: code}, nil
	case <-ctx.Done():
		kill()
		<-waited
		return Result{}, ctx.Err()
	}
}

// Run validates arguments, applies timeout and limits, and enforces allowed exit codes.
func (b *Backend) Run(ctx context.Context, command string, args []string, opts RunOptions) (Result, error) {
	if b.IsClosed() {
		return Result{}, apierr.New("Backend is closed", 503)
	}
	if command == "" || strings.ContainsRune(command, 0) {
		return Result{}, apierr.Bad("Invalid process arguments")
	}
	for _, a := range args {
		if strings.ContainsRune(a, 0) {
			return Result{}, apierr.Bad("Invalid process arguments")
		}
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 60 * time.Second
	}
	if opts.Timeout > maxTimeout {
		return Result{}, apierr.Bad("Invalid process timeout")
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = outputLimit
	}
	if opts.MaxBytes > 64*1024*1024 {
		return Result{}, apierr.Bad("Invalid output limit")
	}
	allow := opts.AllowExit
	if allow == nil {
		allow = []int{0}
	}
	if opts.Env == nil {
		opts.Env = b.KubeEnv()
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	defer b.TrackRun(stop)()
	deadline, cancelTimer := context.WithTimeout(ctx, opts.Timeout)
	defer cancelTimer()
	res, err := b.runner(deadline, command, append([]string(nil), args...), opts)
	if err != nil {
		var p *apierr.Problem
		if errors.As(err, &p) {
			return Result{}, err
		}
		if ctx.Err() != nil {
			return Result{}, apierr.New("Command canceled", 499)
		}
		if deadline.Err() != nil {
			return Result{}, apierr.New(fmt.Sprintf("Command timed out after %d ms", opts.Timeout.Milliseconds()), 504)
		}
		return Result{}, apierr.New(fmt.Sprintf("Unable to start %s: %s", filepath.Base(command), err.Error()), 503)
	}
	if len(res.Stdout)+len(res.Stderr) > opts.MaxBytes {
		return Result{}, apierr.New("Command output exceeded the configured limit", 502)
	}
	ok := false
	for _, c := range allow {
		if c == res.Code {
			ok = true
		}
	}
	if !ok {
		detail := strings.TrimSpace(res.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(res.Stdout)
		}
		if r := []rune(detail); len(r) > 5000 {
			detail = string(r[:5000])
		}
		msg := fmt.Sprintf("%s exited with code %d", filepath.Base(command), res.Code)
		if detail != "" {
			msg += ": " + detail
		}
		if promptedRE.MatchString(res.Stdout) || promptedRE.MatchString(res.Stderr) {
			msg = noCredentials(contextOfArgs(args))
		}
		p := apierr.New(msg, 502)
		if failure, ok := classifyAuthFailure(detail); ok {
			p.Code, p.Plugin = "credentials", failure.Plugin
			b.noteAuthFailure(contextOfArgs(args), authFailure{Kind: failure.Kind, Plugin: failure.Plugin, Message: apierr.FirstLine(detail)})
		}
		return res, &RunError{Problem: p, Result: res}
	}
	return res, nil
}

// RunError is a 502 for a non-zero exit that still exposes the captured output.
type RunError struct {
	*apierr.Problem
	Result Result
}

func (e *RunError) Unwrap() error { return e.Problem }

var _ io.Writer = (*limitedBuffer)(nil)
