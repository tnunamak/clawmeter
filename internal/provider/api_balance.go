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
}

type APICreditExpiryGroup struct {
	ExpiresAt time.Time `json:"expires_at"`
	Remaining int64     `json:"remaining"`
	Count     int       `json:"count"`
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
			if (*groups)[i].ExpiresAt.Equal(grant.ExpiresAt) {
				(*groups)[i].Remaining += grant.Remaining
				(*groups)[i].Count++
				found = true
				break
			}
		}
		if !found {
			*groups = append(*groups, APICreditExpiryGroup{ExpiresAt: grant.ExpiresAt, Remaining: grant.Remaining, Count: 1})
		}
	}
	sort.Slice(out.Groups, func(i, j int) bool { return out.Groups[i].ExpiresAt.Before(out.Groups[j].ExpiresAt) })
	sort.Slice(out.ExpiredGroups, func(i, j int) bool { return out.ExpiredGroups[i].ExpiresAt.Before(out.ExpiredGroups[j].ExpiresAt) })
	return out
}

func (s APICreditExpirySchedule) Details(loc *time.Location) []string {
	if loc == nil {
		loc = time.Local
	}
	lines := make([]string, 0, len(s.ExpiredGroups)+len(s.Groups)+1)
	for _, group := range s.ExpiredGroups {
		t := group.ExpiresAt.In(loc)
		when := t.Format("Jan 2, 2006") + " at " + expiryClock(t) + " " + t.Format("MST (UTC-07:00)")
		line := formatMinorUnits(int(group.Remaining), s.Currency) + " API credit remaining at last check · "
		if group.Count == 1 {
			line += "grant expired since that check " + when
		} else {
			line += fmt.Sprintf("%d API credit grants expired since that check %s", group.Count, when)
		}
		lines = append(lines, line)
	}
	for _, group := range s.Groups {
		t := group.ExpiresAt.In(loc)
		when := t.Format("Jan 2, 2006") + " at " + expiryClock(t) + " " + t.Format("MST (UTC-07:00)")
		line := formatMinorUnits(int(group.Remaining), s.Currency) + " API credit remaining · "
		if group.Count == 1 {
			line += "grant expires " + when
		} else {
			line += fmt.Sprintf("%d API credit grants expire %s", group.Count, when)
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
	prefix := openAICreditName(b.Name) + " · API balance: "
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
		parts := []string{"last checked " + b.balanceAmountText()}
		if expiry := b.nextExpiry(now); !expiry.IsZero() {
			parts = append(parts, "next expiry "+expiryTime(expiry, now))
		}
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
	parts := []string{prefix + b.balanceText()}
	expiry := b.nextExpiry(now)
	if !expiry.IsZero() {
		parts = append(parts, "next expiry "+expiryTime(expiry, now))
	}
	if unknown := b.ExpirySchedule(now).unknownSummary(); unknown != "" {
		parts = append(parts, unknown)
	}
	return strings.Join(parts, " · ")
}

func openAICreditName(name string) string {
	if strings.TrimSpace(name) == "" {
		return "OpenAI organization"
	}
	return name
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

func (b UsageAPICreditBalance) nextExpiry(now time.Time) time.Time {
	if b.ObservedAt.IsZero() || b.ObservedAt.After(now) {
		return time.Time{}
	}
	var expiry time.Time
	for _, grant := range b.Grants {
		if grant.Remaining > 0 && grant.ExpiresAt.After(now) && (expiry.IsZero() || grant.ExpiresAt.Before(expiry)) {
			expiry = grant.ExpiresAt
		}
	}
	return expiry
}
