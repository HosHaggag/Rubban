package logs

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/HosHaggag/rubban/internal/server"
	"github.com/coder/websocket"
)

func TestTextFramesNeverEndInsideACharacter(t *testing.T) {
	var c textCarry
	var out strings.Builder
	data := []byte("x" + "é" + "ربان" + "😀" + "\xff" + "end")
	for i := range data { // one byte at a time: every possible split
		s := c.next(data[i : i+1])
		if !utf8.ValidString(s) {
			t.Fatalf("chunk %d %q is not valid UTF-8", i, s)
		}
		out.WriteString(s)
	}
	out.WriteString(c.flush())
	if out.String() != "xéربان😀�end" {
		t.Fatalf("%q", out.String())
	}
	c.next([]byte("\xd8")) // a character cut off by the end of the stream
	if got := c.flush(); got != "�" {
		t.Fatalf("flush %q", got)
	}
}

func TestSinglePodLogsOfNonASCIITextArriveAsValidUTF8(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("needs /bin/sh")
	}
	dir := t.TempDir()
	// More than one 32 KiB pipe read of two-byte characters, offset by one byte so that reads end
	// inside a character.
	var text strings.Builder
	text.WriteString("x")
	for i := 0; i < 2000; i++ {
		text.WriteString("رسالة بالعربية في السجل " + strconv.Itoa(i) + "\n")
	}
	logFile := filepath.Join(dir, "log.txt")
	if err := os.WriteFile(logFile, []byte(text.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nexec cat " + logFile + "\n" // one large write: reads end where the pipe says
	kubectl := filepath.Join(dir, "kubectl")
	if err := os.WriteFile(kubectl, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	b := server.New(server.Options{DataDir: filepath.Join(dir, "data"), KubectlPath: kubectl, DisableLive: true})
	conn, err := b.Start(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(conn.URL, "http")+"/api/logs?token="+conn.Token+"&context=dev&namespace=apps&pod=web-1&container=app", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	ws.SetReadLimit(-1)
	var all strings.Builder
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			if websocket.CloseStatus(err) != websocket.StatusNormalClosure {
				t.Fatalf("stream ended with %v", err)
			}
			break
		}
		if !utf8.Valid(data) {
			t.Fatalf("a text frame is not valid UTF-8 (after %d bytes)", all.Len())
		}
		all.Write(data)
	}
	if !strings.Contains(all.String(), "في السجل 1999\n") {
		t.Fatalf("missing the last line; got %d bytes", all.Len())
	}
}
