package claudeweb

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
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
	// A check reports only on organizations it could not read, so a list
	// without one says nothing about it.
	before, _ := os.ReadFile(path)
	if code := post([]any{}, false); code != 204 {
		t.Fatalf("empty=%d", code)
	}
	after, _ = os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatalf("empty list changed the file: %s", after)
	}
}

// ago is a time as the extension writes it.
func ago(d time.Duration) string { return time.Now().Add(-d).UTC().Format(time.RFC3339Nano) }

func postJSON(handler http.Handler, path string, body any) int {
	raw, _ := json.Marshal(body)
	return extensionRequest(handler, "POST", path, extensionAddress, ExtensionOrigins[0], string(raw)).Code
}

func savedPoolNames(t *testing.T) []string {
	t.Helper()
	pools, err := ReadAPICreditPools()
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, pool := range pools {
		names = append(names, pool.Name)
	}
	return names
}

func unreadFields(t *testing.T) map[string]string {
	t.Helper()
	path, _ := unreadPath()
	raw, err := os.ReadFile(path)
	if err != nil {
		return map[string]string{}
	}
	entries, err := decodeUnread(raw, time.Time{}, false)
	if err != nil {
		t.Fatalf("saved list: %v: %s", err, raw)
	}
	fields := map[string]string{}
	for _, entry := range entries {
		fields[entry.Pool] = entry.Field
	}
	return fields
}

func unreadEntry(pool, field, at string) map[string]any {
	return map[string]any{"pool": pool, "part": "balance", "field": field, "problem": "missing", "at": at}
}

func unreadStatus(entries ...map[string]any) map[string]any {
	return map[string]any{"status": "unread", "failures": entries}
}

func TestExtensionUnreadListChangesPerOrganization(t *testing.T) {
	isolateUserCache(t)
	handler := ExtensionHandler(nil, nil, noToken)
	a, b := poolHash("a"), poolHash("b")
	want := func(step string, fields map[string]string) {
		t.Helper()
		if got := unreadFields(t); !maps.Equal(got, fields) {
			t.Fatalf("%s: %v, want %v", step, got, fields)
		}
	}
	send := func(path string, body any) {
		t.Helper()
		if code := postJSON(handler, path, body); code != 204 {
			t.Fatalf("%s = %d", path, code)
		}
	}
	send("/v1/status", unreadStatus(unreadEntry(a, "amount", ago(3*time.Minute))))
	send("/v1/status", unreadStatus(unreadEntry(b, "currency", ago(3*time.Minute))))
	want("a report about one organization", map[string]string{a: "amount", b: "currency"})
	send("/v1/status", unreadStatus(unreadEntry(a, "balance", ago(4*time.Minute))))
	want("a delayed older report", map[string]string{a: "amount", b: "currency"})
	send("/v1/status", unreadStatus(unreadEntry(a, "tranches", ago(2*time.Minute))))
	want("a newer report", map[string]string{a: "tranches", b: "currency"})

	reading := extensionBody(t)
	reading["pool"], reading["name"], reading["observed_at"] = a, "A", ago(time.Minute)
	send("/v1/api-credits", reading)
	want("after a good reading", map[string]string{b: "currency"})
	send("/v1/status", unreadStatus(unreadEntry(a, "amount", ago(2*time.Minute))))
	want("a report older than the saved reading", map[string]string{b: "currency"})

	send("/v1/status", map[string]any{"status": "no_credits", "pool": b, "observed_at": ago(time.Minute)})
	want("after no credits", map[string]string{})
	send("/v1/status", unreadStatus(unreadEntry(b, "amount", ago(2*time.Minute))))
	want("a report older than the no-credits answer", map[string]string{})

	full := []map[string]any{}
	for i := range 20 {
		full = append(full, unreadEntry(poolHash(fmt.Sprint("old", i)), "amount", ago(2*time.Minute)))
	}
	send("/v1/status", unreadStatus(full...))
	send("/v1/status", unreadStatus(unreadEntry(a, "currency", ago(time.Second))))
	if got := unreadFields(t); len(got) != 20 || got[a] != "currency" {
		t.Fatalf("the newest 20 are kept: %d %q", len(got), got[a])
	}
}

func TestExtensionNoCreditsTakesTheSavedBalanceOutOfUse(t *testing.T) {
	isolateUserCache(t)
	changes := 0
	handler := ExtensionHandler(nil, func(Result) { changes++ }, noToken)
	reading := func(at string) map[string]any {
		body := extensionBody(t)
		body["name"], body["observed_at"] = "Invented", at
		return body
	}
	pool := reading("")["pool"].(string)
	none := func(at string) map[string]any {
		return map[string]any{"status": "no_credits", "pool": pool, "observed_at": at}
	}
	step := func(name, path string, body any, saved, told int) {
		t.Helper()
		if code := postJSON(handler, path, body); code != 204 {
			t.Fatalf("%s = %d", name, code)
		}
		if got := len(savedPoolNames(t)); got != saved || changes != told {
			t.Fatalf("%s: %d saved balances and %d changes, want %d and %d", name, got, changes, saved, told)
		}
	}
	step("a balance", "/v1/api-credits", reading(ago(3*time.Minute)), 1, 1)
	step("an older no-credits", "/v1/status", none(ago(4*time.Minute)), 1, 1)
	step("no credits", "/v1/status", none(ago(2*time.Minute)), 0, 2)
	step("again", "/v1/status", none(ago(2*time.Minute)), 0, 2)
	step("a delayed older balance", "/v1/api-credits", reading(ago(3*time.Minute)), 0, 2)
	step("a newer balance", "/v1/api-credits", reading(ago(time.Minute)), 1, 3)
	step("a delayed older balance again", "/v1/api-credits", reading(ago(3*time.Minute)), 1, 3)
	if got, _ := ReadAPICreditPools(); time.Since(got[0].ObservedAt) > 90*time.Second {
		t.Fatalf("an older balance replaced a newer one: %v", got[0].ObservedAt)
	}

	dir, _ := stateDir()
	step("no credits once more", "/v1/status", none(ago(30*time.Second)), 0, 4)
	raw, err := os.ReadFile(filepath.Join(dir, apiCreditFilePrefix+pool[:16]+".json"))
	var left map[string]any
	if err != nil || json.Unmarshal(raw, &left) != nil || len(left) != 2 || left["pool"] != pool || left["observed_at"] == nil {
		t.Fatalf("only the pool and the time stay: %s %v", raw, err)
	}

	// A clock that was set back must not keep every later balance out.
	future := time.Now().Add(time.Hour)
	left = map[string]any{"pool": pool, "observed_at": future.UTC().Format(time.RFC3339Nano)}
	raw, _ = json.Marshal(left)
	if err := os.WriteFile(filepath.Join(dir, apiCreditFilePrefix+pool[:16]+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	step("a balance after the clock was set back", "/v1/api-credits", reading(ago(0)), 1, 5)

	for name, bad := range map[string]map[string]any{
		"an extra field": {"status": "no_credits", "pool": pool, "observed_at": ago(0), "name": "PRIVATE"},
		"a raw id":       {"status": "no_credits", "pool": "org-api", "observed_at": ago(0)},
		"a stale time":   {"status": "no_credits", "pool": pool, "observed_at": ago(time.Hour)},
		"no time":        {"status": "no_credits", "pool": pool},
		"failures too":   {"status": "no_credits", "pool": pool, "observed_at": ago(0), "failures": []any{}},
		"signed out":     {"status": "signed_out", "pool": pool},
		"unread":         {"status": "unread", "failures": []any{}, "observed_at": ago(0)},
	} {
		if code := postJSON(handler, "/v1/status", bad); code != 400 {
			t.Fatalf("%s = %d", name, code)
		}
	}
	if len(savedPoolNames(t)) != 1 {
		t.Fatal("a refused message changed the saved balance")
	}
}

func TestNoCreditsClockFailureDistinguishedFromOldReceiver(t *testing.T) {
	isolateUserCache(t)
	handler := ExtensionHandler(nil, nil, noToken)
	body, _ := json.Marshal(map[string]any{"status": "no_credits", "pool": poolHash("example"), "observed_at": ago(time.Hour)})
	response := extensionRequest(handler, "POST", "/v1/status", extensionAddress, ExtensionOrigins[0], string(body))
	if response.Code != 400 || response.Header().Get("Clawmeter-Reading") != "clock" {
		t.Fatalf("clock failure returned %d %q", response.Code, response.Header().Get("Clawmeter-Reading"))
	}
}

func TestBalanceClockFailureReportsClockWithoutSaving(t *testing.T) {
	isolateUserCache(t)
	handler := ExtensionHandler(nil, nil, noToken)
	body := extensionBody(t)
	body["observed_at"] = ago(time.Hour)
	raw, _ := json.Marshal(body)
	response := extensionRequest(handler, "POST", "/v1/api-credits", extensionAddress, ExtensionOrigins[0], string(raw))
	if response.Code != 400 || response.Header().Get("Clawmeter-Reading") != "clock" {
		t.Fatalf("clock failure returned %d %q", response.Code, response.Header().Get("Clawmeter-Reading"))
	}
	if len(savedPoolNames(t)) != 0 {
		t.Fatal("a refused balance was saved")
	}
}

func TestUnreadNotesAgeOutWhenTheNextCheckReports(t *testing.T) {
	isolateUserCache(t)
	at := time.Now().UTC()
	old := unreadDiagnostic{Pool: poolHash("old"), Part: "balance", Field: "amount", Problem: "missing", At: at.Add(-8 * 24 * time.Hour).Format(time.RFC3339Nano)}
	recent := unreadDiagnostic{Pool: poolHash("recent"), Part: "balance", Field: "currency", Problem: "missing", At: at.Add(-time.Hour).Format(time.RFC3339Nano)}
	if err := writeUnread([]unreadDiagnostic{old, recent}); err != nil {
		t.Fatal(err)
	}
	if err := mergeUnread(nil, at); err != nil {
		t.Fatal(err)
	}
	if got := unreadFields(t); len(got) != 1 || got[recent.Pool] != "currency" {
		t.Fatalf("expired diagnostic retained: %v", got)
	}
}
