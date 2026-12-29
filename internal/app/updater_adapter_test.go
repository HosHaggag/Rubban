package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/updater"
)

// releasePage stands for GitHub with release 0.15.0. The download stops after its first bytes until
// the test closes goOn; like a real one, it ends when the context of its request does.
type releasePage struct {
	key     ed25519.PrivateKey
	started chan struct{}
	goOn    chan struct{}
}

type pausedBody struct {
	page  *releasePage
	ctx   context.Context
	parts [][]byte
}

func (b *pausedBody) Read(p []byte) (int, error) {
	if len(b.parts) == 0 {
		return 0, io.EOF
	}
	if len(b.parts) == 1 {
		close(b.page.started)
		select {
		case <-b.page.goOn:
		case <-b.ctx.Done():
			return 0, b.ctx.Err()
		}
	}
	n := copy(p, b.parts[0])
	b.parts = b.parts[1:]
	return n, nil
}
func (b *pausedBody) Close() error { return nil }

func (g *releasePage) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte("first second"))
	manifest, _ := json.Marshal(map[string]any{"version": "0.15.0", "assets": map[string]any{"win32-x64": map[string]any{
		"name": "Rubban-0.15.0-Windows-x64.zip", "sha256": hex.EncodeToString(sum[:]), "size": len("first second")}}})
	var body io.ReadCloser
	switch {
	case strings.HasSuffix(r.URL.Path, "/latest.json"):
		body = io.NopCloser(bytes.NewReader(manifest))
	case strings.HasSuffix(r.URL.Path, "/latest.json.sig"):
		body = io.NopCloser(strings.NewReader(updater.Sign(g.key, manifest)))
	default:
		body = &pausedBody{page: g, ctx: r.Context(), parts: [][]byte{[]byte("first "), []byte("second")}}
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: body, Request: r}, nil
}

func adapterFixture(t *testing.T) (*updaterAdapter, *releasePage, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	page, dataDir := &releasePage{key: priv, started: make(chan struct{}), goOn: make(chan struct{})}, t.TempDir()
	a := adaptUpdater(updater.Config{
		DataDir: dataDir, CurrentVersion: "0.14.1", IsPackaged: true, Platform: "win32", Arch: "x64", ExecPath: filepath.Join(dataDir, "Rubban.exe"),
		HTTPClient: &http.Client{Transport: page}, TrustedKeys: []ed25519.PublicKey{pub}, Env: func(string) string { return "" },
	})
	t.Cleanup(a.Stop)
	return a, page, dataDir
}

func waitForStatus(t *testing.T, a *updaterAdapter, want string) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if a.Summary().Status == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("status %q, want %q: %+v", a.Summary().Status, want, a.Summary())
}

// The page asks with requests of its own, and the browser drops them when the page reloads (Ctrl+R, F5).
// A download of 100 MB ended with "context canceled", and so did a check.
func TestAReloadOfThePageEndsNeitherACheckNorADownload(t *testing.T) {
	a, page, dataDir := adapterFixture(t)
	gone, reload := context.WithCancel(context.Background())
	reload()
	a.Check(gone)
	waitForStatus(t, a, "available")

	request, reload := context.WithCancel(context.Background())
	answered := make(chan struct{})
	go func() { a.Download(request); close(answered) }()
	select {
	case <-page.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the download did not start")
	}
	select {
	case <-answered: // progress and outcome come over /api/desktop/events
	case <-time.After(5 * time.Second):
		t.Error("the request stays open for as long as the download takes")
	}
	reload()
	time.Sleep(50 * time.Millisecond)
	close(page.goOn)
	waitForStatus(t, a, "ready")
	if data, err := os.ReadFile(filepath.Join(dataDir, "updates", "Rubban-0.15.0-Windows-x64.zip")); err != nil || string(data) != "first second" {
		t.Errorf("downloaded %q %v", data, err)
	}
}

func TestClosingRubbanEndsARunningDownload(t *testing.T) {
	a, page, dataDir := adapterFixture(t)
	a.Check(context.Background())
	go a.Download(context.Background())
	<-page.started
	a.Stop()
	waitForStatus(t, a, "error")
	if left, _ := os.ReadDir(filepath.Join(dataDir, "updates")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}
