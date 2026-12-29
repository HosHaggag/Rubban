package server

import (
	"fmt"
	"maps"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/HosHaggag/rubban/internal/apierr"
)

// maxPreferenceChanges is how many changes one merge may carry.
const maxPreferenceChanges = 20

var preferenceKeyRE = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9]{0,40}$`)

// preferenceChange sets the value at a path of keys (["clusters", "prod", "label"]); nil deletes it.
type preferenceChange struct {
	path  []string
	value any
}

// routePreferencesPut replaces the whole object. The page does not use it: what it holds may be older
// than the file. It stays for scripts written against it.
func (b *Backend) routePreferencesPut(q *Request) (any, int, error) {
	saved, err := b.updatePreferences(func(prefs map[string]any) error {
		clear(prefs)
		maps.Copy(prefs, q.Body)
		return nil
	})
	return saved, 200, err
}

// routePreferencesMerge changes what its paths name and nothing else, all of it or none, and answers
// the whole object: { "changes": [ { "path": ["theme"], "value": "dark" } ] }.
func (b *Backend) routePreferencesMerge(q *Request) (any, int, error) {
	changes, err := preferenceChanges(q.Body["changes"])
	if err != nil {
		return nil, 0, err
	}
	saved, err := b.updatePreferences(func(prefs map[string]any) error {
		for _, change := range changes {
			if err := change.apply(prefs); err != nil {
				return err
			}
		}
		return nil
	})
	return saved, 200, err
}

func preferenceChanges(v any) ([]preferenceChange, error) {
	list, ok := v.([]any)
	if !ok || len(list) == 0 || len(list) > maxPreferenceChanges {
		return nil, apierr.Bad(fmt.Sprintf("Send 1 to %d preference changes.", maxPreferenceChanges))
	}
	changes := make([]preferenceChange, len(list))
	for i, item := range list {
		m, _ := item.(map[string]any)
		value, has := m["value"]
		if !has {
			return nil, apierr.Bad(fmt.Sprintf("Preference change %d has no value (null deletes).", i+1))
		}
		path, err := preferencePath(m["path"])
		if err != nil {
			return nil, apierr.Bad(fmt.Sprintf("Preference change %d: %v", i+1, err))
		}
		changes[i] = preferenceChange{path, value}
	}
	return changes, nil
}

func preferencePath(v any) ([]string, error) {
	keys, _ := v.([]any)
	if len(keys) == 0 || len(keys) > 3 {
		return nil, apierr.Bad("the path must be 1 to 3 names.")
	}
	path := make([]string, len(keys))
	for i, key := range keys {
		s, _ := key.(string)
		if s == "" || utf8.RuneCountInString(s) > 253 {
			return nil, apierr.Bad("a name in the path must have 1 to 253 characters.")
		}
		path[i] = s
	}
	if !preferenceKeyRE.MatchString(path[0]) {
		return nil, apierr.Bad(fmt.Sprintf("%q is not the name of a preference.", path[0]))
	}
	return path, nil
}

// apply makes the change in prefs, with the objects on the way to it that are missing.
func (c preferenceChange) apply(prefs map[string]any) error {
	at := prefs
	for i, key := range c.path[:len(c.path)-1] {
		next, _ := at[key].(map[string]any)
		if next == nil {
			if at[key] != nil {
				return apierr.Bad(fmt.Sprintf("Preferences: %s holds a value, so nothing can be saved under it.", strings.Join(c.path[:i+1], " › ")))
			}
			if c.value == nil {
				return nil // nothing there to delete
			}
			next = map[string]any{}
			at[key] = next
		}
		at = next
	}
	last := c.path[len(c.path)-1]
	if c.value == nil {
		delete(at, last)
	} else {
		at[last] = c.value
	}
	return nil
}
