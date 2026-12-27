package copilot

import (
	"encoding/json"
	"testing"
)

func TestTransformUsageReadsOfficialSnakePercentRemaining(t *testing.T) {
	// First-party VS Code Copilot uses quota_snapshots and percent_remaining:
	// https://github.com/microsoft/vscode/blob/8234b3c8f7582ecdf78bc817d85df5e9ff373cab/extensions/copilot/src/platform/chat/common/chatQuotaServiceImpl.ts#L193-L206
	var response userResponse
	if err := json.Unmarshal([]byte(`{"quota_snapshots":{"premium_interactions":{"percent_remaining":25},"chat":{"percent_remaining":0},"completions":{"percent_remaining":101}},"quota_reset_date":"2026-12-01"}`), &response); err != nil {
		t.Fatal(err)
	}
	data := (&Provider{}).transformUsage(&response)
	if len(data.Windows) != 2 || data.Windows[0].Name != "premium" || data.Windows[0].Utilization != 75 || data.Windows[1].Name != "chat" || data.Windows[1].Utilization != 100 || data.Error != "" {
		t.Fatalf("unexpected transformed usage: %+v", data)
	}
}
