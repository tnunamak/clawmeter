package claudeweb

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Claude Code's own usage response (/api/oauth/usage) has a "maple_sundial"
// field for the Duet bonus. As of 2026-12-07 it is null for every account, so
// the bonus is read only through the browser extension. Clawmeter records
// when that field starts holding something, and shows it, so we can see the
// real data before letting it allow Duet work. It never opens the gate: an
// OAuth reading's account binding and ordering against the browser's
// readings are unproven until then.

// oauthDuetReport is the last time a Claude source's OAuth usage read held a
// Duet bonus, for the organization it was read for.
type oauthDuetReport struct {
	Version    int       `json:"version"`
	Target     string    `json:"target"`
	MatchSalt  string    `json:"match_salt"`
	MatchHash  string    `json:"match_hash"`
	ReportedAt time.Time `json:"reported_at"`
	// Readable says whether the bonus had the shape claude.ai's has.
	Readable bool `json:"readable"`
}

// RecordOAuthDuet notes that target's OAuth usage read, for organization
// orgUUID, held a Duet bonus. A null or missing field records nothing.
func RecordOAuthDuet(target, orgUUID string, raw json.RawMessage, at time.Time) error {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return nil
	}
	if orgUUID == "" || !validResetCreditsTarget(target) || at.IsZero() {
		return errDuetIgnored
	}
	var bonus DuetBonusPayload
	readable := json.Unmarshal(raw, &bonus) == nil
	if readable {
		_, err := bonus.reading(target, orgUUID, at)
		readable = err == nil
	}
	salt, err := randomHex()
	if err != nil {
		return err
	}
	data, err := json.Marshal(oauthDuetReport{Version: duetSchemaVersion, Target: target, MatchSalt: salt,
		MatchHash: AccountHash(salt, orgUUID), ReportedAt: at.UTC(), Readable: readable})
	if err != nil {
		return err
	}
	path, err := oauthDuetPathFor(target)
	if err != nil {
		return err
	}
	return writePrivateFile(path, data)
}

// oauthDuetReportedAt is when target's OAuth usage read last held a Duet
// bonus for orgUUID, or nil.
func oauthDuetReportedAt(target, orgUUID string) *time.Time {
	path, err := oauthDuetPathFor(target)
	if err != nil || orgUUID == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var report oauthDuetReport
	if json.Unmarshal(data, &report) != nil || report.Version != duetSchemaVersion || report.Target != target ||
		report.ReportedAt.IsZero() || report.MatchHash != AccountHash(report.MatchSalt, orgUUID) {
		return nil
	}
	return &report.ReportedAt
}

func oauthDuetPathFor(target string) (string, error) {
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
