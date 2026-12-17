package claudeweb

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The Claude Duet weekly bonus is promotional credit that Claude Duet spends
// before the plan's limits. claude.ai reports it in the same usage response
// the extension already reads for reset grants, under the "maple_sundial"
// key. When a week's bonus is gone, Duet spends the plan's limits, so a
// consumer may start Duet work only while DuetBonus.DispatchAllowed is true.
//
// The gate assumes a consumer contract: the consumer reads the flag at least
// once every DuetRecheckInterval while Duet work runs, and stops that work
// within DuetStopLatency of the flag turning false. Under that contract, Duet
// can spend at most DuetExposure of work on a balance Clawmeter last saw.
const (
	// DuetMaxAge is how long a reading counts. The extension reads claude.ai
	// every minute from an open tab, so a live tab is never more than about a
	// minute old; three minutes tolerates one missed read and clock jitter.
	DuetMaxAge = 3 * time.Minute
	// DuetRecheckInterval and DuetStopLatency are the consumer contract.
	DuetRecheckInterval = time.Minute
	DuetStopLatency     = time.Minute
	// DuetExposure is the longest Duet can run on one reading's balance.
	DuetExposure = DuetMaxAge + DuetRecheckInterval + DuetStopLatency
	// DuetWorstSpendPerMinuteUSD is the assumed worst case for one Duet
	// session: an uncached 200k-token prompt on Claude Opus 5.5 (the costliest
	// model the bonus covers; $5 per million tokens to write the cache) every
	// 12 seconds. Realistic heavy sessions read the cache and spend under $1 a
	// minute.
	DuetWorstSpendPerMinuteUSD = 5.0
	// DuetMaxSessions is the assumed number of concurrent Duet sessions per
	// account.
	DuetMaxSessions = 2
	// DuetMarginUSD is the balance kept in reserve. The owner chose to spend
	// the bonus down to $0, so there is no reserve. A reading up to
	// DuetExposure old can overshoot by up to the worst-case spend over that
	// window (5 min x $5/min x 2 sessions = $50), which would land in the
	// plan's limits.
	DuetMarginUSD = 0.0
)

// Reasons DuetBonus.DispatchAllowed is false.
const (
	DuetOK            = "ok"
	DuetNoReading     = "no_reading"
	DuetSignedOut     = "signed_out"
	DuetStale         = "stale"
	DuetWeekReset     = "week_reset"
	DuetResetUnknown  = "reset_unknown"
	DuetEnding        = "promotion_ending"
	DuetEnded         = "promotion_ended"
	DuetUnavailable   = "unavailable"
	DuetBelowMargin   = "below_margin"
	duetAvailable     = "available"
	duetSchemaVersion = 1
)

// DuetBonusPayload is the extension's copy of claude.ai's "maple_sundial"
// object. Amounts are US dollars. Optional fields are pointers so a missing
// value never reads as zero.
type DuetBonusPayload struct {
	LimitDollars          *float64 `json:"limit_dollars"`
	RemainingDollars      *float64 `json:"remaining_dollars"`
	ResetsAt              *string  `json:"resets_at"`
	EndsAt                *string  `json:"ends_at"`
	State                 *string  `json:"state"`
	LockedReason          *string  `json:"locked_reason"`
	DailyRemainingDollars *float64 `json:"daily_remaining_dollars"`
}

// DuetReading is one saved Duet bonus reading for a Claude source. MatchHash
// binds it to the organization the browser read, as for GrantSummary.
type DuetReading struct {
	Version    int       `json:"version"`
	Target     string    `json:"target"`
	MatchSalt  string    `json:"match_salt"`
	MatchHash  string    `json:"match_hash"`
	ObservedAt time.Time `json:"observed_at"`
	// Balance is what Duet can spend now: the weekly remainder, or the daily
	// remainder when claude.ai reports a smaller one.
	Balance      float64    `json:"balance"`
	WeeklyCredit float64    `json:"weekly_credit"`
	ResetsAt     *time.Time `json:"resets_at,omitempty"`
	EndsAt       *time.Time `json:"ends_at,omitempty"`
	State        string     `json:"state"`
	Locked       bool       `json:"locked"`
	// Revoked marks a usage read that had no bonus, or one Clawmeter
	// couldn't read. It carries no balance; it is kept, with its time, so a
	// delayed older reading can't bring the balance back.
	Revoked bool `json:"revoked,omitempty"`
}

// DuetBonus is the Duet bonus of one Claude source as of a moment. Balance,
// WeeklyCredit and WeekResetsAt are set only while Live: a stale, missing or
// signed-out reading shows no number.
type DuetBonus struct {
	ObservedAt      *time.Time `json:"observed_at,omitempty"`
	Balance         *float64   `json:"balance,omitempty"`
	WeeklyCredit    *float64   `json:"weekly_credit,omitempty"`
	WeekResetsAt    *time.Time `json:"week_resets_at,omitempty"`
	Live            bool       `json:"live"`
	SignedOut       bool       `json:"signed_out"`
	DispatchAllowed bool       `json:"duet_dispatch_allowed"`
	// Reason says why DispatchAllowed is false, or "ok".
	Reason     string  `json:"reason"`
	MaxAgeSecs int     `json:"max_age_seconds"`
	MarginUSD  float64 `json:"margin_usd"`
	// OAuthReportedAt is when Claude Code's own usage read last had a
	// non-null Duet field for this organization, readable or not. It is shown, never used to allow Duet
	// work; see RecordOAuthDuet.
	OAuthReportedAt *time.Time `json:"oauth_reported_at,omitempty"`
	// Known is false when Clawmeter has never read a Duet bonus for this
	// source; the human surfaces then say nothing about Duet.
	Known bool `json:"-"`
}

func (p DuetBonusPayload) reading(target, organization string, observedAt time.Time) (DuetReading, error) {
	money := func(value *float64) bool {
		return value != nil && !math.IsNaN(*value) && !math.IsInf(*value, 0) && *value >= 0 && *value <= 1e6
	}
	if !money(p.LimitDollars) || !money(p.RemainingDollars) || p.State == nil || *p.State == "" || len(*p.State) > 64 {
		return DuetReading{}, fmt.Errorf("invalid Duet bonus")
	}
	if p.DailyRemainingDollars != nil && !money(p.DailyRemainingDollars) {
		return DuetReading{}, fmt.Errorf("invalid Duet daily remainder")
	}
	when := func(value *string) (*time.Time, error) {
		if value == nil {
			return nil, nil
		}
		parsed, err := time.Parse(time.RFC3339Nano, *value)
		if err != nil {
			return nil, err
		}
		return &parsed, nil
	}
	resetsAt, err := when(p.ResetsAt)
	if err != nil {
		return DuetReading{}, fmt.Errorf("invalid Duet reset time")
	}
	endsAt, err := when(p.EndsAt)
	if err != nil {
		return DuetReading{}, fmt.Errorf("invalid Duet end time")
	}
	balance := *p.RemainingDollars
	if p.DailyRemainingDollars != nil {
		balance = math.Min(balance, *p.DailyRemainingDollars)
	}
	salt, err := randomHex()
	if err != nil {
		return DuetReading{}, err
	}
	return DuetReading{
		Version: duetSchemaVersion, Target: target, MatchSalt: salt, MatchHash: AccountHash(salt, organization),
		ObservedAt: observedAt, Balance: balance, WeeklyCredit: *p.LimitDollars,
		ResetsAt: resetsAt, EndsAt: endsAt, State: *p.State, Locked: p.LockedReason != nil,
	}, nil
}

// EvaluateDuet decides what a source's saved reading means at now. reading
// is nil when there is none for the source's current organization; signedOut
// is when the extension last found claude.ai signed out, or zero.
func EvaluateDuet(reading *DuetReading, signedOut, now time.Time) DuetBonus {
	out := DuetBonus{MaxAgeSecs: int(DuetMaxAge / time.Second), MarginUSD: DuetMarginUSD, Reason: DuetNoReading}
	if reading != nil && reading.Revoked {
		reading = nil
	}
	if reading == nil {
		if !signedOut.IsZero() && now.Sub(signedOut) < DuetMaxAge {
			out.SignedOut, out.Reason = true, DuetSignedOut
		}
		return out
	}
	observed := reading.ObservedAt
	out.Known, out.ObservedAt = true, &observed
	switch age := now.Sub(observed); {
	case !signedOut.IsZero() && !signedOut.Before(observed):
		// A sign-out at the same moment as the reading wins.
		out.SignedOut, out.Reason = true, DuetSignedOut
		return out
	case age < 0 || age >= DuetMaxAge:
		out.Reason = DuetStale
		return out
	case reading.ResetsAt != nil && !now.Before(*reading.ResetsAt):
		// The week this reading describes has ended; its balance is gone.
		out.Reason = DuetWeekReset
		return out
	case reading.EndsAt != nil && !now.Before(*reading.EndsAt):
		// The promotion is over; no balance is left to spend.
		out.Reason = DuetEnded
		return out
	}
	balance, weekly := reading.Balance, reading.WeeklyCredit
	out.Live, out.Balance, out.WeeklyCredit, out.WeekResetsAt = true, &balance, &weekly, reading.ResetsAt
	switch {
	case reading.ResetsAt == nil:
		out.Reason = DuetResetUnknown
	case reading.EndsAt == nil || !now.Add(DuetExposure).Before(*reading.EndsAt):
		// After the promotion ends no credit comes back, so the last exposure
		// window before the end is not safe either.
		out.Reason = DuetEnding
	case reading.State != duetAvailable || reading.Locked:
		out.Reason = DuetUnavailable
	case reading.Balance <= DuetMarginUSD:
		out.Reason = DuetBelowMargin
	default:
		out.DispatchAllowed, out.Reason = true, DuetOK
	}
	return out
}

// DuetBonusFor returns the Duet bonus of the Claude source target, signed in
// to orgUUID, as of now. Every read goes to the saved file, so the answer is
// never older than the reading itself.
func DuetBonusFor(target, orgUUID string, now time.Time) DuetBonus {
	reading, err := ReadDuetFor(target)
	var current *DuetReading
	if err == nil && orgUUID != "" && reading.MatchHash == AccountHash(reading.MatchSalt, orgUUID) {
		current = &reading
	}
	bonus := EvaluateDuet(current, duetSignedOutAt(), now)
	bonus.OAuthReportedAt = oauthDuetReportedAt(target, orgUUID)
	return bonus
}

// ReadDuetFor returns the saved Duet reading of a Claude source key. Callers
// must still check its organization; DuetBonusFor does.
func ReadDuetFor(target string) (DuetReading, error) {
	path, err := duetPathFor(target)
	if err != nil {
		return DuetReading{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return DuetReading{}, err
	}
	var reading DuetReading
	if err := json.Unmarshal(data, &reading); err != nil {
		return DuetReading{}, err
	}
	if reading.Version != duetSchemaVersion || reading.Target != target || reading.ObservedAt.IsZero() || reading.MatchSalt == "" || reading.MatchHash == "" {
		return DuetReading{}, fmt.Errorf("invalid saved Duet reading")
	}
	return reading, nil
}

func writeDuet(reading DuetReading) error {
	path, err := duetPathFor(reading.Target)
	if err != nil {
		return err
	}
	data, err := json.Marshal(reading)
	if err != nil {
		return err
	}
	return writePrivateFile(path, data)
}

func duetPathFor(target string) (string, error) {
	if !validResetCreditsTarget(target) {
		return "", fmt.Errorf("invalid Duet source")
	}
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	sourceHash := sha256.Sum256([]byte(target))
	return filepath.Join(dir, "claude-duet-"+hex.EncodeToString(sourceHash[:8])+".json"), nil
}

func duetSignedOutPath() (string, error) {
	dir, err := stateDir()
	return filepath.Join(dir, "claude-duet-signed-out.json"), err
}

// duetSignedOutAt is when the extension last found every claude.ai session
// signed out, or zero.
func duetSignedOutAt() time.Time {
	path, err := duetSignedOutPath()
	if err != nil {
		return time.Time{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}
	}
	var marker struct {
		At time.Time `json:"at"`
	}
	if json.Unmarshal(data, &marker) != nil {
		return time.Time{}
	}
	return marker.At
}

// writeDuetSignedOut records a sign-out, unless a later one is recorded.
func writeDuetSignedOut(at time.Time) error {
	if !at.After(duetSignedOutAt()) {
		return nil
	}
	path, err := duetSignedOutPath()
	if err != nil {
		return err
	}
	data, err := json.Marshal(struct {
		At time.Time `json:"at"`
	}{at})
	if err != nil {
		return err
	}
	return writePrivateFile(path, data)
}

// extensionDuetPayload is what the extension posts to /v1/duet-bonus: one
// organization's bonus, that organization's usage with no bonus in it (Bonus
// nil), or that claude.ai is signed out.
type extensionDuetPayload struct {
	ObservedAt   string `json:"observed_at"`
	Organization string `json:"organization"`
	// Bonus is decoded only once the organization is matched, so a bonus
	// Clawmeter can't read still revokes that source's last reading.
	Bonus     json.RawMessage `json:"bonus"`
	SignedOut bool            `json:"signed_out"`
}

// absent reports whether the post says the usage read had no bonus.
func (p extensionDuetPayload) absent() bool {
	return len(p.Bonus) == 0 || strings.TrimSpace(string(p.Bonus)) == "null"
}

func decodeDuetBonus(raw json.RawMessage) (DuetBonusPayload, error) {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	var bonus DuetBonusPayload
	var trailing any
	if decoder.Decode(&bonus) != nil || decoder.Decode(&trailing) != io.EOF {
		return DuetBonusPayload{}, fmt.Errorf("invalid Duet bonus")
	}
	return bonus, nil
}

var (
	errDuetIgnored = errors.New("Duet reading for an untracked organization")
	errDuetInvalid = errors.New("unreadable Duet reading")
	errDuetAbsent  = errors.New("no Duet bonus in the usage read")
)

// saveDuet stores one extension post, judged on the receiver's clock now.
// It returns errDuetIgnored for an organization no Claude source tracks,
// errDuetInvalid for a post it can't read, and any other error for a failed
// write.
func saveDuet(payload extensionDuetPayload, accounts func() []Account, now time.Time) error {
	observedAt, timeErr := extensionObservedAt(payload.ObservedAt, now)
	if payload.SignedOut {
		if timeErr != nil || payload.Organization != "" || !payload.absent() {
			return errDuetInvalid
		}
		return writeDuetSignedOut(earlier(observedAt, now))
	}
	if payload.Organization == "" {
		return errDuetInvalid
	}
	var matches []Account
	if accounts != nil {
		for _, account := range accounts() {
			if account.OrgUUID == payload.Organization && validResetCreditsTarget(account.Key) {
				matches = append(matches, account)
			}
		}
	}
	target := ""
	if len(matches) == 1 {
		target = matches[0].Key
	}
	var reading DuetReading
	var err error
	switch {
	case timeErr != nil:
		// A reading with a time Clawmeter can't read or accept still comes
		// from a usage read of this organization; it revokes as of now.
		observedAt, err = now, fmt.Errorf("%w: %v", errDuetInvalid, timeErr)
	case payload.absent():
		err = errDuetAbsent
	case observedAt.After(now):
		// The extension runs on this computer, so a reading dated after it
		// arrived has a time Clawmeter can't trust.
		err = fmt.Errorf("%w: reading dated in the future", errDuetInvalid)
	default:
		if bonus, decodeErr := decodeDuetBonus(payload.Bonus); decodeErr != nil {
			err = fmt.Errorf("%w: %v", errDuetInvalid, decodeErr)
		} else if reading, err = bonus.reading(target, payload.Organization, observedAt); err != nil {
			err = fmt.Errorf("%w: %v", errDuetInvalid, err)
		}
	}
	if target == "" {
		if errors.Is(err, errDuetInvalid) {
			return err
		}
		return errDuetIgnored
	}
	saved, savedErr := ReadDuetFor(target)
	if err != nil {
		// A usage read with no bonus, or one Clawmeter can't read, revokes
		// the saved reading at once, whatever its order: stopping is always
		// safe. The revocation keeps the latest time seen, so only a reading
		// strictly after it can restore a balance.
		revokedAt := earlier(observedAt, now)
		if savedErr == nil && saved.ObservedAt.After(revokedAt) {
			revokedAt = saved.ObservedAt
		}
		if writeErr := writeDuetRevoked(target, payload.Organization, revokedAt); writeErr != nil {
			return writeErr
		}
		if errors.Is(err, errDuetAbsent) {
			return nil
		}
		return err
	}
	// A delayed reading, for example from another browser profile, must not
	// replace a newer one, and only a strictly later one replaces a
	// revocation.
	if savedErr == nil && (saved.ObservedAt.After(observedAt) || (saved.Revoked && !observedAt.After(saved.ObservedAt))) {
		return nil
	}
	return writeDuet(reading)
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// writeDuetRevoked saves a dated reading with no balance for target.
func writeDuetRevoked(target, organization string, observedAt time.Time) error {
	salt, err := randomHex()
	if err != nil {
		return err
	}
	return writeDuet(DuetReading{Version: duetSchemaVersion, Target: target, MatchSalt: salt,
		MatchHash: AccountHash(salt, organization), ObservedAt: observedAt, Revoked: true})
}

// Summary is the one line the plain output and the tray show for a Duet
// bonus, or "" when Clawmeter has never read one for the source.
func (bonus DuetBonus) Summary() string {
	oauth := ""
	if bonus.OAuthReportedAt != nil {
		oauth = " · Claude Code last sent a Duet field " + bonus.OAuthReportedAt.Local().Format("Jan 2 15:04") + " (not used to allow Duet)"
	}
	if !bonus.Known && !bonus.SignedOut {
		if oauth != "" {
			return "Claude Duet bonus: no browser reading" + oauth
		}
		return ""
	}
	if !bonus.Live {
		return "Claude Duet bonus: no reading" + oauth
	}
	line := fmt.Sprintf("Claude Duet bonus: %s of %s left", dollars(*bonus.Balance), dollars(*bonus.WeeklyCredit))
	if bonus.WeekResetsAt != nil {
		line += " (resets " + bonus.WeekResetsAt.Local().Format("Mon 15:04") + ")"
	}
	if !bonus.DispatchAllowed {
		line += " · Duet paused: " + duetReasonText(bonus.Reason)
	}
	return line + oauth
}

// duetReasonText says in words why Duet work is paused on a live reading.
func duetReasonText(reason string) string {
	switch reason {
	case DuetBelowMargin:
		return fmt.Sprintf("%s or less left", dollars(DuetMarginUSD))
	case DuetResetUnknown:
		return "weekly reset time unknown"
	case DuetEnding:
		return "promotion ends soon"
	case DuetUnavailable:
		return "bonus not available"
	}
	return reason
}

func dollars(amount float64) string {
	if amount == float64(int64(amount)) {
		return "$" + strconv.FormatInt(int64(amount), 10)
	}
	return fmt.Sprintf("$%.2f", amount)
}
