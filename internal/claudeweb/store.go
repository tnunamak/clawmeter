package claudeweb

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// GrantSummary is the saved browser reset snapshot for one Claude source.
// MatchHash is AccountHash(MatchSalt, org) for the organization the browser
// proved, so a later account switch in that source invalidates the snapshot.
type GrantSummary struct {
	// Credits are weekly resets, one expiry each; FableCredits are Fable
	// resets, which refill only the Fable allowance.
	Credits            []time.Time `json:"credits,omitempty"`
	FableCredits       []time.Time `json:"fable_credits,omitempty"`
	// Typed is true when every grant was read with its kind. A reading
	// from an older extension, or saved before Clawmeter told the kinds
	// apart, has Fable resets mixed into Credits.
	Typed bool `json:"typed,omitempty"`
	ObservedAt         time.Time   `json:"observed_at"`
	ResetCreditsTarget string      `json:"reset_credits_target"`
	MatchSalt          string      `json:"match_salt"`
	MatchHash          string      `json:"match_hash"`
	// NextCreditAt is when the plan's monthly API credit next grants, as the
	// organization reported it with these grants; nil when it did not.
	NextCreditAt *time.Time `json:"next_credit_at,omitempty"`
}

// MatchesOrg reports whether the snapshot was taken for orgUUID.
func (g GrantSummary) MatchesOrg(orgUUID string) bool {
	return orgUUID != "" && g.MatchSalt != "" && g.MatchHash == AccountHash(g.MatchSalt, orgUUID)
}

// ReadSummaryFor returns the saved snapshot for a Claude source key. Callers
// must still check MatchesOrg against the source's current organization.
func ReadSummaryFor(target string) (GrantSummary, error) {
	path, err := summaryPathFor(target)
	if err != nil {
		return GrantSummary{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return GrantSummary{}, err
	}
	var summary GrantSummary
	if err := json.Unmarshal(data, &summary); err != nil {
		return GrantSummary{}, err
	}
	if summary.ObservedAt.IsZero() || len(summary.Credits)+len(summary.FableCredits) > 100 || summary.MatchSalt == "" || summary.MatchHash == "" || summary.ResetCreditsTarget != target {
		return GrantSummary{}, fmt.Errorf("invalid saved reset inventory")
	}
	for _, expiry := range append(append([]time.Time(nil), summary.Credits...), summary.FableCredits...) {
		if expiry.IsZero() {
			return GrantSummary{}, fmt.Errorf("invalid saved reset inventory")
		}
	}
	return summary, nil
}

// NextCreditAt returns when the plan behind a Claude source next grants its
// monthly API credit, if that is still ahead and was read for orgUUID, the
// source's current organization.
func NextCreditAt(target, orgUUID string) (time.Time, bool) {
	summary, err := ReadSummaryFor(target)
	if err != nil || !summary.MatchesOrg(orgUUID) || summary.NextCreditAt == nil || !summary.NextCreditAt.After(time.Now()) {
		return time.Time{}, false
	}
	return *summary.NextCreditAt, true
}

// WriteSummary stores a summary under its own ResetCreditsTarget.
func WriteSummary(summary GrantSummary) error {
	if len(summary.Credits)+len(summary.FableCredits) > 100 {
		return fmt.Errorf("too many reset credits")
	}
	path, err := summaryPathFor(summary.ResetCreditsTarget)
	if err != nil {
		return err
	}
	sort.Slice(summary.Credits, func(i, j int) bool { return summary.Credits[i].Before(summary.Credits[j]) })
	sort.Slice(summary.FableCredits, func(i, j int) bool { return summary.FableCredits[i].Before(summary.FableCredits[j]) })
	data, err := json.Marshal(summary)
	if err != nil {
		return fmt.Errorf("encode reset inventory: %w", err)
	}
	return writePrivateFile(path, data)
}

func summaryPathFor(target string) (string, error) {
	if !validResetCreditsTarget(target) {
		return "", fmt.Errorf("invalid reset-credit source")
	}
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	sourceHash := sha256.Sum256([]byte(target))
	return filepath.Join(dir, "claude-web-resets-"+hex.EncodeToString(sourceHash[:8])+".json"), nil
}

func stateDir() (string, error) {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("find user cache directory: %w", err)
	}
	return filepath.Join(cacheDir, "clawmeter"), nil
}

func writePrivateFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create Clawmeter state directory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".claude-web-*")
	if err != nil {
		return fmt.Errorf("create %s: %w", filepath.Base(path), err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("protect %s: %w", filepath.Base(path), err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("finish %s: %w", filepath.Base(path), err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("save %s: %w", filepath.Base(path), err)
	}
	return nil
}
