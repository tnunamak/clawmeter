package claudeweb

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// SaveOAuthDuet records the Duet bonus from the Claude Code login's own usage
// read (/api/oauth/usage), which has a "maple_sundial" field of the same
// shape as claude.ai's. As of 2026-12-07 that field is null for every
// account, so the bonus is read only through the browser extension. When
// Anthropic fills it in, a readable bonus becomes a reading for target
// without a browser.
//
// OAuth readings are kept in their own file, apart from the extension's, so
// the two writers never replace each other's evidence. DuetBonusFor takes the
// newer of the two, and the extension's reading wins a tie, so a browser read
// with no bonus still stops Duet work unless a strictly later OAuth read has
// one.
//
// A null or missing field says nothing about the bonus claude.ai reports, so
// it writes nothing. A field or time Clawmeter can't read returns an error
// and writes nothing: a shape Anthropic changed must not keep stopping Duet
// work that the extension sees is allowed.
func SaveOAuthDuet(target, orgUUID string, raw json.RawMessage, observedAt, now time.Time) error {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return nil
	}
	if orgUUID == "" || !validResetCreditsTarget(target) {
		return errDuetIgnored
	}
	if observedAt.IsZero() || observedAt.After(now) || now.Sub(observedAt) >= DuetMaxAge {
		return fmt.Errorf("%w: observation time", errDuetInvalid)
	}
	// The usage read carries more fields than the bonus needs; keep those
	// the extension forwards.
	var bonus DuetBonusPayload
	if err := json.Unmarshal(raw, &bonus); err != nil {
		return fmt.Errorf("%w: %v", errDuetInvalid, err)
	}
	reading, err := bonus.reading(target, orgUUID, observedAt)
	if err != nil {
		return fmt.Errorf("%w: %v", errDuetInvalid, err)
	}
	path, err := duetOAuthPathFor(target)
	if err != nil {
		return err
	}
	// Two pollers can race; a delayed older reading must not replace a newer
	// one. A race that still slips through only swaps two OAuth readings
	// taken within one poll of each other.
	if saved, err := readDuetFile(path, target); err == nil && !reading.ObservedAt.After(saved.ObservedAt) {
		return nil
	}
	data, err := json.Marshal(reading)
	if err != nil {
		return err
	}
	return writePrivateFile(path, data)
}

func duetOAuthPathFor(target string) (string, error) {
	if !validResetCreditsTarget(target) {
		return "", fmt.Errorf("invalid Duet source")
	}
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	sourceHash := sha256.Sum256([]byte(target))
	return filepath.Join(dir, "claude-duet-oauth-"+hex.EncodeToString(sourceHash[:8])+".json"), nil
}

// newerDuet returns the reading to judge: the later of the extension's and
// the OAuth reading, the extension's on a tie. Either may be nil.
func newerDuet(extension, oauth *DuetReading) *DuetReading {
	if oauth == nil || (extension != nil && !oauth.ObservedAt.After(extension.ObservedAt)) {
		return extension
	}
	return oauth
}

func readOAuthDuetFor(target string) (DuetReading, error) {
	path, err := duetOAuthPathFor(target)
	if err != nil {
		return DuetReading{}, err
	}
	reading, err := readDuetFile(path, target)
	if err == nil && reading.Revoked {
		return DuetReading{}, errors.New("invalid saved OAuth Duet reading")
	}
	return reading, err
}
