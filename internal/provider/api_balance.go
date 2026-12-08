package provider

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// UsageAPICreditBalance is a reported balance with dated grant expiries. It
// carries no spend rate: the billing endpoint does not report a burn history.
type UsageAPICreditBalance struct {
	Pool       string            `json:"pool"`
	Name       string            `json:"name"`
	Currency   string            `json:"currency"`
	Balance    int64             `json:"balance"`
	ObservedAt time.Time         `json:"observed_at"`
	Grants     []APICreditExpiry `json:"grants"`
}

type APICreditExpiry struct {
	Remaining int64     `json:"remaining"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
	// SubscriptionBenefit marks the grant a linked ChatGPT subscription paid
	// into this organization for the current period. See MarkBenefitGrants.
	SubscriptionBenefit bool `json:"subscription_benefit,omitempty"`
	// Granted and GrantedAt are the receipt's original amount and grant time.
	// They are evidence for MarkBenefitGrants only and are not displayed.
	Granted   int64     `json:"-"`
	GrantedAt time.Time `json:"-"`
}

type APICreditExpiryGroup struct {
	ExpiresAt           time.Time `json:"expires_at"`
	Remaining           int64     `json:"remaining"`
	Count               int       `json:"count"`
	SubscriptionBenefit bool      `json:"subscription_benefit,omitempty"`
}

// MarkBenefitGrants marks each grant that a linked subscription benefit of
// the same organization paid. OpenAI lists no grant source, so this rests on
// what the benefit grant always shows: it expires at the exact instant the
// benefit period ends, was granted within that period, and is no larger than
// the period credit (a mid-period link is prorated, so amounts are not
// otherwise compared). Only active terms count: an eligible reading's terms
// are an unclaimed offer, and withheld terms carry no period end.
// When several grants end at that instant none is marked: the expiry cannot
// say which one the benefit paid, and other money must not be called benefit.
func MarkBenefitGrants(balances []UsageAPICreditBalance, benefits []UsageCreditBenefit) {
	for i := range balances {
		balance := &balances[i]
		grants := append([]APICreditExpiry(nil), balance.Grants...)
		for j := range grants {
			grants[j].SubscriptionBenefit = false
		}
		for _, benefit := range benefits {
			periodStart := benefit.periodStart()
			if balance.Pool == "" || benefit.Pool != balance.Pool || benefit.LinkState != "linked" ||
				benefit.Eligibility == "eligible" || benefit.Currency != "USD" || periodStart.IsZero() ||
				benefit.PeriodCredit == nil || *benefit.PeriodCredit <= 0 {
				continue
			}
			match := -1
			for j, grant := range grants {
				if grant.ExpiresAt.Equal(benefit.ExpiresAt) {
					if grant.Granted <= 0 || grant.Granted > *benefit.PeriodCredit ||
						grant.GrantedAt.Before(periodStart) || !grant.GrantedAt.Before(benefit.ExpiresAt) {
						match = -1
						break
					}
					if match >= 0 {
						match = -1
						break
					}
					match = j
				}
			}
			if match >= 0 {
				grants[match].SubscriptionBenefit = true
			}
		}
		balance.Grants = grants
	}
}

// APICreditExpirySchedule lists observed remaining amounts by exact expiry.
// Grants with no expiry stay separate because a missing date is not perpetual.
type APICreditExpirySchedule struct {
	State            string                 `json:"state"`
	ObservedAt       time.Time              `json:"observed_at,omitzero"`
	Currency         string                 `json:"currency"`
	Groups           []APICreditExpiryGroup `json:"groups"`
	ExpiredGroups    []APICreditExpiryGroup `json:"expired_groups,omitempty"`
	UnknownCount     int                    `json:"unknown_count,omitempty"`
	UnknownRemaining int64                  `json:"unknown_remaining,omitempty"`
}

func (b UsageAPICreditBalance) ExpirySchedule(now time.Time) APICreditExpirySchedule {
	out := APICreditExpirySchedule{State: b.State(now), ObservedAt: b.ObservedAt, Currency: b.Currency, Groups: []APICreditExpiryGroup{}}
	if b.ObservedAt.IsZero() || b.ObservedAt.After(now) {
		return out
	}
	for _, grant := range b.Grants {
		if grant.Remaining <= 0 {
			continue
		}
		if grant.ExpiresAt.IsZero() {
			out.UnknownCount++
			out.UnknownRemaining += grant.Remaining
			continue
		}
		groups := &out.Groups
		if !grant.ExpiresAt.After(now) {
			if !grant.ExpiresAt.After(b.ObservedAt) {
				continue
			}
			groups = &out.ExpiredGroups
		}
		found := false
		for i := range *groups {
			if (*groups)[i].ExpiresAt.Equal(grant.ExpiresAt) && (*groups)[i].SubscriptionBenefit == grant.SubscriptionBenefit {
				(*groups)[i].Remaining += grant.Remaining
				(*groups)[i].Count++
				found = true
				break
			}
		}
		if !found {
			*groups = append(*groups, APICreditExpiryGroup{ExpiresAt: grant.ExpiresAt, Remaining: grant.Remaining, Count: 1, SubscriptionBenefit: grant.SubscriptionBenefit})
		}
	}
	sortExpiryGroups(out.Groups)
	sortExpiryGroups(out.ExpiredGroups)
	return out
}

// sortExpiryGroups orders by expiry, listing the benefit credit first when
// other grants expire at the same instant.
func sortExpiryGroups(groups []APICreditExpiryGroup) {
	sort.Slice(groups, func(i, j int) bool {
		if !groups[i].ExpiresAt.Equal(groups[j].ExpiresAt) {
			return groups[i].ExpiresAt.Before(groups[j].ExpiresAt)
		}
		return groups[i].SubscriptionBenefit && !groups[j].SubscriptionBenefit
	})
}

func (g APICreditExpiryGroup) creditText() string {
	if g.SubscriptionBenefit {
		return "ChatGPT benefit credit"
	}
	return "API credit"
}

func (g APICreditExpiryGroup) grantsText() string {
	if g.SubscriptionBenefit {
		return "ChatGPT benefit grants"
	}
	return "API credit grants"
}

func (s APICreditExpirySchedule) Details(loc *time.Location) []string {
	if loc == nil {
		loc = time.Local
	}
	lines := make([]string, 0, len(s.ExpiredGroups)+len(s.Groups)+1)
	for _, group := range s.ExpiredGroups {
		t := group.ExpiresAt.In(loc)
		when := t.Format("Jan 2, 2006") + " at " + expiryClock(t) + " " + t.Format("MST (UTC-07:00)")
		line := formatMinorUnits(int(group.Remaining), s.Currency) + " " + group.creditText() + " remaining at last check · "
		if group.Count == 1 {
			line += "grant expired since that check " + when
		} else {
			line += fmt.Sprintf("%d %s expired since that check %s", group.Count, group.grantsText(), when)
		}
		lines = append(lines, line)
	}
	for _, group := range s.Groups {
		t := group.ExpiresAt.In(loc)
		when := t.Format("Jan 2, 2006") + " at " + expiryClock(t) + " " + t.Format("MST (UTC-07:00)")
		line := formatMinorUnits(int(group.Remaining), s.Currency) + " " + group.creditText() + " remaining · "
		if group.Count == 1 {
			line += "grant expires " + when
		} else {
			line += fmt.Sprintf("%d %s expire %s", group.Count, group.grantsText(), when)
		}
		lines = append(lines, line)
	}
	if s.UnknownCount > 0 {
		line := formatMinorUnits(int(s.UnknownRemaining), s.Currency) + " API credit remaining · "
		if s.UnknownCount == 1 {
			line += "1 API credit grant expiry unknown"
		} else {
			line += fmt.Sprintf("%d API credit grant expiries unknown", s.UnknownCount)
		}
		lines = append(lines, line)
	}
	return lines
}

func (b UsageAPICreditBalance) State(now time.Time) string {
	if b.ObservedAt.IsZero() || b.ObservedAt.After(now) {
		return "stale"
	}
	for _, grant := range b.Grants {
		if grant.Remaining > 0 && grant.ExpiresAt.After(b.ObservedAt) && !grant.ExpiresAt.After(now) {
			return "expired_since_check"
		}
	}
	if b.ObservedAt.IsZero() || b.ObservedAt.After(now) || now.Sub(b.ObservedAt) >= 5*time.Minute {
		return "stale"
	}
	return "current"
}

func (b UsageAPICreditBalance) Summary(now time.Time) string {
	return b.summary(now, "")
}

// SummaryWithRenewal is Summary plus the next credit a linked ChatGPT benefit
// is expected to add to this organization, so one line says both. The line
// has one freshness note, so it folds only readings that note dates truly:
// both current, or both stale and read in the same minute (one billing page
// visit). ok is false otherwise, and when the benefit doesn't describe this
// organization's renewal or the balance shows grants expired since its check;
// the benefit then keeps its own dated line.
func (b UsageAPICreditBalance) SummaryWithRenewal(benefit UsageCreditBenefit, now time.Time) (string, bool) {
	if b.Pool == "" || benefit.Pool != b.Pool || b.ObservedAt.IsZero() || !strings.EqualFold(b.Currency, benefit.Currency) {
		return "", false
	}
	credit, ok := benefit.renewalCredit(now)
	if !ok {
		return "", false
	}
	switch b.State(now) {
	case "current":
		if benefit.State(now) != "linked" {
			return "", false
		}
	case "stale":
		observed := benefit.linkedObservedAt()
		if benefit.State(now) == "linked" || observed.IsZero() || observed.After(now) ||
			!observed.Truncate(time.Minute).Equal(b.ObservedAt.Truncate(time.Minute)) {
			return "", false
		}
	default:
		return "", false
	}
	// The balance line's benefit expiry is the period end, so "then" points
	// at it; without that part the date is spelled out.
	renewal := "next " + credit + " ChatGPT benefit credit expected " + expiryTime(benefit.ExpiresAt, now)
	if b.nextExpiry(now, true).Equal(benefit.ExpiresAt) {
		renewal = "next " + credit + " expected then"
	}
	return b.summary(now, renewal), true
}

func (b UsageAPICreditBalance) summary(now time.Time, renewal string) string {
	prefix := creditLabel(b.Name) + "API balance: "
	withRenewal := func(parts []string) []string {
		if renewal != "" {
			parts = append(parts, renewal)
		}
		return parts
	}
	switch b.State(now) {
	case "expired_since_check":
		schedule := b.ExpirySchedule(now)
		parts := []string{"last checked " + b.balanceAmountText() + " at " + shortDate(b.ObservedAt, now)}
		if expired, _ := schedule.expiredTotals(); expired > 0 {
			parts = append(parts, formatMinorUnits(int(expired), b.Currency)+" in listed grants expired since last check")
		}
		if unknown := schedule.unknownSummary(); unknown != "" {
			parts = append(parts, unknown)
		}
		parts = append(parts, "Open OpenAI billing…")
		return prefix + strings.Join(parts, " · ")
	case "stale":
		parts := withRenewal(append([]string{"last checked " + b.balanceAmountText()}, b.expiryParts(now)...))
		if unknown := b.ExpirySchedule(now).unknownSummary(); unknown != "" {
			parts = append(parts, unknown)
		}
		freshness := "not updated since " + shortDate(b.ObservedAt, now)
		if b.ObservedAt.IsZero() {
			freshness = "check time unknown"
		} else if b.ObservedAt.After(now) {
			freshness = "check time invalid"
		}
		parts = append(parts, freshness, "Open OpenAI billing…")
		return prefix + strings.Join(parts, " · ")
	}
	parts := withRenewal(append([]string{prefix + b.balanceText()}, b.expiryParts(now)...))
	if unknown := b.ExpirySchedule(now).unknownSummary(); unknown != "" {
		parts = append(parts, unknown)
	}
	return strings.Join(parts, " · ")
}

// UnnamedOpenAIOrganization stands in for an organization whose name was
// not read.
const UnnamedOpenAIOrganization = "OpenAI organization"

// OrganizationHeading names an organization above its grant schedule. A
// lone unnamed organization needs no heading; among several, the stand-in
// still marks where each one's schedule starts.
func OrganizationHeading(name string, organizations int) string {
	if label := creditLabel(name); label != "" {
		return strings.TrimSuffix(label, " · ")
	}
	if organizations > 1 {
		return UnnamedOpenAIOrganization
	}
	return ""
}

// OrganizationsWithSchedules counts the organizations whose grant schedule
// has lines to show, so headings depend on the schedules a reader sees.
func OrganizationsWithSchedules(balances []UsageAPICreditBalance, now time.Time) int {
	n := 0
	for _, balance := range balances {
		if len(balance.ExpirySchedule(now).Details(time.Local)) > 0 {
			n++
		}
	}
	return n
}

// creditLabel starts an organization's line with its name. The stand-in for
// an unnamed organization says nothing the provider heading doesn't, so it
// is left out.
func creditLabel(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || name == UnnamedOpenAIOrganization {
		return ""
	}
	return name + " · "
}

func (s APICreditExpirySchedule) expiredTotals() (int64, int) {
	var remaining int64
	count := 0
	for _, group := range s.ExpiredGroups {
		remaining += group.Remaining
		count += group.Count
	}
	return remaining, count
}

func (s APICreditExpirySchedule) unknownSummary() string {
	switch s.UnknownCount {
	case 0:
		return ""
	case 1:
		return "1 grant expiry unknown"
	default:
		return fmt.Sprintf("%d grant expiries unknown", s.UnknownCount)
	}
}

func (b UsageAPICreditBalance) balanceText() string {
	if b.Balance < 0 {
		return formatMinorUnits(int(-b.Balance), b.Currency) + " API balance owed"
	}
	return formatMinorUnits(int(b.Balance), b.Currency) + " API credits left"
}

func (b UsageAPICreditBalance) balanceAmountText() string {
	if b.Balance < 0 {
		return formatMinorUnits(int(-b.Balance), b.Currency) + " owed"
	}
	return formatMinorUnits(int(b.Balance), b.Currency)
}

// expiryParts names the next expiry. The subscription benefit credit is
// named with its amount, so the balance says how much of it is that credit;
// another grant expiring sooner keeps its own "next expiry".
func (b UsageAPICreditBalance) expiryParts(now time.Time) []string {
	var parts []string
	other := b.nextExpiry(now, false)
	benefit := b.nextExpiry(now, true)
	if !other.IsZero() && (benefit.IsZero() || other.Before(benefit)) {
		parts = append(parts, "next expiry "+expiryTime(other, now))
	}
	if !benefit.IsZero() {
		var amount int64
		for _, grant := range b.Grants {
			if grant.SubscriptionBenefit && grant.Remaining > 0 && grant.ExpiresAt.Equal(benefit) {
				amount += grant.Remaining
			}
		}
		parts = append(parts, formatMinorUnits(int(amount), b.Currency)+" from your ChatGPT benefit expires "+expiryTime(benefit, now))
	}
	return parts
}

func (b UsageAPICreditBalance) nextExpiry(now time.Time, subscriptionBenefit bool) time.Time {
	if b.ObservedAt.IsZero() || b.ObservedAt.After(now) {
		return time.Time{}
	}
	var expiry time.Time
	for _, grant := range b.Grants {
		if grant.SubscriptionBenefit == subscriptionBenefit && grant.Remaining > 0 && grant.ExpiresAt.After(now) &&
			(expiry.IsZero() || grant.ExpiresAt.Before(expiry)) {
			expiry = grant.ExpiresAt
		}
	}
	return expiry
}
