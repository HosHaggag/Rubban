package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/procutil"
	"github.com/HosHaggag/rubban/internal/validate"
)

func (b *Backend) preferencesPath() string { return filepath.Join(b.dataDir, "preferences.json") }

var (
	errPreferencesDamaged = errors.New("preferences.json is not a JSON object")
	// errNothingToSave, returned by a change, leaves preferences.json as it is.
	errNothingToSave = errors.New("nothing to save")
)

// readPreferencesFile reads preferences.json as it is on disk; the caller holds prefsMu.
func (b *Backend) readPreferencesFile() (map[string]any, error) {
	data, err := os.ReadFile(b.preferencesPath())
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	var value map[string]any
	if json.Unmarshal(data, &value) != nil || value == nil {
		return nil, errPreferencesDamaged
	}
	return value, nil
}

// ReadPreferences returns the saved preferences, or an empty map when none were saved yet.
func (b *Backend) ReadPreferences() (map[string]any, error) {
	b.prefsMu.RLock()
	defer b.prefsMu.RUnlock()
	value, err := b.readPreferencesFile()
	if err != nil {
		return nil, apierr.New("Independent preferences could not be read", 500)
	}
	return value, nil
}

// updatePreferences is the only way preferences.json is written: it reads the file, lets change edit
// what is in it, checks the result and saves it, all under one lock. Two windows that save at the same
// moment, or an import removed meanwhile, therefore each keep what the other changed. It answers the
// whole object as saved; a change that returns an error saves nothing.
//
// A file that cannot be read is an error, as saving over it would lose what it holds. A damaged one
// is moved to preferences.json.bad and the change starts from nothing.
func (b *Backend) updatePreferences(change func(prefs map[string]any) error) (map[string]any, error) {
	b.prefsMu.Lock()
	defer b.prefsMu.Unlock()
	prefs, err := b.readPreferencesFile()
	damaged := errors.Is(err, errPreferencesDamaged)
	if err != nil && !damaged {
		return nil, apierr.New("Independent preferences could not be read, so nothing was saved: "+err.Error(), 500)
	}
	old, _ := b.readPreferencesFile() // a copy the change cannot touch
	if damaged {
		prefs = map[string]any{}
	}
	if err := change(prefs); errors.Is(err, errNothingToSave) {
		return prefs, nil
	} else if err != nil {
		return nil, err
	}
	data, err := checkPreferences(prefs, old)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(b.dataDir, 0o700); err != nil {
		return nil, err
	}
	if damaged {
		b.setAside(b.preferencesPath())
	}
	if err := procutil.WriteFileAtomic(b.preferencesPath(), data, 0o600, 6); err != nil {
		return nil, err
	}
	return prefs, nil
}

// checkPreferences refuses preferences that hold a value no feature could use, and answers what the
// file is to hold. old is what it holds now.
func checkPreferences(value, old map[string]any) ([]byte, error) {
	if err := validateClusters(value["clusters"], hasKey(value, "clusters")); err != nil {
		return nil, err
	}
	if err := validateSettings(value, old); err != nil {
		return nil, err
	}
	if err := validateAddons(value, old); err != nil {
		return nil, err
	}
	if theme, ok := value["theme"]; ok {
		s, isString := theme.(string)
		if !isString || (s != "system" && s != "light" && s != "dark") {
			return nil, apierr.Bad("Invalid theme")
		}
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, apierr.Bad("Preferences must be an object")
	}
	if len(data) > 256*1024 {
		return nil, apierr.New("Preferences are too large", 413)
	}
	return append(data, '\n'), nil
}

func hasKey(m map[string]any, k string) bool { _, ok := m[k]; return ok }

// validateSettings refuses, when they are saved, the Settings values that would be refused when
// used (a namespace that is not a name, an image that is not an image reference), naming the
// setting. Only values that changed are checked, so an older bad value does not stop the user from
// saving something else.
func validateSettings(value, old map[string]any) error {
	if v, ok := value["nodeShellImage"]; ok && v != nil && v != "" && !reflect.DeepEqual(v, old["nodeShellImage"]) {
		s, isString := v.(string)
		if !isString || !validate.IsImage(strings.TrimSpace(s)) {
			return apierr.Bad("Node shell image: use an image reference such as busybox:1.36 (letters, digits and . _ / : @ -, no spaces, not starting with a dash).")
		}
	}
	byContext, _ := value["prometheusByContext"].(map[string]any)
	oldByContext, _ := old["prometheusByContext"].(map[string]any)
	names := make([]string, 0, len(byContext))
	for name := range byContext {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		entry, _ := byContext[name].(map[string]any)
		if entry == nil || entry["mode"] != "service" || reflect.DeepEqual(byContext[name], oldByContext[name]) {
			continue
		}
		where := fmt.Sprintf("Metrics for %q", name)
		if _, err := validate.Namespace(entry["namespace"], false); err != nil {
			return apierr.Bad(where + ": the service namespace must be a namespace name: lowercase letters, digits and dashes, like monitoring.")
		}
		if _, err := validate.Name(entry["service"], "Prometheus service"); err != nil {
			return apierr.Bad(where + ": the service name must be a Service name, like prometheus-k8s.")
		}
		if _, err := validate.Integer(entry["port"], "Prometheus port", 1, 65535, nil); err != nil {
			return apierr.Bad(where + ": the port must be a number from 1 to 65535.")
		}
		if prefix, _ := entry["prefix"].(string); prefix != "" && !validate.IsPathPrefix(strings.TrimRight(prefix, "/")) {
			return apierr.Bad(where + ": the path prefix must start with / and use letters, digits and . _ ~ - / only, like /prometheus.")
		}
	}
	return nil
}
