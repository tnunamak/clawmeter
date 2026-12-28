package claudeweb

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestExtensionUnreadDiagnostics(t *testing.T) {
	isolateUserCache(t)
	handler := ExtensionHandler(nil, nil, noToken)
	good := extensionBody(t)
	good["name"] = "Invented"
	pool := good["pool"].(string)
	at := time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano)
	failure := map[string]any{"pool": pool, "part": "balance", "field": "promo_tranches: granted_at", "problem": "missing", "at": at}
	post := func(entries any, extra bool) int {
		t.Helper()
		body := map[string]any{"status": "unread", "failures": entries}
		if extra {
			body["raw"] = "PRIVATE_SENTINEL"
		}
		raw, _ := json.Marshal(body)
		return extensionRequest(handler, "POST", "/v1/status", extensionAddress, ExtensionOrigins[0], string(raw)).Code
	}
	if code := post([]any{failure}, false); code != 204 {
		t.Fatalf("valid = %d", code)
	}
	dir, _ := stateDir()
	path := filepath.Join(dir, "claude-api-unread.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if json.Unmarshal(raw, &got) != nil || len(got) != 1 || got[0]["pool"] != pool || got[0]["field"] != failure["field"] {
		t.Fatalf("invalid stored shape: %s", raw)
	}
	info, err := os.Stat(path)
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatalf("mode %v err %v", info, err)
	}
	for key, bad := range map[string]any{"field": "PRIVATE_FIELD", "problem": "PRIVATE_PROBLEM", "raw": 987654321, "pool": "raw-account-id"} {
		copy := map[string]any{}
		for k, v := range failure {
			copy[k] = v
		}
		copy[key] = bad
		if code := post([]any{copy}, false); code != 400 {
			t.Fatalf("invalid %s accepted: %d", key, code)
		}
	}
	many := make([]any, 21)
	for i := range many {
		many[i] = failure
	}
	if code := post(many, false); code != 400 {
		t.Fatalf("too many=%d", code)
	}
	if code := post([]any{failure}, true); code != 400 {
		t.Fatalf("unknown envelope key=%d", code)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(raw) || strings.Contains(string(after), "PRIVATE") || strings.Contains(string(after), "987654321") {
		t.Fatal("invalid diagnostics altered the file")
	}
	b, _ := json.Marshal(good)
	if code := extensionRequest(handler, "POST", "/v1/api-credits", extensionAddress, ExtensionOrigins[0], string(b)).Code; code != 204 {
		t.Fatalf("good=%d", code)
	}
	after, _ = os.ReadFile(path)
	if string(after) != "[]" {
		t.Fatalf("good reading did not clear: %s", after)
	}
	if code := post([]any{failure}, false); code != 204 {
		t.Fatalf("valid again=%d", code)
	}
	if code := post([]any{}, false); code != 204 {
		t.Fatalf("empty=%d", code)
	}
	after, _ = os.ReadFile(path)
	if string(after) != "[]" {
		t.Fatalf("empty list did not clear: %s", after)
	}
}
