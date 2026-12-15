package livetest

import (
	"testing"
	"time"
)

// The checkout scenario is what the Timeline needs to relate a rollout to the crash loop after it
// while an old warning series runs: two revisions, the new one 10 minutes old and not ready, its pod
// crash-looping since after the rollout, and a warning series that began days before both.
func TestRolloutScenarioOrdersRolloutBeforeCrashLoop(t *testing.T) {
	s := incidentServer(t)
	now := time.Now()
	ago := func(stamp any) time.Duration {
		at, err := time.Parse(time.RFC3339, stamp.(string))
		if err != nil {
			t.Fatal(err)
		}
		return now.Sub(at)
	}
	base := "/apis/apps/v1/namespaces/" + IncidentsNamespace
	_, list := do(t, s, "GET", base+"/replicasets?labelSelector=app%3D"+RolloutWorkload, "", "")
	revisions := map[string]time.Duration{}
	for _, it := range list["items"].([]any) {
		m := it.(Object)["metadata"].(Object)
		revisions[m["annotations"].(Object)["deployment.kubernetes.io/revision"].(string)] = ago(m["creationTimestamp"])
	}
	if len(revisions) != 2 || revisions["1"] < 24*time.Hour || revisions["2"] > 11*time.Minute || revisions["2"] < 9*time.Minute {
		t.Fatalf("revisions = %v, want 1 old and 2 about 10 minutes old", revisions)
	}
	_, pod := do(t, s, "GET", "/api/v1/namespaces/"+IncidentsNamespace+"/pods/"+rolloutNewPod, "", "")
	cs := pod["status"].(Object)["containerStatuses"].([]any)[0].(Object)
	if cs["state"].(Object)["waiting"].(Object)["reason"] != "CrashLoopBackOff" || ago(cs["lastState"].(Object)["terminated"].(Object)["startedAt"]) > revisions["2"] {
		t.Fatalf("new pod = %v", cs)
	}
	eventOf := func(object, reason string) Object {
		_, events := do(t, s, "GET", "/api/v1/namespaces/"+IncidentsNamespace+"/events?fieldSelector=involvedObject.name%3D"+object, "", "")
		for _, it := range events["items"].([]any) {
			if e := it.(Object); e["reason"] == reason {
				return e
			}
		}
		return nil
	}
	chronic, backoff := eventOf(rolloutOldPod, "Unhealthy"), eventOf(rolloutNewPod, "BackOff")
	if chronic == nil || ago(chronic["firstTimestamp"]) < 48*time.Hour || ago(chronic["lastTimestamp"]) > 15*time.Minute {
		t.Fatalf("old warning series = %v, want one that began days ago and was seen in the last 15 minutes", chronic)
	}
	if backoff == nil || ago(backoff["firstTimestamp"]) >= revisions["2"] {
		t.Fatalf("BackOff = %v, want it to begin after the rollout", backoff)
	}
}
