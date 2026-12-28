package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/kobj"
	"github.com/HosHaggag/rubban/internal/procutil"
)

// ui-state.json is what the page remembers between starts: open tabs, open sidebar groups, sorting,
// hidden columns, filters, snoozes. The page keeps a copy in the web view's storage (ui/store.js),
// but that one belongs to one port and one browser profile; the file belongs to the user.

const (
	uiStateValueLimit = 256 * 1024      // one value, as JSON
	uiStateFileLimit  = 4 * 1024 * 1024 // all of them together, as the file holds them
)

var uiStateKeyRE = regexp.MustCompile(`^rubban\.[A-Za-z0-9_.:-]{1,100}$`)

// uiState is the file's content. SavedAt is when it was last saved, in Unix milliseconds: the page
// compares it with the time of a change it could not send.
type uiState struct {
	SavedAt int64                      `json:"savedAt"`
	Values  map[string]json.RawMessage `json:"values"`
}

func (b *Backend) uiStatePath() string { return filepath.Join(b.dataDir, "ui-state.json") }

// readUIState reads the file; the caller holds uiStateMu. A file that does not exist is empty, and
// so is a damaged one, which is moved aside. One that cannot be read at all is an error: saving over
// it would lose what it holds.
func (b *Backend) readUIState() (uiState, error) {
	empty := uiState{Values: map[string]json.RawMessage{}}
	data, err := os.ReadFile(b.uiStatePath())
	if errors.Is(err, fs.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, apierr.New("The saved tabs and list settings could not be read: "+err.Error(), 500)
	}
	var state uiState
	if json.Unmarshal(data, &state) != nil {
		b.setAside(b.uiStatePath())
		return empty, nil
	}
	if state.Values == nil {
		state.Values = empty.Values
	}
	return state, nil
}

func (b *Backend) writeUIState(state uiState) error {
	data, err := compactJSON(state)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(b.dataDir, 0o700); err != nil {
		return err
	}
	return procutil.WriteFileAtomic(b.uiStatePath(), data, 0o600, 6)
}

// setAside moves a file that is not the JSON it should be to <name>.bad, so the next save does not
// destroy what can still be read in it.
func (b *Backend) setAside(path string) {
	name := filepath.Base(path)
	if err := os.Rename(path, path+".bad"); err != nil {
		b.logger.Warn(name+" is damaged and could not be moved aside: "+err.Error(), nil)
		return
	}
	b.logger.Warn(name+" is damaged. It was moved to "+name+".bad and a new one is started.", nil)
}

// compactJSON is v on one line, with <, > and & as they are.
func compactJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return buf.Bytes(), err
}

func (b *Backend) routeUIStateGet() (any, int, error) {
	b.uiStateMu.Lock()
	defer b.uiStateMu.Unlock()
	state, err := b.readUIState()
	if err != nil {
		return nil, 0, err
	}
	return state, 200, nil
}

// routeUIStatePut changes the keys it is given and leaves the others as they are, so two windows
// keep each other's. null deletes. A key it refuses is answered with the reason and does not hold
// back the rest.
func (b *Backend) routeUIStatePut(q *Request) (any, int, error) {
	set, ok := q.Body["set"].(map[string]any)
	if !ok {
		return nil, 0, apierr.Bad(`Send the keys to save as "set": {"rubban.…": value}.`)
	}
	b.uiStateMu.Lock()
	defer b.uiStateMu.Unlock()
	state, err := b.readUIState()
	if err != nil {
		return nil, 0, err
	}
	refused, changed := state.apply(set)
	if changed {
		state.SavedAt = time.Now().UnixMilli()
		if err := b.writeUIState(state); err != nil {
			return nil, 0, apierr.New("The tabs and list settings could not be saved: "+err.Error(), 500)
		}
	}
	return kobj.Obj{"ok": true, "savedAt": state.SavedAt, "refused": refused}, 200, nil
}

// apply puts the values in the state. It answers the keys it refused with the reason, and whether
// anything was taken.
func (s uiState) apply(set map[string]any) (refused map[string]string, changed bool) {
	refused = map[string]string{}
	keys := make([]string, 0, len(set))
	for key, value := range set {
		switch {
		case !uiStateKeyRE.MatchString(key):
			refused[key] = "The name must be rubban. and at most 100 letters, digits and _ . : -"
		case value == nil: // first, so what is deleted makes room for what is saved with it
			delete(s.Values, key)
			changed = true
		default:
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	size := len(`{"savedAt":1700000000000,"values":{}}`) + 1
	for key, value := range s.Values {
		size += entrySize(key, value)
	}
	for _, key := range keys {
		line, err := compactJSON(set[key])
		value := json.RawMessage(bytes.TrimRight(line, "\n"))
		old, had := s.Values[key]
		next := size + entrySize(key, value)
		if had {
			next -= entrySize(key, old)
		}
		switch {
		case err != nil:
			refused[key] = "The value is not JSON."
		case len(value) > uiStateValueLimit:
			refused[key] = "The value is larger than 256 KiB."
		case next > uiStateFileLimit:
			refused[key] = "Everything saved together would be larger than 4 MiB."
		default:
			s.Values[key], size, changed = value, next, true
		}
	}
	return refused, changed
}

// entrySize is what a key and its value take in the file: two quotes, a colon and a comma with them.
func entrySize(key string, value json.RawMessage) int { return len(key) + len(value) + 4 }
