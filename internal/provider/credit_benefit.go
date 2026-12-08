package provider

import "time"

// OpenAIAPIBillingURL starts the provider's own link/claim flow. Opening it
// never activates a benefit or changes the receiving organization.
const OpenAIAPIBillingURL = "https://platform.openai.com/settings/organization/billing/overview"

// UsageCreditBenefit is observed subscription metadata, not funded credit or
// usable quota. It may describe a claimable offer or the terms of a linked
// benefit. Monetary amounts are cents. Each reading has its own observation
// time, so a balance refresh cannot make an old eligibility decision current.
type UsageCreditBenefit struct {
	Name           string    `json:"name,omitempty"`
	Pool           string    `json:"pool,omitempty"`
	LinkObservedAt time.Time `json:"link_observed_at,omitzero"`
	Eligibility    string    `json:"eligibility"`
	LinkState      string    `json:"link_state"`
	Currency       string    `json:"currency,omitempty"`
	Claimable      *int64    `json:"claimable,omitempty"`
	PeriodCredit   *int64    `json:"period_credit,omitempty"`
	Cadence        string    `json:"cadence,omitempty"`
	ExpiresAt      time.Time `json:"expires_at,omitzero"`
	ObservedAt     time.Time `json:"observed_at"`
	// LinkHolder is the opaque account a linked organization names, used only
	// to match a browser receipt's terms to this link within one fetch.
	LinkHolder string `json:"-"`
	// FreshUntil is when a reading taken on every poll stops being current.
	// It covers the offer and link observations of that one read. Zero means
	// a one-off browser snapshot: each observation is current for five minutes.
	FreshUntil time.Time `json:"fresh_until,omitzero"`
}

// CurrentUntil is when an observation of this benefit stops being current.
func (b UsageCreditBenefit) CurrentUntil(observed time.Time) time.Time {
	if !b.FreshUntil.IsZero() {
		return b.FreshUntil
	}
	return observed.Add(5 * time.Minute)
}

func (b UsageCreditBenefit) current(observed, now time.Time) bool {
	return !observed.IsZero() && !observed.After(now) && now.Before(b.CurrentUntil(observed))
}

// State evaluates whether the reading is current and can be acted on.
func (b UsageCreditBenefit) State(now time.Time) string {
	if b.LinkState == "linked" {
		if !b.current(b.linkedObservedAt(), now) {
			return "unknown"
		}
		return "linked"
	}
	if !b.current(b.ObservedAt, now) {
		return "stale"
	}
	if b.Eligibility == "ineligible" {
		return "ineligible"
	}
	if b.Eligibility != "eligible" {
		return "unknown"
	}
	if !b.LinkObservedAt.IsZero() && !b.current(b.LinkObservedAt, now) {
		return "unknown"
	}
	if b.LinkState != "unlinked" || b.Currency != "USD" || b.Claimable == nil || *b.Claimable <= 0 ||
		b.PeriodCredit == nil || *b.PeriodCredit <= 0 || *b.Claimable > *b.PeriodCredit ||
		*b.PeriodCredit > 100_000_000_000 || (b.Cadence != "monthly" && b.Cadence != "annual") || b.ExpiresAt.IsZero() {
		return "unknown"
	}
	if !b.ExpiresAt.After(now) {
		return "expired"
	}
	return "claimable"
}

// Summary is shared by the tray and CLI. It never presents an offer as a
// remaining balance, or keeps an expired/stale claim action alive.
func (b UsageCreditBenefit) Summary(now time.Time) string {
	if b.quiet(now) {
		return ""
	}
	name := creditLabel(b.Name)
	switch b.State(now) {
	case "claimable":
		period := "month"
		if b.Cadence == "annual" {
			period = "year"
		}
		return name + "subscription benefit: Claim " + formatMinorUnits(int(*b.Claimable), b.Currency) + " in API credits (" +
			formatMinorUnits(int(*b.PeriodCredit), b.Currency) + "/" + period + ") · offer expires " + expiryTime(b.ExpiresAt, now) + "…"
	case "linked":
		return name + "subscription benefit: " + b.linkedSummary(now, false, time.Time{}, true)
	case "unknown":
		observed := b.linkedObservedAt()
		linkObserved := !b.LinkObservedAt.IsZero() && observed.Equal(b.LinkObservedAt)
		if b.LinkState == "linked" && !observed.IsZero() && !observed.After(now) {
			return name + "subscription benefit: " + b.linkedSummary(now, true, observed, linkObserved)
		}
		return name + "Check subscription benefit…"
	default:
		return name + "Check subscription benefit…"
	}
}

// periodStart is the earliest a grant for the period ending at ExpiresAt
// can have been made: one cadence earlier, with slack for month lengths and
// billing dates on month ends. Zero when the terms are incomplete.
func (b UsageCreditBenefit) periodStart() time.Time {
	if b.ExpiresAt.IsZero() {
		return time.Time{}
	}
	switch b.Cadence {
	case "monthly":
		return b.ExpiresAt.Add(-32 * 24 * time.Hour)
	case "annual":
		return b.ExpiresAt.Add(-367 * 24 * time.Hour)
	}
	return time.Time{}
}

// linkedObservedAt dates a linked reading by the older of its link and its
// terms, so a fresh link can't make old terms look current.
func (b UsageCreditBenefit) linkedObservedAt() time.Time {
	observed := b.LinkObservedAt
	if observed.IsZero() || (!b.ObservedAt.IsZero() && b.ObservedAt.Before(observed)) {
		observed = b.ObservedAt
	}
	return observed
}

// renewalCredit is the credit active linked terms say the next period adds,
// while the current period has not ended. An eligible reading's terms are an
// unclaimed offer, not a renewal.
func (b UsageCreditBenefit) renewalCredit(now time.Time) (string, bool) {
	if b.LinkState != "linked" || b.Eligibility == "eligible" || b.Currency != "USD" || b.PeriodCredit == nil ||
		*b.PeriodCredit <= 0 || (b.Cadence != "monthly" && b.Cadence != "annual") || !b.ExpiresAt.After(now) {
		return "", false
	}
	return formatMinorUnits(int(*b.PeriodCredit), b.Currency), true
}

func (b UsageCreditBenefit) linkedSummary(now time.Time, stale bool, observed time.Time, linkObserved bool) string {
	text := "linked"
	if stale {
		text = "last checked linked"
		if !linkObserved {
			text = "last benefit reading said linked"
		}
	}
	// Only an active subscription's terms describe renewals; an eligible
	// reading's terms are a claim offer, whose deadline is not a renewal.
	if b.Eligibility != "eligible" && b.Currency == "USD" && b.PeriodCredit != nil && *b.PeriodCredit > 0 &&
		(b.Cadence == "monthly" || b.Cadence == "annual") {
		period := "month"
		if b.Cadence == "annual" {
			period = "year"
		}
		credit := formatMinorUnits(int(*b.PeriodCredit), b.Currency)
		text += " · " + credit + "/" + period
		if !b.ExpiresAt.IsZero() {
			if b.ExpiresAt.After(now) && stale {
				text += " · last cycle end " + expiryTime(b.ExpiresAt, now)
			} else if b.ExpiresAt.After(now) {
				// OpenAI says linked grants renew at the subscription boundary,
				// provided the benefit and subscription remain eligible.
				text += " · next cycle's " + credit + " credit expected at renewal " + expiryTime(b.ExpiresAt, now) + " if eligible"
			} else {
				text += " · "
				if stale {
					text += "last cycle ended "
				} else {
					text += "cycle ended "
				}
				text += expiryTime(b.ExpiresAt, now)
				if !stale {
					text += " · Open OpenAI billing…"
				}
			}
		}
	}
	if stale {
		updated := "not updated since "
		if !linkObserved {
			updated = "benefit reading not updated since "
		}
		text += " · " + updated + shortDate(observed, now) + " · Open OpenAI billing…"
	}
	return text
}

// ActionURL opens an account-aware provider UI for the user to review. The
// collector does not accept action URLs from page messages or cached input.
func (b UsageCreditBenefit) ActionURL(now time.Time) string {
	state := b.State(now)
	if b.quiet(now) || (state == "linked" && b.ExpiresAt.After(now)) {
		return ""
	}
	return OpenAIAPIBillingURL
}

// quiet reports a benefit with nothing to act on. An ineligible account stays
// quiet when that reading ages: an old refusal is no reason to go and check.
func (b UsageCreditBenefit) quiet(now time.Time) bool {
	state := b.State(now)
	return state == "ineligible" || (state == "stale" && b.Eligibility == "ineligible")
}

func (b UsageCreditBenefit) Clone() UsageCreditBenefit {
	if b.Claimable != nil {
		n := *b.Claimable
		b.Claimable = &n
	}
	if b.PeriodCredit != nil {
		n := *b.PeriodCredit
		b.PeriodCredit = &n
	}
	return b
}
