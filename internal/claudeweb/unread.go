package claudeweb

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Unread diagnostics contain only literal parser vocabulary, a pool hash,
// and the observation time. They never contain answer fields or account names.
type unreadDiagnostic struct {
	Pool    string `json:"pool"`
	Part    string `json:"part"`
	Field   string `json:"field"`
	Problem string `json:"problem"`
	At      string `json:"at"`
}

func unreadPath() (string, error) {
	dir, err := stateDir()
	return filepath.Join(dir, "claude-api-unread.json"), err
}

func validUnreadField(part, field string) bool {
	// Keep this finite vocabulary in step with the parser and popup.
	fields := map[string][]string{
		"organizations": {"organizations", "id", "capabilities"},
		"balance":       {"balance", "amount", "amount_without_scoped_credits", "currency", "balance.credits: exponent", "computed balance"},
		"spend":         {"amount", "resets_at"},
		"workspaces":    {"workspaces"},
		"daily costs":   {"costs"},
	}
	if part == "balance" {
		for _, list := range []string{"tranches", "promo_tranches"} {
			fields[part] = append(fields[part], list)
			for _, name := range []string{"granted_amount_minor_units", "remaining_amount_minor_units", "granted_at", "expires_at"} {
				fields[part] = append(fields[part], list+": "+name)
			}
		}
	}
	if part == "daily costs" {
		for _, kind := range []string{"costs", "web_search_costs", "code_execution_costs", "session_usage_costs"} {
			fields[part] = append(fields[part], kind, kind+": date", kind+": total")
		}
	}
	for _, name := range fields[part] {
		if name == field {
			return true
		}
	}
	return false
}

func validUnreadProblem(problem string) bool {
	switch problem {
	case "missing", "null", "text instead of a number", "a number instead of text", "not a whole number", "negative",
		"a list expected", "too many", "not a date", "larger than granted", "unknown form":
		return true
	}
	return false
}

func decodeUnread(raw []byte, now time.Time, fresh bool) ([]unreadDiagnostic, error) {
	var entries []unreadDiagnostic
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var trailing any
	if decoder.Decode(&entries) != nil || decoder.Decode(&trailing) != io.EOF || entries == nil || len(entries) > 20 {
		return nil, errors.New("invalid unread diagnostics")
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		if !poolIDPattern.MatchString(entry.Pool) || seen[entry.Pool] || !validUnreadField(entry.Part, entry.Field) || !validUnreadProblem(entry.Problem) {
			return nil, errors.New("invalid unread diagnostics")
		}
		observed, err := time.Parse(time.RFC3339Nano, entry.At)
		if err != nil || observed.IsZero() {
			return nil, errors.New("invalid unread diagnostics")
		}
		if fresh {
			if _, err = extensionObservedAt(entry.At, now); err != nil {
				return nil, err
			}
		}
		seen[entry.Pool] = true
	}
	return entries, nil
}

func writeUnread(entries []unreadDiagnostic) error {
	path, err := unreadPath()
	if err != nil {
		return err
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	return writePrivateFile(path, data)
}

const unreadMaxAge = 7 * 24 * time.Hour

// mergeUnread changes only the organizations a check reports on. A report
// older than what is saved for its organization, a failure or an answer that
// was read, changes nothing. The newest 20 are kept. Called under the
// extension handler's mutex.
func mergeUnread(entries []unreadDiagnostic, now time.Time) error {
	path, err := unreadPath()
	if err != nil {
		return err
	}
	saved := map[string]unreadDiagnostic{}
	changed := false
	// A file that cannot be read is written anew.
	if raw, err := os.ReadFile(path); err == nil {
		old, _ := decodeUnread(raw, time.Time{}, false)
		for _, entry := range old {
			if now.Sub(entry.observed()) > unreadMaxAge {
				changed = true
				continue
			}
			saved[entry.Pool] = entry
		}
	}
	for _, entry := range entries {
		at := entry.observed()
		if answered, _ := savedAPICredits(entry.Pool, now); answered.After(at) {
			continue
		}
		if old, ok := saved[entry.Pool]; ok && old.observed().After(at) {
			continue
		}
		saved[entry.Pool], changed = entry, true
	}
	if !changed {
		return nil
	}
	merged := slices.SortedFunc(maps.Values(saved), func(a, b unreadDiagnostic) int {
		return cmp.Or(b.observed().Compare(a.observed()), cmp.Compare(a.Pool, b.Pool))
	})
	return writeUnread(merged[:min(len(merged), 20)])
}

// observed is the entry's time; decodeUnread admits none that does not parse.
func (d unreadDiagnostic) observed() time.Time {
	at, _ := time.Parse(time.RFC3339Nano, d.At)
	return at
}

// Called under the extension handler's mutex after an answer was read.
// An older observation must not clear a newer failure.
func clearUnread(pool string, observed time.Time) error {
	path, err := unreadPath()
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	entries, err := decodeUnread(raw, time.Time{}, false)
	if err != nil {
		return err
	}
	kept := make([]unreadDiagnostic, 0, len(entries))
	for _, entry := range entries {
		if observed.Sub(entry.observed()) <= unreadMaxAge && (entry.Pool != pool || observed.Before(entry.observed())) {
			kept = append(kept, entry)
		}
	}
	if len(kept) == len(entries) {
		return nil
	}
	return writeUnread(kept)
}
