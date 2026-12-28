package cli

import (
	"reflect"
	"testing"

	"github.com/tnunamak/clawmeter/internal/view"
)

func TestAgentUnavailableExpiredReason(t *testing.T) {
	v := outputView{snap: view.Snapshot{Accounts: []view.Account{
		{Label: "Alpha", Reading: view.Reading{State: view.ReadingExpired}},
		{Label: "Beta", Reading: view.Reading{State: view.ReadingExpired, Reason: "login expired"}},
		{Label: "Gamma", Reading: view.Reading{State: view.ReadingError, Reason: "could not read usage"}},
		{Label: "Delta", Reading: view.Reading{State: view.ReadingError}},
	}}}
	want := []string{
		`Alpha(state=expired,reason="login expired")`,
		`Beta(state=expired,reason="login expired")`,
		`Gamma(state=error,reason="could not read usage")`,
		`Delta(state=error)`,
	}
	if got := v.agentUnavailable(); !reflect.DeepEqual(got, want) {
		t.Fatalf("unavailable = %q; want %q", got, want)
	}
}
