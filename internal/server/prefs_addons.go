package server

import (
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"unicode/utf8"

	"github.com/HosHaggag/rubban/internal/apierr"
)

const (
	maxAddonClusters = 500
	maxAddonsInList  = 100
)

var (
	addonIDRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
	addonLists = []string{"added", "removed", "seen"}
)

// validateAddons checks which add-ons each cluster's sidebar shows:
//
//	"addonsByContext": { "<context>": { "added": ["argocd"], "removed": ["grafana"], "seen": ["loki"] } }
//
// "removed" and "seen" are the ones the page no longer points out. As with the Settings values, only
// an entry that changed is checked. It keeps the three lists; other keys of an entry are dropped.
func validateAddons(value, old map[string]any) error {
	if value["addonsByContext"] == nil {
		return nil
	}
	byContext, ok := value["addonsByContext"].(map[string]any)
	if !ok {
		return apierr.Bad("Add-ons: the choices must be an object with one entry per cluster.")
	}
	if len(byContext) > maxAddonClusters {
		return apierr.Bad(fmt.Sprintf("Add-ons: choices for more than %d clusters cannot be saved.", maxAddonClusters))
	}
	oldByContext, _ := old["addonsByContext"].(map[string]any)
	names := make([]string, 0, len(byContext))
	for name := range byContext {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if before, had := oldByContext[name]; had && reflect.DeepEqual(byContext[name], before) {
			continue
		}
		where := fmt.Sprintf("Add-ons of %q", name)
		entry, ok := byContext[name].(map[string]any)
		if !ok || name == "" || utf8.RuneCountInString(name) > 253 {
			return apierr.Bad(where + ": the choice must be an object under the cluster's context name.")
		}
		kept := map[string]any{}
		for _, list := range addonLists {
			if entry[list] == nil {
				continue
			}
			ids, ok := entry[list].([]any)
			if !ok || len(ids) > maxAddonsInList {
				return apierr.Bad(fmt.Sprintf("%s: %q must be a list of at most %d add-ons.", where, list, maxAddonsInList))
			}
			for _, id := range ids {
				if s, _ := id.(string); !addonIDRE.MatchString(s) {
					return apierr.Bad(fmt.Sprintf("%s: %q holds %.60q, which is not an add-on's id.", where, list, fmt.Sprint(id)))
				}
			}
			kept[list] = ids
		}
		byContext[name] = kept
	}
	return nil
}
