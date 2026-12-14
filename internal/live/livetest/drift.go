package livetest

import (
	"regexp"
	"strconv"
	"strings"
)

var tagRE = regexp.MustCompile(`:1\.4\.\d+$`)

// ApplyStagingDrift turns a SeedCluster server into the "staging" twin of another one seeded the
// same way, with the drift a real staging cluster has, so Fleet and Compare have something to find:
//   - app-0, app-5, app-10, … run image tag 1.5.0 instead of 1.4.x (drift);
//   - app-3 runs one replica fewer in every namespace (scale differs);
//   - app-36 does not exist (missing): its Deployment, ReplicaSet, Service, ConfigMap, Secret and
//     pods are gone;
//   - app-1-config sets LOG_LEVEL to debug and adds FEATURE_CHECKOUT_V2 (a ConfigMap that differs).
func ApplyStagingDrift(s *Server) {
	s.mu.Lock()
	defer s.mu.Unlock()
	appNo := func(name string) int {
		parts := strings.SplitN(name, "-", 3) // app-<n>-…
		if len(parts) < 2 {
			return -1
		}
		n, err := strconv.Atoi(parts[1])
		if err != nil {
			return -1
		}
		return n
	}
	for key, o := range s.store {
		meta, _ := o["metadata"].(Object)
		name, _ := meta["name"].(string)
		if !strings.HasPrefix(name, "app-") {
			continue
		}
		n := appNo(name)
		if n == 36 {
			delete(s.store, key)
			continue
		}
		switch o["kind"] {
		case "Deployment", "ReplicaSet":
			spec, _ := o["spec"].(Object)
			if n%5 == 0 {
				tpl, _ := spec["template"].(Object)
				tspec, _ := tpl["spec"].(Object)
				for _, c := range tspec["containers"].([]any) {
					cm := c.(Object)
					cm["image"] = tagRE.ReplaceAllString(cm["image"].(string), ":1.5.0")
				}
			}
			if n == 3 && o["kind"] == "Deployment" {
				replicas := intOf(spec["replicas"])
				if replicas > 1 {
					spec["replicas"] = replicas - 1
					st, _ := o["status"].(Object)
					for _, k := range []string{"replicas", "readyReplicas", "availableReplicas", "updatedReplicas"} {
						if v := intOf(st[k]); v > replicas-1 {
							st[k] = replicas - 1
						}
					}
				}
			}
		case "ConfigMap":
			if name == "app-1-config" {
				data, _ := o["data"].(Object)
				data["LOG_LEVEL"] = "debug"
				data["FEATURE_CHECKOUT_V2"] = "on"
			}
		}
	}
}
