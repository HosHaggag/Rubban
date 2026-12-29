package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func sha(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// chunkReader returns the payload in fixed-size pieces so progress callbacks fire many times.
type chunkReader struct {
	data  []byte
	chunk int
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if len(c.data) == 0 {
		return 0, io.EOF
	}
	n := c.chunk
	if n > len(c.data) {
		n = len(c.data)
	}
	if n > len(p) {
		n = len(p)
	}
	copy(p, c.data[:n])
	c.data = c.data[n:]
	return n, nil
}

type harness struct {
	t        *testing.T
	u        *Updater
	dataDir  string
	name     string
	payload  []byte
	latest   string
	manifest map[string]any

	mu        sync.Mutex
	requests  []*http.Request
	states    []State
	spawned   [][]string
	quit      int
	failCheck bool
	tamper    bool
	chunk     int
	redirect  string // when set, the download first redirects here
	timers    []timer
	prefs     map[string]any

	// Release signing: the manifest is served signed by priv unless one of these is set.
	priv        ed25519.PrivateKey
	unsigned    bool   // no latest.json.sig at all
	badSig      bool   // a signature over different bytes
	wrongKey    bool   // a signature by a key the updater does not trust
	sigRedirect string // when set, latest.json.sig first redirects here
	hugeSig     bool   // a .sig larger than MaxSignatureSize
}

type timer struct {
	d       time.Duration
	f       func()
	stopped *bool
}

type opts struct {
	version  string
	latest   string
	payload  []byte
	tamper   bool
	packaged *bool
	platform string
	env      map[string]string
	exec     string
	tempDir  string
	// installed marks a build put in place by the Windows installer; withSetup adds the release's
	// Setup.exe to the manifest.
	installed, withSetup bool
	// noKeys builds the updater with an empty trusted key list.
	noKeys bool
}

func setup(t *testing.T, o opts) *harness {
	t.Helper()
	if o.version == "" {
		o.version = "0.10.0"
	}
	if o.latest == "" {
		o.latest = "0.11.0"
	}
	if o.payload == nil {
		o.payload = []byte("zip-bytes")
	}
	if o.platform == "" {
		o.platform = "win32"
	}
	packaged := true
	if o.packaged != nil {
		packaged = *o.packaged
	}
	h := &harness{t: t, dataDir: t.TempDir(), payload: o.payload, latest: o.latest, tamper: o.tamper, chunk: 3}
	h.name = "Rubban-" + o.latest + "-Windows-x64.zip"
	key := o.platform + "-x64"
	h.manifest = map[string]any{"version": o.latest, "notes": "- better", "assets": map[string]any{key: map[string]any{"name": h.name, "sha256": sha(o.payload), "size": len(o.payload)}}}
	if o.withSetup {
		h.manifest["assets"].(map[string]any)[key+"-setup"] = map[string]any{"name": "Rubban-" + o.latest + "-Setup.exe", "sha256": sha(o.payload), "size": len(o.payload)}
		if o.installed {
			h.name = "Rubban-" + o.latest + "-Setup.exe"
		}
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	h.priv = priv
	trusted := []ed25519.PublicKey{pub}
	if o.noKeys {
		trusted = []ed25519.PublicKey{}
	}
	client := &http.Client{Transport: roundTrip(h.serve)}
	exe := o.exec
	if exe == "" {
		exe = filepath.Join(h.dataDir, "Rubban", "Rubban.exe")
	}
	tempDir := o.tempDir
	if tempDir == "" {
		tempDir = filepath.Join(os.TempDir(), "not-the-data-dir")
	}
	env := o.env
	h.u = New(Config{
		DataDir: h.dataDir, CurrentVersion: o.version, IsPackaged: packaged, Installed: o.installed, Platform: o.platform, Arch: "x64",
		ExecPath: exe, TempDir: tempDir, PID: 4242, HTTPClient: client, TrustedKeys: trusted,
		Env:     func(k string) string { return env[k] },
		OnState: func(s State) { h.mu.Lock(); h.states = append(h.states, s); h.mu.Unlock() },
		Spawn:   func(c string, a []string) error { h.spawned = append(h.spawned, append([]string{c}, a...)); return nil },
		Quit:    func() { h.quit++ },
		GetPreferences: func(context.Context) (map[string]any, error) {
			return h.prefs, nil
		},
		AfterFunc: func(d time.Duration, f func()) func() {
			stopped := false
			h.timers = append(h.timers, timer{d, f, &stopped})
			return func() { stopped = true }
		},
	})
	return h
}

func (h *harness) serve(r *http.Request) (*http.Response, error) {
	h.mu.Lock()
	h.requests = append(h.requests, r)
	h.mu.Unlock()
	resp := func(status int, body io.Reader, hdr http.Header) (*http.Response, error) {
		if hdr == nil {
			hdr = http.Header{}
		}
		return &http.Response{StatusCode: status, Header: hdr, Body: io.NopCloser(body), Request: r}, nil
	}
	if strings.HasSuffix(r.URL.Path, "/latest.json") {
		if h.failCheck {
			return resp(500, strings.NewReader("boom"), nil)
		}
		data, _ := json.Marshal(h.manifest)
		return resp(200, bytes.NewReader(data), nil)
	}
	if strings.HasSuffix(r.URL.Path, "/latest.json.sig") {
		switch {
		case h.unsigned:
			return resp(404, strings.NewReader("Not Found"), nil)
		case h.sigRedirect != "" && r.URL.Host == "github.com":
			return resp(302, strings.NewReader(""), http.Header{"Location": {h.sigRedirect}})
		case h.hugeSig:
			return resp(200, strings.NewReader(strings.Repeat("A", MaxSignatureSize+1)), nil)
		}
		data, _ := json.Marshal(h.manifest)
		priv := h.priv
		if h.wrongKey {
			_, priv, _ = ed25519.GenerateKey(rand.Reader)
		}
		if h.badSig {
			data = append(data, ' ')
		}
		return resp(200, strings.NewReader(Sign(priv, data)), nil)
	}
	if r.URL.Host == "github.com" && h.redirect != "" {
		return resp(302, strings.NewReader(""), http.Header{"Location": {h.redirect}})
	}
	body := h.payload
	if h.tamper {
		body = bytes.Repeat([]byte("X"), len(h.payload))
	}
	return resp(200, &chunkReader{data: append([]byte(nil), body...), chunk: h.chunk}, nil)
}

func (h *harness) zipPath() string { return filepath.Join(h.dataDir, "updates", h.name) }

func (h *harness) readyUpdate() {
	h.t.Helper()
	if st := h.u.Check(context.Background()); st.Status != StatusAvailable {
		h.t.Fatalf("check: %+v", st)
	}
	st, err := h.u.Download(context.Background())
	if err != nil || st.Status != StatusReady {
		h.t.Fatalf("download: %+v %v", st, err)
	}
}

func TestVersionsCompareLikeSemver(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"0.10.7", "0.11.0", -1}, {"0.11.0", "0.11.0", 0}, {"1.0.0", "0.99.99", 1},
		{"1.0.0-rc.1", "1.0.0", -1}, {"1.0.0-rc.2", "1.0.0-rc.10", -1}, {"1.0.0-alpha", "1.0.0-beta", -1},
		{"v1.2.3", "1.2.3", 0}, {"1.0.0-1", "1.0.0-alpha", -1}, {"1.0.0-rc", "1.0.0-rc.1", -1},
		{"99999999999999999999.0.0", "99999999999999999998.0.0", 1},
	} {
		got, err := CompareVersions(c.a, c.b)
		if err != nil || got != c.want {
			t.Errorf("CompareVersions(%q,%q) = %d, %v; want %d", c.a, c.b, got, err, c.want)
		}
	}
	if _, err := CompareVersions("nope", "1.0.0"); err == nil || !strings.Contains(err.Error(), "Invalid version") {
		t.Errorf("expected Invalid version, got %v", err)
	}
}

func TestOnlyGitHubReleaseHostsOverHTTPSAreAllowed(t *testing.T) {
	for url, want := range map[string]bool{
		"https://github.com/a/b/releases/download/v1/x.zip": true,
		"https://objects.githubusercontent.com/x":           true,
		"https://release-assets.githubusercontent.com/x":    true,
		"http://github.com/x":                               false,
		"https://evil.example/x":                            false,
		"https://user:pw@github.com/x":                      false,
		"not a url":                                         false,
	} {
		if got := AllowedURL(url); got != want {
			t.Errorf("AllowedURL(%q) = %v, want %v", url, got, want)
		}
	}
	bad := &Manifest{Version: "1.0.0", Assets: map[string]*manifestAsset{"win32-x64": {Name: "../x.zip", SHA256: strings.Repeat("a", 64), Size: float64(1)}}}
	if _, _, _, err := ValidateManifest(bad, "win32-x64"); err == nil || !strings.Contains(err.Error(), "invalid file") {
		t.Errorf("expected invalid file, got %v", err)
	}
	for _, tc := range []struct {
		a    manifestAsset
		want string
	}{
		{manifestAsset{"Rubban-1.0.0.zip", "xyz", float64(1)}, "invalid checksum"},
		{manifestAsset{"Rubban-1.0.0.zip", strings.Repeat("a", 64), float64(0)}, "invalid size"},
		{manifestAsset{"Rubban-1.0.0.zip", strings.Repeat("a", 64), float64(MaxDownload + 1)}, "invalid size"},
		{manifestAsset{"Rubban-1.0.0.zip", strings.Repeat("a", 64), 1.5}, "invalid size"},
	} {
		a := tc.a
		_, _, _, err := ValidateManifest(&Manifest{Version: "1.0.0", Assets: map[string]*manifestAsset{"k": &a}}, "k")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: got %v, want %s", tc.a, err, tc.want)
		}
	}
	long := &Manifest{Version: "v1.0.0", Notes: strings.Repeat("n", 30000)}
	v, asset, notes, err := ValidateManifest(long, "k")
	if err != nil || v != "1.0.0" || asset != nil || len(notes) != 20000 {
		t.Errorf("long notes: %q %v %d %v", v, asset, len(notes), err)
	}
	if _, _, _, err := ValidateManifest(&Manifest{Version: 5}, "k"); err == nil {
		t.Error("numeric version must be rejected")
	}
}

func TestNewerManifestMakesUpdateAvailableAndSameVersionIsUpToDate(t *testing.T) {
	h := setup(t, opts{})
	if st := h.u.Check(context.Background()); st.Status != StatusAvailable || st.Latest != "0.11.0" || st.Notes != "- better" {
		t.Fatalf("state %+v", st)
	}
	r := h.requests[0]
	if r.URL.String() != "https://github.com/HosHaggag/Rubban/releases/latest/download/latest.json" {
		t.Errorf("url %s", r.URL)
	}
	if ua := r.Header.Get("User-Agent"); !strings.HasPrefix(ua, "Rubban/") {
		t.Errorf("user agent %q", ua)
	}
	saved, _ := os.ReadFile(filepath.Join(h.dataDir, "update-state.json"))
	if !strings.Contains(string(saved), `"latest": "0.11.0"`) {
		t.Errorf("update-state.json: %s", saved)
	}
	same := setup(t, opts{version: "0.11.0"})
	if st := same.u.Check(context.Background()); st.Status != StatusUpToDate {
		t.Errorf("state %+v", st)
	}
	missing := setup(t, opts{platform: "darwin"})
	missing.u.cfg.Platform = "linux"
	missing.u.key = "linux-x64"
	if st := missing.u.Check(context.Background()); st.Status != StatusError || !strings.Contains(st.Error, "no download for linux-x64") {
		t.Errorf("state %+v", st)
	}
}

func TestDownloadVerifiesChecksum(t *testing.T) {
	good := setup(t, opts{})
	good.readyUpdate()
	if data, err := os.ReadFile(good.zipPath()); err != nil || string(data) != "zip-bytes" {
		t.Fatalf("zip: %q %v", data, err)
	}
	if _, err := os.Stat(good.zipPath() + ".part"); !os.IsNotExist(err) {
		t.Error("partial file left behind")
	}
	if !strings.HasSuffix(good.requests[1].URL.Path, "/releases/latest/download/latest.json.sig") {
		t.Errorf("signature url %s", good.requests[1].URL)
	}
	if !strings.HasSuffix(good.requests[2].URL.Path, "/releases/download/v0.11.0/Rubban-0.11.0-Windows-x64.zip") {
		t.Errorf("download url %s", good.requests[2].URL)
	}
	if st, _ := os.Stat(good.zipPath()); st.Mode().Perm()&0o077 != 0 && runtime.GOOS != "windows" {
		t.Errorf("mode %v", st.Mode())
	}

	bad := setup(t, opts{tamper: true})
	bad.u.Check(context.Background())
	st, err := bad.u.Download(context.Background())
	if err != nil || st.Status != StatusError || !strings.Contains(st.Error, "checksum") {
		t.Fatalf("state %+v %v", st, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(bad.dataDir, "updates")); len(entries) != 0 {
		t.Errorf("updates not empty: %v", entries)
	}
}

// Nobody waits for the answer to a download, so every failure has to reach the state the page shows.
func TestADownloadThatCannotBeStoredSaysSo(t *testing.T) {
	h := setup(t, opts{})
	h.u.Check(context.Background())
	if err := os.WriteFile(filepath.Join(h.dataDir, "updates"), []byte("a file where the folder goes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st, _ := h.u.Download(context.Background()); st.Status != StatusError || st.Error == "" {
		t.Errorf("state %+v", st)
	}
}

func TestDownloadRejectsOversizeAndShortBodiesAndOtherFilesAreRemoved(t *testing.T) {
	h := setup(t, opts{})
	h.u.Check(context.Background())
	h.payload = append(h.payload, bytes.Repeat([]byte("y"), 2000)...) // longer than size+1024
	if st, _ := h.u.Download(context.Background()); !strings.Contains(st.Error, "larger than expected") {
		t.Errorf("state %+v", st)
	}
	h2 := setup(t, opts{})
	h2.u.Check(context.Background())
	h2.payload = h2.payload[:4]
	if st, _ := h2.u.Download(context.Background()); !strings.Contains(st.Error, "incomplete") {
		t.Errorf("state %+v", st)
	}
	h3 := setup(t, opts{})
	updates := filepath.Join(h3.dataDir, "updates")
	_ = os.MkdirAll(filepath.Join(updates, "old-dir"), 0o755)
	_ = os.WriteFile(filepath.Join(updates, "Rubban-0.9.0.zip"), []byte("old"), 0o600)
	_ = os.WriteFile(filepath.Join(updates, "result.json"), []byte("{}"), 0o600)
	h3.readyUpdate()
	var names []string
	entries, _ := os.ReadDir(updates)
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != h3.name+",result.json" {
		t.Errorf("updates contains %v", names)
	}
}

func TestDownloadFollowsGitHubRedirectsOnly(t *testing.T) {
	h := setup(t, opts{})
	h.redirect = "https://objects.githubusercontent.com/blob/abc"
	h.readyUpdate()
	if got := h.requests[len(h.requests)-1].URL.Host; got != "objects.githubusercontent.com" {
		t.Errorf("last host %s", got)
	}
	evil := setup(t, opts{})
	evil.redirect = "https://evil.example/x.zip"
	evil.u.Check(context.Background())
	st, _ := evil.u.Download(context.Background())
	if st.Status != StatusError || !strings.Contains(st.Error, "Blocked download from evil.example") {
		t.Errorf("state %+v", st)
	}
	for _, r := range evil.requests {
		if r.URL.Host == "evil.example" {
			t.Error("request reached the blocked host")
		}
	}
}

func TestInstallHandsOverToDetachedHelperAndQuits(t *testing.T) {
	no := false
	source := setup(t, opts{packaged: &no})
	if st := source.u.Check(context.Background()); !st.Disabled {
		t.Error("source runs must be disabled")
	}
	if _, err := source.u.Install(); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Errorf("install: %v", err)
	}
	if _, err := source.u.Download(context.Background()); err == nil {
		t.Error("download must be refused")
	}
	if len(source.requests) != 0 {
		t.Error("a disabled updater must not touch the network")
	}
	envOff := setup(t, opts{env: map[string]string{"RUBBAN_DISABLE_UPDATES": "1"}})
	if !envOff.u.State().Disabled {
		t.Error("RUBBAN_DISABLE_UPDATES=1 must disable")
	}

	ready := setup(t, opts{})
	if _, err := ready.u.Install(); err == nil || !strings.Contains(err.Error(), "not been downloaded") {
		t.Errorf("install: %v", err)
	}
	ready.readyUpdate()
	if _, err := ready.u.Install(); err != nil {
		t.Fatal(err)
	}
	if ready.quit != 1 || len(ready.spawned) != 1 {
		t.Fatalf("quit=%d spawned=%d", ready.quit, len(ready.spawned))
	}
	call := ready.spawned[0]
	if !strings.HasSuffix(call[0], "powershell.exe") {
		t.Errorf("command %s", call[0])
	}
	args := strings.Join(call[1:], "|")
	for _, want := range []string{"-NoProfile|-ExecutionPolicy|Bypass|-WindowStyle|Hidden|-File", "-Zip|" + ready.zipPath(), "-Install|" + filepath.Dir(ready.u.cfg.ExecPath), "-ProcessId|4242", "-Exe|" + ready.u.cfg.ExecPath, "-Version|0.11.0"} {
		if !strings.Contains(args, want) {
			t.Errorf("args %s missing %s", args, want)
		}
	}
	if _, err := os.Stat(filepath.Join(ready.dataDir, "updates", "apply-update.ps1")); err != nil {
		t.Error("helper script not copied")
	}
	if ready.u.State().Status != StatusInstalling {
		t.Errorf("status %s", ready.u.State().Status)
	}
}

func TestInstallOnMacRunsBashWithBundleRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("macOS path layout")
	}
	h := setup(t, opts{platform: "darwin", exec: "/Applications/Rubban.app/Contents/MacOS/Rubban"})
	h.readyUpdate()
	if _, err := h.u.Install(); err != nil {
		t.Fatal(err)
	}
	want := []string{"/bin/bash", filepath.Join(h.dataDir, "updates", "apply-update.sh"), h.zipPath(), "/Applications/Rubban.app", "4242", filepath.Join(h.dataDir, "updates", "result.json"), "0.11.0"}
	if strings.Join(h.spawned[0], "|") != strings.Join(want, "|") {
		t.Errorf("spawned %v\nwant %v", h.spawned[0], want)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(want[1]); st.Mode().Perm() != 0o755 {
			t.Errorf("script mode %v", st.Mode())
		}
	}
}

// The helper moves the bundle aside and deletes it afterwards, so it must be one: for a binary in
// ~/src/github.com/Rubban the folder three levels up is ~/src.
func TestInstallOnMacRefusesAnythingButAnApplicationBundle(t *testing.T) {
	for _, exe := range []string{"/Users/me/src/github.com/Rubban/rubban", "/Users/me/bin/Rubban", "/Users/me/my.app/src/Rubban/rubban"} {
		h := setup(t, opts{platform: "darwin", exec: exe})
		h.readyUpdate()
		if _, err := h.u.Install(); err == nil || !strings.Contains(err.Error(), "Rubban.app") {
			t.Errorf("%s: %v", exe, err)
		}
		if len(h.spawned) != 0 || h.quit != 0 || h.u.State().Status != StatusReady {
			t.Errorf("%s: helper %v, quit %d, status %s", exe, h.spawned, h.quit, h.u.State().Status)
		}
	}
}

func TestInstallRefusesVolumesAndTempAndStartFailureKeepsReady(t *testing.T) {
	vol := setup(t, opts{platform: "darwin", exec: "/Volumes/Rubban/Rubban.app/Contents/MacOS/Rubban"})
	vol.readyUpdate()
	if _, err := vol.u.Install(); err == nil || !strings.Contains(err.Error(), "mounted disk") {
		t.Errorf("install: %v", err)
	}
	if vol.quit != 0 || len(vol.spawned) != 0 {
		t.Error("must not spawn or quit")
	}

	h := setup(t, opts{})
	h.readyUpdate()
	h.u.cfg.Spawn = func(string, []string) error { return errors.New("no powershell") }
	if _, err := h.u.Install(); err == nil || !strings.Contains(err.Error(), "could not be started") {
		t.Errorf("install: %v", err)
	}
	if h.quit != 0 || h.u.State().Status != StatusReady {
		t.Errorf("quit=%d status=%s", h.quit, h.u.State().Status)
	}
}

// A4: both sides of the temp-folder comparison go through EvalSymlinks (macOS /var vs /private/var).
func TestInstallComparesResolvedPathsA4(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	root := t.TempDir()
	real := filepath.Join(root, "real")
	link := filepath.Join(root, "link")
	if err := os.MkdirAll(filepath.Join(real, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(real, "app", "Rubban") // does not need to exist
	for name, c := range map[string]struct{ exec, temp string }{
		"exe real, temp via link": {exe, link},
		"exe via link, temp real": {filepath.Join(link, "app", "Rubban"), real},
		"both via link":           {filepath.Join(link, "app", "Rubban"), link},
	} {
		h := setup(t, opts{platform: "linux", exec: c.exec, tempDir: c.temp})
		h.readyUpdate()
		if _, err := h.u.Install(); err == nil || !strings.Contains(err.Error(), "temporary folder") {
			t.Errorf("%s: expected refusal, got %v", name, err)
		}
	}
	// A sibling whose name merely starts with the temp folder's name is not "inside" it.
	h := setup(t, opts{platform: "linux", exec: filepath.Join(root, "real-sibling", "Rubban.app", "Contents", "MacOS", "Rubban"), tempDir: real})
	h.readyUpdate()
	if _, err := h.u.Install(); err != nil {
		t.Errorf("sibling folder refused: %v", err)
	}
}

// A3: a zip that changed on disk since it was verified is never reported as ready or installed.
func TestZipIsRehashedBeforeReadyAndInstallA3(t *testing.T) {
	h := setup(t, opts{})
	h.readyUpdate()
	// Same size, different content.
	if err := os.WriteFile(h.zipPath(), bytes.Repeat([]byte("Z"), len(h.payload)), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := h.u.Install()
	if err == nil || !strings.Contains(err.Error(), "failed verification") {
		t.Fatalf("install: %v", err)
	}
	if h.quit != 0 || len(h.spawned) != 0 {
		t.Error("tampered zip must not be installed")
	}
	if _, statErr := os.Stat(h.zipPath()); !os.IsNotExist(statErr) {
		t.Error("tampered zip should be deleted")
	}
	if st := h.u.State(); st.Status != StatusAvailable {
		t.Errorf("status %s", st.Status)
	}

	// check(): an existing but wrong file means "available", and a good file means "ready".
	h2 := setup(t, opts{})
	_ = os.MkdirAll(filepath.Join(h2.dataDir, "updates"), 0o755)
	_ = os.WriteFile(h2.zipPath(), []byte("planted"), 0o600)
	if st := h2.u.Check(context.Background()); st.Status != StatusAvailable || st.Progress != 0 {
		t.Errorf("planted file: %+v", st)
	}
	if _, err := os.Stat(h2.zipPath()); !os.IsNotExist(err) {
		t.Error("planted zip should be deleted")
	}
	h3 := setup(t, opts{})
	_ = os.MkdirAll(filepath.Join(h3.dataDir, "updates"), 0o755)
	_ = os.WriteFile(h3.zipPath(), h3.payload, 0o600)
	if st := h3.u.Check(context.Background()); st.Status != StatusReady || st.Progress != 1 {
		t.Errorf("verified file: %+v", st)
	}
}

// A22: a failed periodic check keeps `ready` while the verified zip is on disk.
func TestFailedCheckKeepsReadyA22(t *testing.T) {
	h := setup(t, opts{})
	h.readyUpdate()
	h.failCheck = true
	st := h.u.Check(context.Background())
	if st.Status != StatusReady || st.Error != "" || !strings.Contains(st.CheckError, "500") {
		t.Fatalf("state %+v", st)
	}
	if _, err := h.u.Install(); err != nil {
		t.Errorf("install after failed check: %v", err)
	}
	// Without a ready download the failure is a normal error.
	plain := setup(t, opts{})
	plain.failCheck = true
	if st := plain.u.Check(context.Background()); st.Status != StatusError || !strings.Contains(st.Error, "500") {
		t.Errorf("state %+v", st)
	}
	// If the zip is gone the error shows.
	gone := setup(t, opts{})
	gone.readyUpdate()
	_ = os.Remove(gone.zipPath())
	gone.failCheck = true
	if st := gone.u.Check(context.Background()); st.Status != StatusError {
		t.Errorf("state %+v", st)
	}
}

// The page shows "Update problem" for an error while a newer version is known. A build that is up to date
// knows of none, so a later check that fails (a laptop off the network) is not an update problem.
func TestAFailedCheckOfAnUpToDateBuildNamesNoVersion(t *testing.T) {
	for _, latest := range []string{"0.11.0", "0.10.9"} { // the running release, and one rolled back since
		h := setup(t, opts{version: "0.11.0", latest: latest})
		if st := h.u.Check(context.Background()); st.Status != StatusUpToDate || st.Latest != "" {
			t.Errorf("%s published: %+v", latest, st)
		}
		h.failCheck = true
		if st := h.u.Check(context.Background()); st.Status != StatusError || st.Error == "" || st.Latest != "" {
			t.Errorf("%s published, then a failed check: %+v", latest, st)
		}
	}
	// With a newer version known, the failure still names it.
	newer := setup(t, opts{})
	newer.u.Check(context.Background())
	newer.failCheck = true
	if st := newer.u.Check(context.Background()); st.Status != StatusError || st.Latest != "0.11.0" {
		t.Errorf("newer version known: %+v", st)
	}
}

// A25: progress is emitted only when the whole percentage changes.
func TestProgressEmittedOnWholePercentChangesA25(t *testing.T) {
	payload := bytes.Repeat([]byte("p"), 100000)
	h := setup(t, opts{payload: payload})
	h.chunk = 10 // 10000 reads
	h.u.Check(context.Background())
	h.mu.Lock()
	h.states = nil
	h.mu.Unlock()
	if st, err := h.u.Download(context.Background()); err != nil || st.Status != StatusReady {
		t.Fatalf("%+v %v", st, err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	last := -1
	downloading := 0
	for _, s := range h.states {
		if s.Status != StatusDownloading {
			continue
		}
		downloading++
		pct := int(s.Progress*100 + 0.5)
		if pct <= last && downloading > 1 {
			t.Fatalf("percentage did not advance: %d after %d", pct, last)
		}
		last = pct
	}
	if downloading > 101 || downloading < 50 {
		t.Errorf("%d downloading emissions for 10000 chunks", downloading)
	}
	if last != 99 {
		t.Errorf("last progress %d%%", last)
	}
}

func TestResultLeftByHelperIsReportedOnce(t *testing.T) {
	h := setup(t, opts{})
	updates := filepath.Join(h.dataDir, "updates")
	_ = os.MkdirAll(updates, 0o755)
	_ = os.WriteFile(filepath.Join(updates, "result.json"), append([]byte("\xef\xbb\xbf"), `{"ok":true,"version":"0.11.0"}`...), 0o600)
	h.u.Start()
	h.u.Stop()
	want := Result{OK: true, Version: "0.11.0"}
	if got := h.u.State().Result; got == nil || *got != want {
		t.Errorf("result %+v", got)
	}
	if _, err := os.Stat(filepath.Join(updates, "result.json")); !os.IsNotExist(err) {
		t.Error("result.json should be deleted")
	}
	h.u.DismissResult()
	if h.u.State().Result != nil {
		t.Error("dismiss should clear the result")
	}
	failed := setup(t, opts{})
	_ = os.MkdirAll(filepath.Join(failed.dataDir, "updates"), 0o755)
	_ = os.WriteFile(filepath.Join(failed.dataDir, "updates", "result.json"), []byte(`{"ok":false,"version":"0.11.1","error":"boom","installedTo":"/x"}`), 0o600)
	failed.u.Start()
	failed.u.Stop()
	if got := failed.u.State().Result; got == nil || got.OK || got.Error != "boom" || got.InstalledTo != "/x" {
		t.Errorf("result %+v", got)
	}
}

func TestStartSchedulesChecksHonouringPreferences(t *testing.T) {
	h := setup(t, opts{})
	_ = os.WriteFile(filepath.Join(h.dataDir, "update-state.json"), []byte(`{"lastCheck":"2026-01-01T00:00:00.000Z"}`), 0o600)
	h.u.Start()
	if got := h.u.State().LastCheck; got != "2026-01-01T00:00:00.000Z" {
		t.Errorf("lastCheck %q", got)
	}
	if len(h.timers) != 2 || h.timers[0].d != 20*time.Second || h.timers[1].d != 6*time.Hour {
		t.Fatalf("timers %+v", h.timers)
	}
	h.timers[0].f()
	if st := h.u.State(); st.Status != StatusAvailable {
		t.Errorf("first check: %+v", st)
	}
	n := len(h.requests)
	h.prefs = map[string]any{"updates": map[string]any{"auto": false}}
	h.timers[1].f() // interval tick re-arms and runs, but auto is off
	if len(h.requests) != n {
		t.Error("auto=false must skip the check")
	}
	if len(h.timers) != 3 || h.timers[2].d != 6*time.Hour {
		t.Errorf("interval was not re-armed: %+v", h.timers)
	}
	h.u.Stop()
	for i, tm := range h.timers {
		if !*tm.stopped {
			t.Errorf("timer %d not stopped", i)
		}
	}

	no := false
	off := setup(t, opts{packaged: &no})
	off.u.Start()
	if len(off.timers) != 0 {
		t.Error("a disabled updater must not schedule checks")
	}
}

func TestCheckIsSkippedWhileBusyOrDownloading(t *testing.T) {
	h := setup(t, opts{})
	h.u.Check(context.Background())
	h.u.update(func(s *State) { s.Status = StatusDownloading })
	n := len(h.requests)
	if st := h.u.Check(context.Background()); st.Status != StatusDownloading || len(h.requests) != n {
		t.Errorf("state %+v", st)
	}
}

// ---- Helper scripts ----------------------------------------------------------------------------

func writeZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fakeBuild(t *testing.T, root, label string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "marker.txt"), []byte(label), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeScript(t *testing.T, platform string) string {
	t.Helper()
	name, data := Script(platform)
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func runSh(t *testing.T, script, home string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Env = append(os.Environ(), "HOME="+home, "RUBBAN_NO_START=1")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func needShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("apply-update.sh is for macOS")
	}
	for _, bin := range []string{"bash", "unzip", "sed", "tr"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s is not available", bin)
		}
	}
}

func TestApplyUpdateShReplacesBundleAndWritesResult(t *testing.T) {
	needShell(t)
	work, home := t.TempDir(), t.TempDir()
	script := writeScript(t, "darwin")
	bundle := filepath.Join(work, "apps", "Rubban.app")
	fakeBuild(t, bundle, "old")
	updates := filepath.Join(work, "updates")
	_ = os.MkdirAll(updates, 0o755)
	zipPath := filepath.Join(updates, "Rubban-0.11.0-macOS-arm64.zip")
	writeZip(t, zipPath, map[string]string{"Rubban-0.11.0-macOS-arm64/Rubban.app/marker.txt": "new"})
	result := filepath.Join(updates, "result.json")
	if out, err := runSh(t, script, home, zipPath, bundle, "999999", result, "0.11.0"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got := readFile(t, filepath.Join(bundle, "marker.txt")); got != "new" {
		t.Errorf("marker %q", got)
	}
	if _, err := os.Stat(bundle + ".old"); !os.IsNotExist(err) {
		t.Error("backup left behind")
	}
	var report Result
	if err := json.Unmarshal([]byte(readFile(t, result)), &report); err != nil {
		t.Fatal(err)
	}
	if want := (Result{OK: true, Version: "0.11.0", InstalledTo: bundle}); report != want {
		t.Errorf("report %+v, want %+v", report, want)
	}
	// A zip that is not a zip leaves the old version and reports the error.
	_ = os.WriteFile(zipPath, []byte("not a zip"), 0o644)
	if out, err := runSh(t, script, home, zipPath, bundle, "999999", result, "0.11.1"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	_ = json.Unmarshal([]byte(readFile(t, result)), &report)
	if report.OK || report.Error == "" {
		t.Errorf("report %+v", report)
	}
	if got := readFile(t, filepath.Join(bundle, "marker.txt")); got != "new" {
		t.Errorf("marker %q", got)
	}
}

// A5: installedTo (and version) are escaped like the message, so result.json stays valid JSON.
func TestApplyUpdateShEscapesInstalledToA5(t *testing.T) {
	needShell(t)
	work, home := t.TempDir(), t.TempDir()
	script := writeScript(t, "darwin")
	bundle := filepath.Join(work, `we"ird\dir`, "Rubban.app")
	fakeBuild(t, bundle, "old")
	updates := filepath.Join(work, "updates")
	_ = os.MkdirAll(updates, 0o755)
	zipPath := filepath.Join(updates, "Rubban-0.11.0-macOS-arm64.zip")
	writeZip(t, zipPath, map[string]string{"Rubban.app/marker.txt": "new"})
	result := filepath.Join(updates, "result.json")
	if out, err := runSh(t, script, home, zipPath, bundle, "999999", result, `0.11.0"x`); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var report Result
	if err := json.Unmarshal([]byte(readFile(t, result)), &report); err != nil {
		t.Fatalf("result.json is not valid JSON: %v\n%s", err, readFile(t, result))
	}
	if !report.OK || report.InstalledTo != bundle || report.Version != `0.11.0"x` {
		t.Errorf("report %+v", report)
	}
	// And on the failure path with the same awkward path.
	_ = os.WriteFile(zipPath, []byte("not a zip"), 0o644)
	if out, err := runSh(t, script, home, zipPath, bundle, "999999", result, "0.11.1"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := json.Unmarshal([]byte(readFile(t, result)), &report); err != nil || report.OK || report.InstalledTo != bundle {
		t.Errorf("failure report %+v err=%v", report, err)
	}
}

// The last guard before a folder is moved aside and deleted: whatever it was started with, the helper
// only ever replaces an application bundle.
func TestApplyUpdateShReplacesOnlyAnApplicationBundle(t *testing.T) {
	needShell(t)
	work, home := t.TempDir(), t.TempDir()
	src := filepath.Join(home, "src")
	fakeBuild(t, filepath.Join(src, "github.com", "other-project"), "months of work")
	updates := filepath.Join(work, "updates")
	_ = os.MkdirAll(updates, 0o755)
	zipPath, result := filepath.Join(updates, "Rubban-0.11.0-macOS-arm64.zip"), filepath.Join(updates, "result.json")
	writeZip(t, zipPath, map[string]string{"Rubban.app/marker.txt": "new"})
	if out, err := runSh(t, writeScript(t, "darwin"), home, zipPath, src, "999999", result, "0.11.0"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got := readFile(t, filepath.Join(src, "github.com", "other-project", "marker.txt")); got != "months of work" {
		t.Errorf("marker %q", got)
	}
	var report Result
	if err := json.Unmarshal([]byte(readFile(t, result)), &report); err != nil || report.OK || !strings.Contains(report.Error, "Rubban.app") {
		t.Errorf("report %+v %v", report, err)
	}
}

// installScript is the Install-Rubban.ps1 that every Windows zip carries and the update helper runs.
func installScript(t *testing.T) string {
	t.Helper()
	return readFile(t, filepath.Join("..", "..", "scripts", "Install-Rubban.ps1"))
}

// The two scripts only run on Windows, so what must never come back is checked in their text: the
// install folder was emptied first, and the backup deleted at the end whether or not the restore worked.
func TestWindowsUpdateDeletesNothingBeforeTheNewVersionIsInPlace(t *testing.T) {
	_, data := Script("win32")
	scripts := map[string]string{
		"Install-Rubban.ps1": strings.ReplaceAll(installScript(t), "\r\n", "\n"),
		"apply-update.ps1":   strings.ReplaceAll(string(data), "\r\n", "\n"),
	}
	// In Install-Rubban.ps1 these steps come in this order: the old file aside, the new one in its place,
	// the check that all are there; after a failure everything back, and the working folder is only
	// deleted when that worked. The first deletion of the script is that one.
	last := 0
	for _, step := range []string{
		"Move-File $place (Join-Path $old $file)",
		"Move-File (Join-Path $new $file) $place",
		"is missing from $Destination.",
		"Move-File $move.To $move.From",
		"if ($stuck) { throw",
		"Remove-Item",
	} {
		i := strings.Index(scripts["Install-Rubban.ps1"], step)
		if i < last {
			t.Errorf("Install-Rubban.ps1: %q is missing or comes too early", step)
			continue
		}
		last = i
	}
	// Rubban started again during an update can hand over a second one. Each works in a folder of its own,
	// and only what is left of an old one is cleaned up: the other may still need its files.
	if !strings.Contains(scripts["Install-Rubban.ps1"], "if ($_.Name -like '.update-*') { $_.CreationTime -lt $hourAgo }") {
		t.Error("Install-Rubban.ps1 deletes the working folder of an update that may still be running")
	}
	touches := regexp.MustCompile(`(Remove|Copy|Move|Rename)-Item.*\$(Install|backup)\b`)
	for _, line := range strings.Split(scripts["apply-update.ps1"], "\n") {
		if touches.MatchString(line) {
			t.Errorf("apply-update.ps1 changes the install folder itself: %s", strings.TrimSpace(line))
		}
	}
	// PowerShell reads [ and ] in a plain path as a pattern, so "Rubban [work]" would match nothing.
	// Items that come down a pipeline are taken literally.
	cmdlet := regexp.MustCompile(`\b(Remove-Item|Copy-Item|Get-ChildItem|Get-Content|Test-Path|Resolve-Path)\b( -LiteralPath)?`)
	for name, script := range scripts {
		for i, line := range strings.Split(script, "\n") {
			for _, m := range cmdlet.FindAllStringSubmatchIndex(line, -1) {
				if m[4] < 0 && !strings.HasPrefix(line, "#") && !strings.HasSuffix(strings.TrimSpace(line[:m[0]]), "|") {
					t.Errorf("%s:%d: %s without -LiteralPath", name, i+1, line[m[2]:m[3]])
				}
			}
		}
	}
}

// Not a test by itself: TestApplyUpdatePs1SwapsAllFilesOrNone starts a copy of the test binary with it,
// as a program that runs from the install folder until its input closes.
func TestRunsFromTheInstallFolder(t *testing.T) {
	if os.Getenv("RUBBAN_TEST_RUN_FROM_INSTALL") != "1" {
		t.Skip("only runs as a program of its own")
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func TestApplyUpdatePs1SwapsAllFilesOrNone(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("apply-update.ps1 runs on Windows only")
	}
	if _, err := exec.LookPath("powershell.exe"); err != nil {
		t.Skip("powershell.exe is not available")
	}
	script, installer := writeScript(t, "win32"), installScript(t)
	names := []string{"README.md", "Rubban.exe", "rubban-cli.exe", "VERSION", filepath.Join("tools", "kubectl.exe")}
	// update runs the helper over an install folder of the previous version, after prepare has changed it.
	update := func(prepare func(install string)) (install string, report Result) {
		t.Helper()
		work := t.TempDir()
		install = filepath.Join(work, "Rubban [work]") // the brackets must be taken literally
		updates := filepath.Join(work, "updates")
		for _, dir := range []string{filepath.Join(install, "tools"), updates} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		files := map[string]string{"Rubban-0.11.0-Windows-x64/Install-Rubban.ps1": installer}
		for _, name := range names {
			if err := os.WriteFile(filepath.Join(install, name), []byte("old "+name), 0o644); err != nil {
				t.Fatal(err)
			}
			files["Rubban-0.11.0-Windows-x64/"+filepath.ToSlash(name)] = "new " + name
		}
		if err := os.WriteFile(filepath.Join(install, "notes.txt"), []byte("the user's own"), 0o644); err != nil {
			t.Fatal(err)
		}
		prepare(install)
		zipPath, result := filepath.Join(updates, "Rubban-0.11.0-Windows-x64.zip"), filepath.Join(updates, "result.json")
		writeZip(t, zipPath, files)
		cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script, "-Zip", zipPath, "-Install", install, "-ProcessId", "999999", "-Exe", filepath.Join(install, "Rubban.exe"), "-ResultFile", result, "-Version", "0.11.0", "-NoStart")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(readFile(t, result), "\xef\xbb\xbf")), &report); err != nil {
			t.Fatal(err)
		}
		return install, report
	}
	check := func(install, version string) {
		t.Helper()
		for _, name := range names {
			if got := readFile(t, filepath.Join(install, name)); got != version+" "+name {
				t.Errorf("%s holds %.40q, want the %s version", name, got, version)
			}
		}
		if got := readFile(t, filepath.Join(install, "notes.txt")); got != "the user's own" {
			t.Errorf("notes.txt holds %q", got)
		}
	}

	install, report := update(func(string) {})
	if !report.OK {
		t.Errorf("plain update: %+v", report)
	}
	check(install, "new")
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(install), "Rubban*", ".update-*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}

	// An AI tool keeps rubban-cli.exe running as its MCP bridge: a running program cannot be deleted or
	// overwritten, but it can be renamed.
	install, report = update(func(install string) {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(self)
		if err != nil {
			t.Fatal(err)
		}
		bridge := filepath.Join(install, "rubban-cli.exe")
		if err := os.WriteFile(bridge, data, 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bridge, "-test.run=^TestRunsFromTheInstallFolder$")
		cmd.Env = append(os.Environ(), "RUBBAN_TEST_RUN_FROM_INSTALL=1")
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Wait() })
	})
	if !report.OK {
		t.Errorf("with the bridge running: %+v", report)
	}
	check(install, "new")

	// A file that another program holds open cannot be renamed either: then nothing changes.
	install, report = update(func(install string) {
		held, err := os.Open(filepath.Join(install, "VERSION"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = held.Close() })
	})
	if report.OK || !strings.Contains(report.Error, "VERSION could not be moved") || !strings.Contains(report.Error, "Nothing was changed.") {
		t.Errorf("with VERSION held open: %+v", report)
	}
	check(install, "old")
}

func TestInstalledBuildUpdatesFromTheSetupAndPortableFromTheZip(t *testing.T) {
	spawnedFile := func(h *harness) (kind, file string) {
		args := h.spawned[0]
		for i, a := range args {
			if (a == "-Setup" || a == "-Zip") && i+1 < len(args) {
				return a, args[i+1]
			}
		}
		t.Fatalf("neither -Setup nor -Zip in %v", args)
		return "", ""
	}
	installed := setup(t, opts{installed: true, withSetup: true})
	installed.readyUpdate()
	if _, err := installed.u.Install(); err != nil {
		t.Fatal(err)
	}
	kind, file := spawnedFile(installed)
	if kind != "-Setup" || filepath.Base(file) != "Rubban-0.11.0-Setup.exe" || file != installed.zipPath() {
		t.Fatalf("installed build: %s %s", kind, file)
	}
	if !strings.Contains(strings.Join(installed.spawned[0], " "), "-Install "+filepath.Dir(installed.u.cfg.ExecPath)) {
		t.Fatalf("the helper still needs the install folder: %v", installed.spawned[0])
	}

	portable := setup(t, opts{withSetup: true})
	portable.readyUpdate()
	if _, err := portable.u.Install(); err != nil {
		t.Fatal(err)
	}
	if kind, file := spawnedFile(portable); kind != "-Zip" || filepath.Base(file) != "Rubban-0.11.0-Windows-x64.zip" {
		t.Fatalf("portable build: %s %s", kind, file)
	}

	// A release that predates the installer has no setup entry: the installed build takes the zip.
	older := setup(t, opts{installed: true})
	older.readyUpdate()
	if _, err := older.u.Install(); err != nil {
		t.Fatal(err)
	}
	if kind, file := spawnedFile(older); kind != "-Zip" || filepath.Base(file) != "Rubban-0.11.0-Windows-x64.zip" {
		t.Fatalf("release without setup: %s %s", kind, file)
	}

	// macOS never looks at the setup entry.
	mac := setup(t, opts{platform: "darwin", installed: true, withSetup: true, exec: "/Applications/Rubban.app/Contents/MacOS/Rubban"})
	mac.readyUpdate()
	if mac.u.asset.Name != "Rubban-0.11.0-Windows-x64.zip" {
		t.Fatalf("mac asset %s", mac.u.asset.Name)
	}
}

func TestSetupAssetNamesAreValidatedPerKey(t *testing.T) {
	sum, size := strings.Repeat("a", 64), float64(10)
	manifest := func(key, name string) *Manifest {
		return &Manifest{Version: "1.0.0", Assets: map[string]*manifestAsset{key: {Name: name, SHA256: sum, Size: size}}}
	}
	if _, a, _, err := ValidateManifest(manifest("win32-x64-setup", "Rubban-1.0.0-Setup.exe"), "win32-x64-setup"); err != nil || a == nil {
		t.Fatalf("good setup: %v", err)
	}
	for name, m := range map[string]*Manifest{
		"a zip under the setup key":   manifest("win32-x64-setup", "Rubban-1.0.0-Windows-x64.zip"),
		"an exe under the zip key":    manifest("win32-x64", "Rubban-1.0.0-Setup.exe"),
		"a path in the setup name":    manifest("win32-x64-setup", "..\\Rubban-1.0.0-Setup.exe"),
		"a different program's setup": manifest("win32-x64-setup", "Other-1.0.0-Setup.exe"),
	} {
		key := "win32-x64"
		for k := range m.Assets {
			key = k
		}
		if _, _, _, err := ValidateManifest(m, key); err == nil || !strings.Contains(err.Error(), "invalid file") {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
	if !isSetupAsset("Rubban-0.13.0-Setup.exe") || isSetupAsset("Rubban-0.13.0-Windows-x64.zip") {
		t.Fatal("isSetupAsset")
	}
}

// The release tool takes a VERSION like 0.15.0-rc.1 and names the installer after it. An installed build
// refused that name, and with it the whole manifest, while a portable one read the same release.
func TestAPreReleaseIsReadByInstalledAndPortableBuildsAlike(t *testing.T) {
	for _, version := range []string{"0.15.0-rc.1", "1.0.0-beta"} {
		for _, installed := range []bool{true, false} {
			h := setup(t, opts{latest: version, installed: installed, withSetup: true})
			if st := h.u.Check(context.Background()); st.Status != StatusAvailable || st.Latest != version {
				t.Errorf("%s, installed %v: %+v", version, installed, st)
			}
			if a := h.u.currentAsset(); a == nil || isSetupAsset(a.Name) != installed {
				t.Errorf("%s, installed %v: asset %+v", version, installed, a)
			}
		}
	}
}

// The release manifest keys Windows as "win32"; a "windows-x64" key finds no download.
func TestNodePlatformMatchesManifestKeys(t *testing.T) {
	for goos, want := range map[string]string{"windows": "win32", "darwin": "darwin", "linux": "linux"} {
		if got := NodePlatform(goos); got != want {
			t.Errorf("NodePlatform(%q) = %q, want %q", goos, got, want)
		}
	}
	if got := NodeArch("amd64"); got != "x64" {
		t.Errorf("NodeArch(amd64) = %q", got)
	}
}

func TestLegacyWindowsNoteIsHiddenFromWorkingBuilds(t *testing.T) {
	note := LegacyWindowsNote("o/r", "1.2.3")
	if !strings.Contains(note, "(https://github.com/o/r/releases/download/v1.2.3/Rubban-1.2.3-Setup.exe)") {
		t.Fatalf("note %q", note)
	}
	for in, want := range map[string]string{note + "- a\n- b": "- a\n- b", "- a": "- a", note: "", "": ""} {
		if got := StripLegacyNote(in); got != want {
			t.Errorf("StripLegacyNote(%q) = %q, want %q", in, got, want)
		}
	}
	h := setup(t, opts{})
	h.manifest["notes"] = note + "- better"
	if st := h.u.Check(context.Background()); st.Notes != "- better" {
		t.Fatalf("notes shown %q", st.Notes)
	}
}

func TestManifestMustBeSignedByATrustedKey(t *testing.T) {
	for name, o := range map[string]func(h *harness){
		"unsigned":  func(h *harness) { h.unsigned = true },
		"bad sig":   func(h *harness) { h.badSig = true },
		"wrong key": func(h *harness) { h.wrongKey = true },
		"huge sig":  func(h *harness) { h.hugeSig = true },
	} {
		h := setup(t, opts{})
		o(h)
		st := h.u.Check(context.Background())
		if st.Status != StatusError || !strings.Contains(st.Error, "not signed by Rubban's release key") {
			t.Errorf("%s: state %+v", name, st)
		}
		if st.Latest != "" || h.currentAssetForTest() != nil {
			t.Errorf("%s: an unverified manifest was used: %+v", name, st)
		}
		for _, r := range h.requests {
			if strings.Contains(r.URL.Path, "/releases/download/") {
				t.Errorf("%s: a download was attempted after a rejected manifest", name)
			}
		}
	}
	none := setup(t, opts{noKeys: true})
	if st := none.u.Check(context.Background()); st.Status != StatusError || !strings.Contains(st.Error, "no release signing key") {
		t.Errorf("no keys: %+v", st)
	}
	if len(none.requests) != 0 {
		t.Errorf("a build without keys contacted the update server %d times", len(none.requests))
	}
}

func (h *harness) currentAssetForTest() *Asset { return h.u.currentAsset() }

func TestManifestTamperedAfterSigningIsRejected(t *testing.T) {
	// The signature is made over the manifest as served; a manifest changed after signing (here:
	// the version bumped between the two fetches) must not verify.
	h := setup(t, opts{})
	h.badSig = true // signs different bytes than the manifest served
	if st := h.u.Check(context.Background()); st.Status != StatusError || !strings.Contains(st.Error, "Update rejected") {
		t.Fatalf("state %+v", st)
	}
	// A signature that verifies but belongs to another, replayed manifest cannot be told apart from
	// a current one: the version comparison keeps a replayed older release from being offered.
	old := setup(t, opts{version: "0.11.0", latest: "0.10.0"})
	if st := old.u.Check(context.Background()); st.Status != StatusUpToDate {
		t.Fatalf("older signed manifest offered: %+v", st)
	}
}

func TestSignatureFetchStaysOnGitHubHosts(t *testing.T) {
	ok := setup(t, opts{})
	ok.sigRedirect = "https://objects.githubusercontent.com/sig/latest.json.sig"
	if st := ok.u.Check(context.Background()); st.Status != StatusAvailable {
		t.Fatalf("redirect to a GitHub host: %+v", st)
	}
	evil := setup(t, opts{})
	evil.sigRedirect = "https://evil.example/latest.json.sig"
	st := evil.u.Check(context.Background())
	if st.Status != StatusError || !strings.Contains(st.Error, "Blocked download from evil.example") {
		t.Fatalf("redirect off GitHub: %+v", st)
	}
	for _, r := range evil.requests {
		if r.URL.Host == "evil.example" {
			t.Fatal("the updater contacted evil.example")
		}
	}
}

func TestInstallRefusesAVersionThatIsNotNewer(t *testing.T) {
	h := setup(t, opts{})
	h.readyUpdate()
	// A stale or edited state must not install an older or equal version.
	h.u.mu.Lock()
	h.u.state.Latest = "0.10.0"
	h.u.mu.Unlock()
	if _, err := h.u.Install(); err == nil || !strings.Contains(err.Error(), "not newer") {
		t.Fatalf("downgrade installed: %v", err)
	}
	if len(h.spawned) != 0 || h.quit != 0 {
		t.Fatal("the helper ran for a downgrade")
	}
	h.u.mu.Lock()
	h.u.state.Latest = "0.11.0"
	h.u.mu.Unlock()
	if _, err := h.u.Install(); err != nil {
		t.Fatalf("newer version refused: %v", err)
	}
}

// A correctly signed manifest for an older release (a rollback on the release page, or a replayed old
// manifest and signature) is not offered, and nothing is downloaded for it; a manifest whose version is
// not a version is an error, not an update.
func TestOlderOrUnparsableManifestVersionIsNeverOffered(t *testing.T) {
	older := setup(t, opts{version: "0.11.0", latest: "0.10.9"})
	if st := older.u.Check(context.Background()); st.Status != StatusUpToDate {
		t.Fatalf("older release offered: %+v", st)
	}
	if _, err := older.u.Download(context.Background()); err == nil || !strings.Contains(err.Error(), "no update to download") {
		t.Fatalf("download for an older release: %v", err)
	}
	for _, r := range older.requests {
		if !strings.Contains(r.URL.Path, "latest.json") {
			t.Errorf("fetched %s for an older release", r.URL)
		}
	}
	pre := setup(t, opts{version: "0.11.0", latest: "0.11.0-rc.1"})
	if st := pre.u.Check(context.Background()); st.Status != StatusUpToDate {
		t.Fatalf("pre-release of the running version offered: %+v", st)
	}
	bad := setup(t, opts{latest: "0.11"})
	if st := bad.u.Check(context.Background()); st.Status == StatusAvailable {
		t.Fatalf("unparsable version offered: %+v", st)
	}
}
