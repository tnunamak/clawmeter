package openaiapi

import (
	"context"
	"errors"

	"github.com/tnunamak/clawmeter/internal/openaicredits"
	"github.com/tnunamak/clawmeter/internal/provider"
	"strings"
	"testing"
	"time"
)

func TestReceiptSeparatesFundedBalanceFromBenefitAndLinkTimes(t *testing.T) {
	now := time.Now().UTC()
	yes := true
	claim := int64(3500)
	s := &openaicredits.Store{Dir: t.TempDir()}
	r := openaicredits.Snapshot{Pool: strings.Repeat("a", 64), Name: "Synthetic org", Credits: &openaicredits.Credits{Currency: "USD", Balance: 125, ObservedAt: now, Grants: []openaicredits.Grant{}}, Benefit: &openaicredits.Benefit{Eligible: &yes, Currency: "USD", Cadence: "monthly", PeriodCredit: 7000, ClaimableCredit: &claim, ExpiresAt: now.Add(time.Hour), ObservedAt: now, LinkState: "unknown"}, Link: &openaicredits.Link{State: "unlinked", ObservedAt: now}}
	if err := s.Save(r, now); err != nil {
		t.Fatal(err)
	}
	p := &Provider{Store: s}
	data, err := p.FetchUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Windows) != 0 || len(data.CreditPools) != 0 || data.APICreditBalances[0].Balance != 125 || data.CreditBenefits[0].State(now) != "claimable" {
		t.Fatalf("mixed offer with funds or quota: %+v", data)
	}
	later := now.Add(time.Minute)
	if err := s.Save(openaicredits.Snapshot{Pool: r.Pool, Name: r.Name, Link: &openaicredits.Link{State: "linked", ObservedAt: later}}, later); err != nil {
		t.Fatal(err)
	}
	data, err = p.FetchUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !data.CreditBenefits[0].ObservedAt.Equal(now) || data.CreditBenefits[0].State(later) != "linked" {
		t.Fatal("new link revived old monetary offer")
	}
	if data.APICreditBalances[0].State(now.Add(6*time.Minute)) != "stale" {
		t.Fatal("provider poll freshened historical money")
	}
	if data.Clone().APICreditBalances[0].Balance != 125 {
		t.Fatal("clone lost money")
	}
}

func TestReceiptCarriesRecurringTermsForALinkedBenefit(t *testing.T) {
	now := time.Now().UTC()
	no := false
	store := &openaicredits.Store{Dir: t.TempDir()}
	receipt := openaicredits.Snapshot{Pool: strings.Repeat("9", 64), Name: "Synthetic org",
		Benefit: &openaicredits.Benefit{Eligible: &no, Currency: "USD", Cadence: "monthly", PeriodCredit: 20000,
			ObservedAt: now, LinkState: "linked", Holder: openaicredits.HolderID("acct-1")},
		Link: &openaicredits.Link{State: "linked", ObservedAt: now, Holder: openaicredits.HolderID("acct-1")}}
	if err := store.Save(receipt, now); err != nil {
		t.Fatal(err)
	}
	data, err := (&Provider{Store: store}).FetchUsage(context.Background())
	if err != nil || len(data.CreditBenefits) != 1 {
		t.Fatalf("benefits = %+v, %v", data.CreditBenefits, err)
	}
	benefit := data.CreditBenefits[0]
	if benefit.State(now) != "linked" || benefit.PeriodCredit == nil || *benefit.PeriodCredit != 20000 ||
		benefit.Summary(now) != "Synthetic org · subscription benefit: linked · $200.00/month" {
		t.Fatalf("linked benefit = %+v, summary %q", benefit, benefit.Summary(now))
	}
}

type fakeCodex struct {
	key      string
	benefits []provider.UsageCreditBenefit
	err      error
	reads    int
}

func (f *fakeCodex) Name() string                                            { return "openai" }
func (f *fakeCodex) DisplayName() string                                     { return "Codex" }
func (f *fakeCodex) Description() string                                     { return "" }
func (f *fakeCodex) DashboardURL() string                                    { return "" }
func (f *fakeCodex) IsConfigured() bool                                      { return true }
func (f *fakeCodex) SourceID() string                                        { return f.key }
func (f *fakeCodex) SourceRevision() string                                  { return "login-" + f.key }
func (f *fakeCodex) HasChatGPTAuth() bool                                    { return true }
func (f *fakeCodex) FetchUsage(context.Context) (*provider.UsageData, error) { return nil, nil }
func (f *fakeCodex) ReadAPICreditBenefits(context.Context) ([]provider.UsageCreditBenefit, error) {
	f.reads++
	out := make([]provider.UsageCreditBenefit, len(f.benefits))
	for i, b := range f.benefits {
		out[i] = b.Clone()
	}
	return out, f.err
}

func polledOffer(pool string, observed time.Time) provider.UsageCreditBenefit {
	claim, period := int64(20000), int64(20000)
	return provider.UsageCreditBenefit{Name: "Personal", Pool: pool, Eligibility: "eligible", LinkState: "unlinked", Currency: "USD",
		Claimable: &claim, PeriodCredit: &period, Cadence: "monthly", ExpiresAt: observed.Add(20 * 24 * time.Hour),
		ObservedAt: observed, LinkObservedAt: observed.Add(time.Second)}
}

func TestPolledBenefitNeedsNoExtensionAndStaysCurrentBetweenPolls(t *testing.T) {
	now := time.Now().UTC()
	pool := strings.Repeat("b", 64)
	codex := &fakeCodex{key: "default", benefits: []provider.UsageCreditBenefit{polledOffer(pool, now)}}
	p := New([]provider.Provider{codex}, 11*time.Minute)
	p.Store = &openaicredits.Store{Dir: t.TempDir()}
	if !p.IsConfigured() {
		t.Fatal("a ChatGPT login alone must configure the benefit")
	}
	data, err := p.FetchUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(data.CreditBenefits) != 1 || len(data.APICreditBalances) != 0 {
		t.Fatalf("data = %+v", data)
	}
	b := data.CreditBenefits[0]
	if !b.FreshUntil.Equal(now.Add(11 * time.Minute)) {
		t.Fatalf("fresh until = %v, want the older observation plus the reading age", b.FreshUntil)
	}
	// The tray polls every five minutes; the claim must survive until the next poll.
	if b.State(now.Add(6*time.Minute)) != "claimable" || !strings.HasPrefix(b.Summary(now.Add(6*time.Minute)), "Personal · subscription benefit: Claim $200.00") {
		t.Fatalf("polled claim went stale between polls: %s", b.Summary(now.Add(6*time.Minute)))
	}
	if b.State(now.Add(11*time.Minute)) != "stale" || strings.Contains(b.Summary(now.Add(11*time.Minute)), "$") {
		t.Fatal("polled claim outlived its reading age")
	}
	if !data.HasPresentableUsage() {
		t.Fatal("eligible offer not presentable")
	}
}

func TestPolledBenefitSupersedesSnapshotButKeepsFundedBalance(t *testing.T) {
	now := time.Now().UTC()
	yes := true
	claim := int64(3500)
	pool := strings.Repeat("c", 64)
	store := &openaicredits.Store{Dir: t.TempDir()}
	snapshot := openaicredits.Snapshot{Pool: pool, Name: "Personal",
		Credits: &openaicredits.Credits{Currency: "USD", Balance: 4200, ObservedAt: now, Grants: []openaicredits.Grant{}},
		Benefit: &openaicredits.Benefit{Eligible: &yes, Currency: "USD", Cadence: "monthly", PeriodCredit: 7000, ClaimableCredit: &claim, ExpiresAt: now.Add(time.Hour), ObservedAt: now, LinkState: "unknown"}}
	if err := store.Save(snapshot, now); err != nil {
		t.Fatal(err)
	}
	other := strings.Repeat("d", 64)
	if err := store.Save(openaicredits.Snapshot{Pool: other, Name: "Old org", Benefit: snapshot.Benefit}, now); err != nil {
		t.Fatal(err)
	}
	codex := &fakeCodex{key: "default", benefits: []provider.UsageCreditBenefit{polledOffer(pool, now.Add(time.Second))}}
	p := New([]provider.Provider{codex}, 11*time.Minute)
	p.Store = store
	data, err := p.FetchUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(data.APICreditBalances) != 1 || data.APICreditBalances[0].Balance != 4200 {
		t.Fatalf("funded balance from the extension was lost: %+v", data.APICreditBalances)
	}
	byPool := map[string]provider.UsageCreditBenefit{}
	for _, b := range data.CreditBenefits {
		if _, dup := byPool[b.Pool]; dup {
			t.Fatalf("pool %s shown twice", b.Pool)
		}
		byPool[b.Pool] = b
	}
	if len(byPool) != 2 || *byPool[pool].PeriodCredit != 20000 || byPool[pool].FreshUntil.IsZero() {
		t.Fatalf("polled reading did not supersede the snapshot: %+v", byPool[pool])
	}
	if *byPool[other].PeriodCredit != 7000 || !byPool[other].FreshUntil.IsZero() {
		t.Fatal("snapshot of an organization the poll did not see changed its meaning")
	}
}

func TestFailedPollFallsBackToSavedReadings(t *testing.T) {
	now := time.Now().UTC()
	store := &openaicredits.Store{Dir: t.TempDir()}
	pool := strings.Repeat("e", 64)
	if err := store.Save(openaicredits.Snapshot{Pool: pool, Name: "Personal", Credits: &openaicredits.Credits{Currency: "USD", Balance: 10, ObservedAt: now, Grants: []openaicredits.Grant{}}}, now); err != nil {
		t.Fatal(err)
	}
	codex := &fakeCodex{key: "default", err: errors.New("http 403")}
	p := New([]provider.Provider{codex}, 11*time.Minute)
	p.Store = store
	data, err := p.FetchUsage(context.Background())
	if err != nil || len(data.APICreditBalances) != 1 {
		t.Fatalf("saved balance hidden by a failed poll: %+v, %v", data, err)
	}
	p.Store = &openaicredits.Store{Dir: t.TempDir()}
	if _, err := p.FetchUsage(context.Background()); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("failed poll with nothing saved: err = %v", err)
	}
}

func TestRateLimitedPollKeepsSavedBalanceAndReportsLimit(t *testing.T) {
	now := time.Now().UTC()
	store := &openaicredits.Store{Dir: t.TempDir()}
	pool := strings.Repeat("e", 64)
	if err := store.Save(openaicredits.Snapshot{Pool: pool, Name: "Synthetic org", Credits: &openaicredits.Credits{Currency: "USD", Balance: 10, ObservedAt: now, Grants: []openaicredits.Grant{}}}, now); err != nil {
		t.Fatal(err)
	}
	limit := &provider.RateLimitError{RetryAfter: 8 * time.Minute}
	for _, tc := range []struct {
		name    string
		sources []provider.Provider
	}{
		{"single", []provider.Provider{&fakeCodex{key: "first", err: limit}}},
		{"after ordinary failure", []provider.Provider{&fakeCodex{key: "first", err: errors.New("synthetic unavailable")}, &fakeCodex{key: "second", err: errors.Join(errors.New("synthetic check"), limit)}}},
		{"longest wait", []provider.Provider{&fakeCodex{key: "first", err: &provider.RateLimitError{RetryAfter: time.Minute}}, &fakeCodex{key: "second", err: limit}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := New(tc.sources, 11*time.Minute)
			p.Store = store
			data, err := p.FetchUsage(context.Background())
			var got *provider.RateLimitError
			if !errors.As(err, &got) || got.RetryAfter != limit.RetryAfter {
				t.Fatalf("rate limit hidden by saved balance: %v", err)
			}
			if data == nil || len(data.APICreditBalances) != 1 || data.APICreditBalances[0].Balance != 10 ||
				!data.APICreditBalances[0].ObservedAt.Equal(now) || !data.FetchedAt.Equal(now) {
				t.Fatalf("saved balance or observation time changed: %+v", data)
			}
		})
	}
}

func TestWaitShowsSavedBalanceWithoutAsking(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	now := time.Now().UTC()
	store := &openaicredits.Store{Dir: t.TempDir()}
	asked := &fakeCodex{key: "first", err: &provider.RateLimitError{RetryAfter: time.Hour}}
	p := New([]provider.Provider{asked}, 11*time.Minute)
	p.Store = store
	fetch := func() *provider.UsageData {
		t.Helper()
		data, err := provider.FetchSource(context.Background(), p)
		if err != nil || data == nil {
			t.Fatalf("no reading: %v %v", data, err)
		}
		return data
	}
	if fetch(); !provider.IsRateLimited(fetch()) {
		t.Fatal("a wait without a saved balance must say that OpenAI asked for it")
	}
	link := openaicredits.Snapshot{Pool: strings.Repeat("d", 64), Name: "Linked org", Link: &openaicredits.Link{State: "unlinked", ObservedAt: now}}
	if err := store.Save(link, now); err != nil {
		t.Fatal(err)
	}
	if !provider.IsRateLimited(fetch()) {
		t.Fatal("a saved link without a balance must not hide that OpenAI asked to wait")
	}
	reads := asked.reads
	for _, balance := range []int64{10000, 7500} {
		now = now.Add(time.Second)
		if err := store.Save(openaicredits.Snapshot{Pool: strings.Repeat("e", 64), Name: "Synthetic org", Credits: &openaicredits.Credits{Currency: "USD", Balance: balance, ObservedAt: now, Grants: []openaicredits.Grant{}}}, now); err != nil {
			t.Fatal(err)
		}
		data := fetch()
		if data.Error != "" || len(data.APICreditBalances) != 1 || data.APICreditBalances[0].Balance != balance || !data.APICreditBalances[0].ObservedAt.Equal(now) {
			t.Fatalf("saved balance hidden during the wait: %+v", data)
		}
	}
	if asked.reads != reads {
		t.Fatalf("OpenAI was asked %d times during its wait", asked.reads-reads)
	}
}

func TestTwoLoginsShowOneOrganizationOnce(t *testing.T) {
	now := time.Now().UTC()
	pool := strings.Repeat("f", 64)
	first := &fakeCodex{key: "a", benefits: []provider.UsageCreditBenefit{polledOffer(pool, now)}}
	second := &fakeCodex{key: "b", benefits: []provider.UsageCreditBenefit{polledOffer(pool, now)}}
	p := New([]provider.Provider{first, second}, 11*time.Minute)
	p.Store = &openaicredits.Store{Dir: t.TempDir()}
	data, err := p.FetchUsage(context.Background())
	if err != nil || len(data.CreditBenefits) != 1 {
		t.Fatalf("benefits = %+v, %v", data, err)
	}
	before := p.SourceRevision()
	second.key = "c"
	if p.SourceRevision() == before {
		t.Fatal("a changed Codex login kept the cached benefit")
	}
}

func TestTwoEligibleLoginsUseTheNewestOfferRegardlessOfOrder(t *testing.T) {
	now := time.Now().UTC()
	pool := strings.Repeat("2", 64)
	newer := polledOffer(pool, now)
	older := polledOffer(pool, now.Add(-20*time.Minute))
	oldClaim := int64(1000)
	older.Claimable = &oldClaim
	older.LinkObservedAt = now.Add(2 * time.Second)
	for _, first := range []provider.UsageCreditBenefit{older, newer} {
		second := newer
		if first.ObservedAt.Equal(now) {
			second = older
		}
		p := New([]provider.Provider{
			&fakeCodex{key: "a", benefits: []provider.UsageCreditBenefit{first}},
			&fakeCodex{key: "b", benefits: []provider.UsageCreditBenefit{second}},
		}, 11*time.Minute)
		p.Store = &openaicredits.Store{Dir: t.TempDir()}
		data, err := p.FetchUsage(context.Background())
		if err != nil || len(data.CreditBenefits) != 1 {
			t.Fatalf("benefits = %+v, %v", data, err)
		}
		got := data.CreditBenefits[0]
		if !got.ObservedAt.Equal(now) || got.Claimable == nil || *got.Claimable != *newer.Claimable ||
			!got.LinkObservedAt.Equal(older.LinkObservedAt) || !got.FreshUntil.Equal(now.Add(11*time.Minute)) {
			t.Fatalf("merged eligible offer used the wrong observation: %+v", got)
		}
	}
}

func TestTwoLoginsKeepTheEligibleOfferAndTheNewestLink(t *testing.T) {
	now := time.Now().UTC()
	pool := strings.Repeat("1", 64)
	eligible := polledOffer(pool, now)
	refused := provider.UsageCreditBenefit{Name: "Personal", Pool: pool, Eligibility: "ineligible", LinkState: "unlinked", ObservedAt: now, LinkObservedAt: now}
	p := New([]provider.Provider{&fakeCodex{key: "a", benefits: []provider.UsageCreditBenefit{refused}}, &fakeCodex{key: "b", benefits: []provider.UsageCreditBenefit{eligible}}}, 11*time.Minute)
	p.Store = &openaicredits.Store{Dir: t.TempDir()}
	data, err := p.FetchUsage(context.Background())
	if err != nil || len(data.CreditBenefits) != 1 || data.CreditBenefits[0].State(now.Add(2*time.Second)) != "claimable" {
		t.Fatalf("another account's refusal hid an eligible offer: %+v, %v", data, err)
	}
	linked := refused
	linked.LinkState, linked.LinkObservedAt = "linked", now.Add(2*time.Second)
	p = New([]provider.Provider{&fakeCodex{key: "a", benefits: []provider.UsageCreditBenefit{eligible}}, &fakeCodex{key: "b", benefits: []provider.UsageCreditBenefit{linked}}}, 11*time.Minute)
	p.Store = &openaicredits.Store{Dir: t.TempDir()}
	data, err = p.FetchUsage(context.Background())
	if err != nil || len(data.CreditBenefits) != 1 {
		t.Fatalf("benefits = %+v, %v", data, err)
	}
	b := data.CreditBenefits[0]
	if b.State(now.Add(3*time.Second)) != "linked" || strings.Contains(b.Summary(now.Add(3*time.Second)), "Claim") {
		t.Fatal("a newer linked reading from a second login left the claim up")
	}
}

func TestMergedReadingKeepsTermsWithTheLinkThatBoundThem(t *testing.T) {
	now := time.Now().UTC()
	pool := strings.Repeat("2", 64)
	period := int64(20000)
	// Login A read the org linked to A, with A's terms; login B later read
	// it linked to another account, so B's reading carries no terms.
	mine := provider.UsageCreditBenefit{Name: "Personal", Pool: pool, Eligibility: "ineligible", LinkState: "linked", Currency: "USD",
		PeriodCredit: &period, Cadence: "monthly", ExpiresAt: now.Add(8 * 24 * time.Hour), ObservedAt: now, LinkObservedAt: now}
	relinked := provider.UsageCreditBenefit{Name: "Personal", Pool: pool, Eligibility: "ineligible", LinkState: "linked",
		ObservedAt: now.Add(time.Second), LinkObservedAt: now.Add(time.Second)}
	for _, order := range [][]provider.UsageCreditBenefit{{mine, relinked}, {relinked, mine}} {
		got := mergeReadings(order[0], order[1])
		if got.PeriodCredit != nil || !got.LinkObservedAt.Equal(relinked.LinkObservedAt) {
			t.Fatalf("one login's terms sat under another login's newer link: %+v", got)
		}
	}
}

func TestPolledLinkWithoutTermsShowsSavedTermsAsLastChecked(t *testing.T) {
	now := time.Now().UTC()
	no := false
	pool := strings.Repeat("3", 64)
	termsAt := now.Add(-2 * time.Hour)
	store := &openaicredits.Store{Dir: t.TempDir()}
	receipt := openaicredits.Snapshot{Pool: pool, Name: "Personal",
		Benefit: &openaicredits.Benefit{Eligible: &no, Currency: "USD", Cadence: "monthly", PeriodCredit: 20000,
			ExpiresAt: now.Add(8 * 24 * time.Hour), ObservedAt: termsAt, LinkState: "linked", Holder: openaicredits.HolderID("acct-2")},
		Link: &openaicredits.Link{State: "linked", ObservedAt: termsAt, Holder: openaicredits.HolderID("acct-2")}}
	if err := store.Save(receipt, termsAt); err != nil {
		t.Fatal(err)
	}
	polled := provider.UsageCreditBenefit{Name: "Personal", Pool: pool, Eligibility: "ineligible", LinkState: "linked", ObservedAt: now, LinkObservedAt: now,
		LinkHolder: openaicredits.HolderID("acct-2")}
	p := New([]provider.Provider{&fakeCodex{key: "a", benefits: []provider.UsageCreditBenefit{polled}}}, 11*time.Minute)
	p.Store = store
	data, err := p.FetchUsage(context.Background())
	if err != nil || len(data.CreditBenefits) != 1 {
		t.Fatalf("benefits = %+v, %v", data, err)
	}
	b := data.CreditBenefits[0]
	text := b.Summary(now)
	if b.State(now) != "unknown" || !strings.Contains(text, "$200.00/month") || strings.Contains(text, "next cycle's") {
		t.Fatalf("saved terms under a polled link = %q", text)
	}
}

// Fresh terms for account A must not show under a link to account B, whether
// the new link arrives from the browser or from a poll.
func TestFreshTermsDoNotFollowARelinkToAnotherAccount(t *testing.T) {
	now := time.Now().UTC()
	no := false
	pool := strings.Repeat("4", 64)
	a, b := openaicredits.HolderID("acct-a"), openaicredits.HolderID("acct-b")
	store := &openaicredits.Store{Dir: t.TempDir()}
	receipt := openaicredits.Snapshot{Pool: pool, Name: "Personal",
		Benefit: &openaicredits.Benefit{Eligible: &no, Currency: "USD", Cadence: "monthly", PeriodCredit: 20000,
			ExpiresAt: now.Add(8 * 24 * time.Hour), ObservedAt: now, LinkState: "linked", Holder: a},
		Link: &openaicredits.Link{State: "linked", ObservedAt: now, Holder: a}}
	if err := store.Save(receipt, now); err != nil {
		t.Fatal(err)
	}
	later := now.Add(time.Minute)

	polled := provider.UsageCreditBenefit{Name: "Personal", Pool: pool, Eligibility: "ineligible", LinkState: "linked",
		ObservedAt: later, LinkObservedAt: later, LinkHolder: b}
	p := New([]provider.Provider{&fakeCodex{key: "a", benefits: []provider.UsageCreditBenefit{polled}}}, 11*time.Minute)
	p.Store = store
	data, err := p.FetchUsage(context.Background())
	if err != nil || len(data.CreditBenefits) != 1 || data.CreditBenefits[0].PeriodCredit != nil {
		t.Fatalf("polled relink took another account's terms: %+v, %v", data, err)
	}

	if err := store.Save(openaicredits.Snapshot{Pool: pool, Name: "Personal", Link: &openaicredits.Link{State: "linked", ObservedAt: later, Holder: b}}, later); err != nil {
		t.Fatal(err)
	}
	data, err = (&Provider{Store: store}).FetchUsage(context.Background())
	if err != nil || len(data.CreditBenefits) != 1 {
		t.Fatalf("benefits = %+v, %v", data, err)
	}
	if got := data.CreditBenefits[0]; got.PeriodCredit != nil || strings.Contains(got.Summary(later), "$") {
		t.Fatalf("browser relink showed another account's terms: %q", got.Summary(later))
	}
}

func TestNewerBrowserRelinkHidesPolledTerms(t *testing.T) {
	now := time.Now().UTC()
	pool := strings.Repeat("5", 64)
	period := int64(20000)
	a, b := openaicredits.HolderID("acct-a"), openaicredits.HolderID("acct-b")
	store := &openaicredits.Store{Dir: t.TempDir()}
	if err := store.Save(openaicredits.Snapshot{Pool: pool, Name: "Personal", Link: &openaicredits.Link{State: "linked", ObservedAt: now, Holder: b}}, now); err != nil {
		t.Fatal(err)
	}
	polled := provider.UsageCreditBenefit{Name: "Personal", Pool: pool, Eligibility: "ineligible", LinkState: "linked", Currency: "USD",
		PeriodCredit: &period, Cadence: "monthly", ExpiresAt: now.Add(8 * 24 * time.Hour),
		ObservedAt: now.Add(-time.Second), LinkObservedAt: now.Add(-time.Second), LinkHolder: a}
	p := New([]provider.Provider{&fakeCodex{key: "a", benefits: []provider.UsageCreditBenefit{polled}}}, 11*time.Minute)
	p.Store = store
	data, err := p.FetchUsage(context.Background())
	if err != nil || len(data.CreditBenefits) != 1 || data.CreditBenefits[0].PeriodCredit != nil {
		t.Fatalf("polled terms survived a newer relink to another account: %+v, %v", data, err)
	}
	polled.ObservedAt, polled.LinkObservedAt = now.Add(time.Second), now.Add(time.Second)
	p = New([]provider.Provider{&fakeCodex{key: "a", benefits: []provider.UsageCreditBenefit{polled}}}, 11*time.Minute)
	p.Store = store
	data, err = p.FetchUsage(context.Background())
	if err != nil || len(data.CreditBenefits) != 1 || data.CreditBenefits[0].PeriodCredit == nil {
		t.Fatalf("an older browser link hid a newer poll's terms: %+v, %v", data, err)
	}
}

func TestBalanceNamesTheGrantTheLinkedBenefitPaid(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	periodEnd := now.Add(8 * 24 * time.Hour)
	no := false
	for _, tt := range []struct {
		name    string
		holder  string
		labeled bool
	}{
		{name: "terms bound to the linked account", holder: "acct-1", labeled: true},
		{name: "terms read for another account", holder: "acct-2", labeled: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := &openaicredits.Store{Dir: t.TempDir()}
			receipt := openaicredits.Snapshot{Pool: strings.Repeat("9", 64), Name: "Synthetic org",
				Credits: &openaicredits.Credits{Currency: "USD", Balance: 9306, ObservedAt: now, Grants: []openaicredits.Grant{
					{Name: "API credit", Granted: 7900, Remaining: 7900, GrantedAt: now.Add(-4 * 24 * time.Hour), ExpiresAt: periodEnd},
					{Name: "API credit", Granted: 1500, Remaining: 1406, GrantedAt: now.Add(-300 * 24 * time.Hour), ExpiresAt: now.Add(55 * 24 * time.Hour)},
				}},
				Benefit: &openaicredits.Benefit{Eligible: &no, Currency: "USD", Cadence: "monthly", PeriodCredit: 20000, ExpiresAt: periodEnd,
					ObservedAt: now, LinkState: "linked", Holder: openaicredits.HolderID(tt.holder)},
				Link: &openaicredits.Link{State: "linked", ObservedAt: now, Holder: openaicredits.HolderID("acct-1")}}
			if err := store.Save(receipt, now); err != nil {
				t.Fatal(err)
			}
			data, err := (&Provider{Store: store}).FetchUsage(context.Background())
			if err != nil || len(data.APICreditBalances) != 1 {
				t.Fatalf("balances = %+v, %v", data.APICreditBalances, err)
			}
			summary := data.APICreditBalances[0].Summary(now.Add(time.Minute))
			if got := strings.Contains(summary, "$79.00 from your ChatGPT benefit expires"); got != tt.labeled {
				t.Fatalf("summary %q, want benefit label %v", summary, tt.labeled)
			}
		})
	}
}
