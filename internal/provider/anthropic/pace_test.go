package anthropic

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/tnunamak/clawmeter/internal/provider"
)

// However many callers ask at once, one usage request per login leaves this
// machine within the spacing.
func TestUsageIsAskedOncePerLoginWithinTheSpacing(t *testing.T) {
	p := newTestProvider(t, `{"five_hour":{"utilization":12,"resets_at":"2099-01-01T00:00:00Z"}}`, http.StatusOK, "")
	requestSpacing = time.Minute
	t.Cleanup(func() { requestSpacing = 0 })

	const callers = 8
	results := make(chan *provider.UsageData, callers)
	for range callers {
		go func() {
			data, _ := provider.FetchSource(context.Background(), p)
			results <- data
		}()
	}
	read, notDue := 0, 0
	for range callers {
		switch data := <-results; {
		case provider.IsNotDue(data):
			notDue++
		case data != nil && data.Error == "":
			read++
		}
	}
	if got := requests.Load(); got != 1 || read != 1 || notDue != callers-1 {
		t.Fatalf("requests=%d readings=%d not due=%d, want 1, 1 and %d", got, read, notDue, callers-1)
	}
}
