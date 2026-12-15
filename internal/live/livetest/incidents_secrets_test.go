package livetest

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// Every canary of SecretShapes is served by the fake cluster somewhere a report could pick it up,
// and the key block of LEAK29 starts just above the report's default tail.
func TestSecretsWorkloadServesEveryCanary(t *testing.T) {
	s := incidentServer(t)
	get := func(path string) string {
		res, err := http.Get(s.BaseURL() + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != 200 {
			t.Fatalf("GET %s = %d: %s", path, res.StatusCode, b)
		}
		return string(b)
	}
	const base = "/api/v1/namespaces/" + IncidentsNamespace
	served := get(base+"/pods/"+secretsPod) + fmt.Sprint(listAll(t, s, base+"/events?fieldSelector=involvedObject.name%3D"+secretsPod)) +
		get(base+"/pods/"+secretsPod+"/log?container="+SecretsWorkload) + get("/apis/apps/v1/namespaces/"+IncidentsNamespace+"/deployments/"+SecretsWorkload)
	found := map[string]bool{}
	for _, m := range regexp.MustCompile(`LEAK\d\d`).FindAllString(served, -1) {
		found[m] = true
	}
	for canary, shape := range SecretShapes {
		if !found[canary] {
			t.Errorf("%s (%s) is not served", canary, shape)
		}
		delete(found, canary)
	}
	for canary := range found {
		t.Errorf("%s is served but not listed in SecretShapes", canary)
	}

	tail := strings.Split(strings.TrimSuffix(get(base+"/pods/"+secretsPod+"/log?container="+SecretsWorkload+"&tailLines=100"), "\n"), "\n")
	if len(tail) != secretsLogTail || !strings.HasPrefix(tail[0], "MIIEpAIBAAKCAQEAu1SU1") {
		t.Errorf("the last %d lines start with %q (of %d), want the first line of the key body", secretsLogTail, tail[0], len(tail))
	}
	if !strings.Contains(get(base+"/pods/"+secretsPod+"/log?container="+SecretsWorkload+"&previous=true"), "LEAK29") {
		t.Error("the previous run's log has no key block")
	}
}
