package forwards

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/HosHaggag/rubban/internal/procutil"
)

// consoles.json keeps the port each console was shown on, so that it is shown there again after a
// restart of Rubban: the port is part of the origin the browser keeps the console's login and
// settings under. A console is known there by a digest of the server behind its context, its
// namespace, its service and its port, never by the context's name, which can move.

// savedConsole is one entry. Used orders them: the file keeps the consolesKept used last.
type savedConsole struct {
	Port int       `json:"port"`
	Used time.Time `json:"used"`
}

const consolesKept = 200

func consoleDigest(server string, spec Spec) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %q %q %d", server, spec.Namespace, spec.Resource, spec.Name, spec.RemotePort))
	return hex.EncodeToString(sum[:16])
}

func (s *fwdState) consolesPath() string { return filepath.Join(s.b.DataDir(), "consoles.json") }

// savedConsoles reads the file; without one that can be read every console gets a new port.
func (s *fwdState) savedConsoles() map[string]savedConsole {
	saved := map[string]savedConsole{}
	data, err := os.ReadFile(s.consolesPath())
	if err == nil {
		err = json.Unmarshal(data, &saved)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.b.Logger().Warn("Could not read the ports of the consoles: "+err.Error(), nil)
		return map[string]savedConsole{}
	}
	if saved == nil { // the file holds null
		return map[string]savedConsole{}
	}
	return saved
}

// listenForConsole listens on the port the console had last when that is free, else on a free one
// that no other console had: what a console's page kept in the browser is found by whatever is
// served from the same port.
func (s *fwdState) listenForConsole(c *fwdConsole) (net.Listener, error) {
	saved := s.savedConsoles()
	digest := consoleDigest(c.server, c.spec.Spec)
	if last := saved[digest].Port; c.server != "" && last >= 1024 && last <= 65535 {
		if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", last)); err == nil {
			return ln, nil
		}
	}
	others := map[int]bool{}
	for _, item := range saved {
		others[item.Port] = true
	}
	var passed []net.Listener // kept open meanwhile, so that the system names other ports
	defer func() {
		for _, ln := range passed {
			_ = ln.Close()
		}
	}()
	for {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil || !others[ln.Addr().(*net.TCPAddr).Port] {
			return ln, err
		}
		passed = append(passed, ln)
	}
}

// rememberConsole writes the console's port to the file. A failure is logged: the console works, and
// has to sign in again after the next start of Rubban.
func (s *fwdState) rememberConsole(c *fwdConsole) {
	if c.server == "" || c.server == "gone" {
		return // which cluster this is was not known when it was opened
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	saved := s.savedConsoles()
	digest := consoleDigest(c.server, c.spec.Spec)
	s.mu.Lock()
	// The same service shown by other rules has the port already.
	taken := slices.ContainsFunc(s.consoles, func(other *fwdConsole) bool { return other != c && other.embed.port == saved[digest].Port })
	s.mu.Unlock()
	if taken {
		return
	}
	saved[digest] = savedConsole{Port: c.embed.port, Used: time.Now().UTC().Truncate(time.Second)}
	if len(saved) > consolesKept {
		digests := make([]string, 0, len(saved))
		for d := range saved {
			digests = append(digests, d)
		}
		slices.SortFunc(digests, func(a, b string) int {
			if byAge := saved[b].Used.Compare(saved[a].Used); byAge != 0 {
				return byAge
			}
			return strings.Compare(a, b)
		})
		for _, d := range digests[consolesKept:] {
			delete(saved, d)
		}
	}
	data, err := json.MarshalIndent(saved, "", "  ")
	if err == nil {
		if err = os.MkdirAll(s.b.DataDir(), 0o700); err == nil {
			err = procutil.WriteFileAtomic(s.consolesPath(), data, 0o600, 8)
		}
	}
	if err != nil {
		s.b.Logger().Warn("Could not save the port of a console: "+err.Error(), nil)
	}
}
