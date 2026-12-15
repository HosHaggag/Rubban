package livetest

import (
	"net/http"
	"testing"
)

func TestRequireTokenAnswers401WithoutIt(t *testing.T) {
	s, err := NewOnTLS("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.RequireToken("s3cret")
	client := s.Client() // trusts the server's own certificate
	get := func(path, token string) int {
		req, _ := http.NewRequest("GET", s.BaseURL()+path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if s.BaseURL()[:8] != "https://" {
		t.Fatalf("NewOnTLS serves %s", s.BaseURL())
	}
	if code := get("/api/v1/namespaces", ""); code != 401 {
		t.Fatalf("no token = %d, want 401", code)
	}
	if code := get("/api/v1/namespaces", "old"); code != 401 {
		t.Fatalf("wrong token = %d, want 401", code)
	}
	if code := get("/api/v1/namespaces", "s3cret"); code != 200 {
		t.Fatalf("right token = %d, want 200", code)
	}
	if code := get(RecordedPath, ""); code != 200 {
		t.Fatalf("the request log needs no token, got %d", code)
	}
	s.RequireToken("")
	if code := get("/api/v1/namespaces", ""); code != 200 {
		t.Fatalf("token off = %d, want 200", code)
	}
}
