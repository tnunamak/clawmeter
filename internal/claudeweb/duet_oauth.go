package claudeweb

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// SaveOAuthDuet records the Duet bonus from the Claude Code login's own usage
// read (/api/oauth/usage), which has a "maple_sundial" field of the same
// shape as claude.ai's. As of 2026-12-07 that field is null for every
// account, so the bonus is read only through the browser extension. When
// Anthropic fills it in, a readable bonus becomes a reading for target
// without a browser, under the same gate and ordering rules as an extension
// post.
//
// A null or missing field says nothing about the bonus claude.ai reports, so
// it never revokes the extension's reading. A field Clawmeter can't read
// returns an error and leaves the saved reading alone: a shape Anthropic
// changed must not keep stopping Duet work that the extension sees is
// allowed.
func SaveOAuthDuet(target, orgUUID string, raw json.RawMessage, observedAt, now time.Time) error {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return nil
	}
	if orgUUID == "" || !validResetCreditsTarget(target) {
		return errDuetIgnored
	}
	// The usage read carries more fields than the bonus needs; keep those
	// the extension forwards.
	var bonus DuetBonusPayload
	if err := json.Unmarshal(raw, &bonus); err != nil {
		return fmt.Errorf("%w: %v", errDuetInvalid, err)
	}
	if _, err := bonus.reading(target, orgUUID, observedAt); err != nil {
		return fmt.Errorf("%w: %v", errDuetInvalid, err)
	}
	forwarded, err := json.Marshal(bonus)
	if err != nil {
		return err
	}
	payload := extensionDuetPayload{ObservedAt: observedAt.UTC().Format(time.RFC3339Nano), Organization: orgUUID, Bonus: forwarded}
	return saveDuet(payload, func() []Account { return []Account{{Key: target, OrgUUID: orgUUID}} }, now)
}
