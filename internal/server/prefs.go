package server

import (
	"encoding/json"
	"fmt"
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

// ReadPreferences returns the saved preferences, or an empty map when none were saved yet.
func (b *Backend) ReadPreferences() (map[string]any, error) {
	data, err := os.ReadFile(b.preferencesPath())
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, apierr.New("Independent preferences could not be read", 500)
	}
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil || value == nil {
		return nil, apierr.New("Independent preferences could not be read", 500)
	}
	return value, nil
}

func (b *Backend) writePreferences(value map[string]any) (map[string]any, error) {
	if value == nil {
		return nil, apierr.Bad("Preferences must be an object")
	}
	if err := validateClusters(value["clusters"], value["clusters"] != nil || hasKey(value, "clusters")); err != nil {
		return nil, err
	}
	if err := validateSettings(value, b.storedPreferences()); err != nil {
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
	if err := os.MkdirAll(b.dataDir, 0o700); err != nil {
		return nil, err
	}
	if err := procutil.WriteFileAtomic(b.preferencesPath(), append(data, '\n'), 0o600, 6); err != nil {
		return nil, err
	}
	return value, nil
}

func hasKey(m map[string]any, k string) bool { _, ok := m[k]; return ok }

// storedPreferences is what is on disk now, or nil.
func (b *Backend) storedPreferences() map[string]any {
	old, err := b.ReadPreferences()
	if err != nil {
		return nil
	}
	return old
}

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
