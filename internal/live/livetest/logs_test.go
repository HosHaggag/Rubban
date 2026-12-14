package livetest

import (
	"bufio"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSeededPodsServeLogs(t *testing.T) {
	s := New()
	defer s.Close()
	SeedPods(s, 60, 1)
	SeedCluster(s, time.Now())
	get := func(path string) (int, string) {
		res, err := http.Get(s.BaseURL() + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	const base = "/api/v1/namespaces/ns-00/pods/"
	code, body := get(base + "app-1-7c66c444db-00001/log?container=app-1&tailLines=5")
	if code != 200 || strings.Count(body, "\n") != 5 {
		t.Fatalf("tail 5 = %d %q", code, body)
	}
	if code, body := get(base + "app-1-7c66c444db-00001/log"); code != 400 || !strings.Contains(body, "a container name must be specified") {
		t.Fatalf("no container on a two-container pod = %d %s", code, body)
	}
	if code, _ := get(base + "app-1-7c66c444db-00001/log?container=nope"); code != 400 {
		t.Fatalf("unknown container = %d", code)
	}
	if code, _ := get(base + "app-1-7c66c444db-00001/log?container=app-1&previous=true"); code != 400 {
		t.Fatalf("previous of a healthy pod = %d", code)
	}
	// Pod 0 crash-loops: its previous run ends in a panic.
	if code, body := get(base + "app-0-7c66c444db-00000/log?container=app-0&previous=true"); code != 200 || !strings.Contains(body, "panic:") {
		t.Fatalf("previous of the crashing pod = %d", code)
	}
	// Pod 5 is chatty: far more than one 32 KiB pipe read, with multi-byte text.
	if code, body := get(base + "app-5-7c66c444db-00005/log?container=app-5"); code != 200 || len(body) < 256<<10 || !strings.Contains(body, "بيانات") {
		t.Fatalf("chatty pod = %d, %d bytes", code, len(body))
	}
	if _, body := get(base + "app-1-7c66c444db-00001/log?container=app-1&tailLines=1&timestamps=true"); !strings.HasPrefix(body, "20") {
		t.Fatalf("timestamps = %q", body)
	}
	// follow keeps the stream open and adds lines.
	res, err := http.Get(s.BaseURL() + base + "app-1-7c66c444db-00001/log?container=app-1&tailLines=0&follow=true")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	sc := bufio.NewScanner(res.Body)
	if !sc.Scan() || !strings.Contains(sc.Text(), "tick=0") {
		t.Fatalf("follow line = %q", sc.Text())
	}
}
