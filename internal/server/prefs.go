package server

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/procutil"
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
