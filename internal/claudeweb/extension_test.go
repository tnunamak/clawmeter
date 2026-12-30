package claudeweb

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func extensionRequest(handler http.Handler, method, path, host, origin, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "http://"+extensionAddress+path, strings.NewReader(body))
	request.Host = host
	request.Header.Set("Origin", origin)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestExtensionRejectsBadRequests(t *testing.T) {
	isolateUserCache(t)
	handler := ExtensionHandler(func() []Account { return testAccounts }, nil, noToken)
	valid := extensionBody(t)
	encode := func(body map[string]any) string {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	validJSON := encode(valid)
	valid["token"] = "x"
	unknownJSON := encode(valid)
	delete(valid, "token")
	valid["nonce"] = "x"
	nonceJSON := encode(valid)
	delete(valid, "nonce")
	// Organization is an optional matching hint with no length restriction.
	valid["link"].(map[string]any)["organization"] = strings.Repeat("x", maxBodyBytes)
	largeJSON := encode(valid)
	if got := extensionRequest(handler, "POST", "/v1/api-credits", extensionAddress, ExtensionOrigins[0], validJSON); got.Code != 204 {
		t.Fatalf("valid control = %d: %s", got.Code, got.Body.String())
	}
	for _, tc := range []struct {
		name, method, host, origin, body string
		want                             int
	}{
		{"origin", "POST", extensionAddress, "https://platform.claude.com", "{}", 403},
		{"missing origin", "POST", extensionAddress, "", "{}", 403},
		{"host", "POST", "localhost:17344", ExtensionOrigins[0], "{}", 403},
		{"unknown", "POST", extensionAddress, ExtensionOrigins[0], unknownJSON, 400},
		{"missing fields", "POST", extensionAddress, ExtensionOrigins[0], "{}", 400},
		{"nonce", "POST", extensionAddress, ExtensionOrigins[0], nonceJSON, 400},
		{"trailing", "POST", extensionAddress, ExtensionOrigins[0], validJSON + validJSON, 400},
		{"large", "POST", extensionAddress, ExtensionOrigins[0], largeJSON, 400},
		{"method", "GET", extensionAddress, ExtensionOrigins[0], "", 405},
		{"preflight", "OPTIONS", extensionAddress, ExtensionOrigins[0], "", 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := extensionRequest(handler, tc.method, "/v1/api-credits", tc.host, tc.origin, tc.body)
			if got.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", got.Code, tc.want, got.Body.String())
			}
		})
	}
}

func TestExtensionSavesAndLinksPrivately(t *testing.T) {
	isolateUserCache(t)
	saves := 0
	handler := ExtensionHandler(func() []Account { return testAccounts }, func(Result) { saves++ }, noToken)
	body, _ := json.Marshal(extensionBody(t))
	post := func() APICreditPool {
		t.Helper()
		got := extensionRequest(handler, "POST", "/v1/api-credits", extensionAddress, ExtensionOrigins[0], string(body))
		if got.Code != 204 {
			t.Fatalf("save = %d: %s", got.Code, got.Body.String())
		}
		pools, err := ReadAPICreditPools()
		if err != nil || len(pools) != 1 {
			t.Fatalf("pools = %+v, %v", pools, err)
		}
		return pools[0]
	}
	first, second := post(), post()
	if saves != 2 || second.Source != "extension" || second.LinkedTarget != "claude:odl" ||
		!second.LinkedTo("org-odl") || second.LinkedTo("org-default") || first.LinkSalt == second.LinkSalt ||
		!second.ObservedAt.Equal(first.ObservedAt) {
		t.Fatalf("saved pools = %+v, %+v; callbacks %d", first, second, saves)
	}
	dir, _ := stateDir()
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, path := range files {
		raw, _ := os.ReadFile(path)
		if strings.Contains(string(raw), "org-odl") || strings.Contains(string(raw), "org-api") {
			t.Fatal("raw organization persisted")
		}
	}
}

func TestExtensionAcknowledgesSavedReadingBeforeNotification(t *testing.T) {
	isolateUserCache(t)
	response := httptest.NewRecorder()
	called := false
	handler := ExtensionHandler(func() []Account { return testAccounts }, func(Result) {
		called = true
		if response.Code != http.StatusNoContent || !response.Flushed {
			t.Errorf("saved notification before acknowledgement: status=%d flushed=%t", response.Code, response.Flushed)
		}
		if pools, err := ReadAPICreditPools(); err != nil || len(pools) != 1 {
			t.Errorf("notification before reading persisted: %v", err)
		}
	}, noToken)
	body, err := json.Marshal(extensionBody(t))
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("POST", "http://"+extensionAddress+"/v1/api-credits", strings.NewReader(string(body)))
	request.Header.Set("Origin", ExtensionOrigins[0])
	handler.ServeHTTP(response, request)
	if !called {
		t.Fatal("saved notification was not called")
	}
}

func TestExtensionAmbiguousOrMissingLinkSavesUnlinked(t *testing.T) {
	for _, accounts := range [][]Account{
		nil,
		{{Key: "claude", OrgUUID: "org-odl"}, {Key: "claude:other", OrgUUID: "org-odl"}},
		{{Key: "invalid/key", OrgUUID: "org-odl"}},
	} {
		isolateUserCache(t)
		handler := ExtensionHandler(func() []Account { return accounts }, nil, noToken)
		raw, _ := json.Marshal(extensionBody(t))
		got := extensionRequest(handler, "POST", "/v1/api-credits", extensionAddress, ExtensionOrigins[0], string(raw))
		pools, _ := ReadAPICreditPools()
		if got.Code != 204 || len(pools) != 1 || pools[0].LinkedTarget != "" || pools[0].LinkSalt != "" || pools[0].LinkHash != "" {
			t.Fatalf("unlinked save = %d, %+v", got.Code, pools)
		}
	}
}

func TestExtensionSignOutRoundTrip(t *testing.T) {
	isolateUserCache(t)
	saves := 0
	handler := ExtensionHandler(nil, func(Result) { saves++ }, noToken)
	if state, err := ReadExtensionState(); err != nil || state.Status != "" {
		t.Fatalf("missing state = %+v, %v", state, err)
	}
	for _, body := range []string{`{"status":"other"}`, `{"status":"signed_out","extra":1}`, `{"status":"signed_out"}{}`} {
		if got := extensionRequest(handler, "POST", "/v1/status", extensionAddress, ExtensionOrigins[0], body); got.Code != 400 {
			t.Fatalf("bad status accepted: %d", got.Code)
		}
	}
	got := extensionRequest(handler, "POST", "/v1/status", extensionAddress, ExtensionOrigins[0], `{"status":"signed_out"}`)
	state, err := ReadExtensionState()
	if got.Code != 204 || err != nil || state.Status != "signed_out" || state.At.IsZero() || saves != 1 {
		t.Fatalf("state = %+v, %v, response %d", state, err, got.Code)
	}
	raw, _ := json.Marshal(extensionBody(t))
	got = extensionRequest(handler, "POST", "/v1/api-credits", extensionAddress, ExtensionOrigins[0], string(raw))
	state, err = ReadExtensionState()
	if got.Code != 204 || err != nil || state.Status != "signed_out" || saves != 2 {
		t.Fatalf("retained state = %+v, %v, response %d", state, err, got.Code)
	}
}

func TestExtensionObservationTime(t *testing.T) {
	isolateUserCache(t)
	handler := ExtensionHandler(nil, nil, noToken)
	for _, tc := range []struct {
		name     string
		observed string
		want     int
	}{
		{"missing", "", 400},
		{"invalid", "yesterday", 400},
		{"past", time.Now().Add(-5*time.Minute - time.Second).UTC().Format(time.RFC3339Nano), 400},
		{"future", time.Now().Add(time.Minute + 10*time.Second).UTC().Format(time.RFC3339Nano), 400},
		{"valid", time.Now().Add(-4 * time.Minute).UTC().Format(time.RFC3339Nano), 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := extensionBody(t)
			delete(body, "observed_at")
			if tc.observed != "" {
				body["observed_at"] = tc.observed
			}
			raw, _ := json.Marshal(body)
			got := extensionRequest(handler, "POST", "/v1/api-credits", extensionAddress, ExtensionOrigins[0], string(raw))
			if got.Code != tc.want {
				t.Fatalf("status = %d: %s", got.Code, got.Body.String())
			}
			if tc.want == 204 {
				pools, _ := ReadAPICreditPools()
				observed, _ := time.Parse(time.RFC3339Nano, tc.observed)
				if len(pools) != 1 || !pools[0].ObservedAt.Equal(observed) {
					t.Fatalf("observation changed: %+v", pools)
				}
			}
		})
	}
	now := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	for _, delta := range []time.Duration{-5 * time.Minute, time.Minute} {
		if _, err := extensionObservedAt(now.Add(delta).Format(time.RFC3339Nano), now); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExtensionReportsReadingTimeAcrossEndpoints(t *testing.T) {
	isolateUserCache(t)
	handler := ExtensionHandler(nil, nil, noToken)
	for _, endpoint := range []string{"/v1/resets", "/v1/duet-bonus", "/v1/status", "/v1/api-credits", "/v1/openai-api-credits"} {
		for _, tc := range []struct{ name, at, want string }{
			{"skew", time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano), "clock"},
			{"garbage", "yesterday", "rejected"},
			{"zero", "0001-01-01T00:00:00Z", "rejected"},
		} {
			t.Run(endpoint+"/"+tc.name, func(t *testing.T) {
				body := map[string]any{"observed_at": tc.at, "organization": "fixture"}
				switch endpoint {
				case "/v1/resets":
					body["grants"] = []any{}
				case "/v1/status":
					body = map[string]any{"status": "no_credits", "pool": poolHash("fixture"), "observed_at": tc.at}
				case "/v1/api-credits":
					body = extensionBody(t)
					body["observed_at"] = tc.at
				case "/v1/openai-api-credits":
					body = map[string]any{"pool": poolHash("fixture"), "name": "Fixture",
						"credits": map[string]any{"currency": "USD", "balance": 10, "grants": []any{}, "observed_at": tc.at}}
				}
				raw, _ := json.Marshal(body)
				response := extensionRequest(handler, "POST", endpoint, extensionAddress, ExtensionOrigins[0], string(raw))
				if response.Code != http.StatusBadRequest || response.Header().Get("Clawmeter-Reading") != tc.want {
					t.Fatalf("response = %d, status %q; want 400, %s", response.Code, response.Header().Get("Clawmeter-Reading"), tc.want)
				}
			})
		}
	}
}

func TestExtensionSavesResetsForATrackedOrganization(t *testing.T) {
	isolateUserCache(t)
	var results []Result
	handler := ExtensionHandler(func() []Account { return testAccounts }, func(result Result) { results = append(results, result) }, noToken)
	observed := time.Now().Add(-time.Minute).UTC()
	ends := observed.Add(10 * 24 * time.Hour).Format(time.RFC3339)
	body := func(org string) string {
		raw, err := json.Marshal(map[string]any{
			"observed_at": observed.Format(time.RFC3339Nano), "organization": org,
			"grants": []map[string]any{
				{"resets_left": 2, "starts_at": "2026-01-01T00:00:00Z", "ends_at": ends, "paused": false},
				{"resets_left": 1, "starts_at": "2026-01-01T00:00:00Z", "ends_at": ends, "paused": true},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if got := extensionRequest(handler, "POST", "/v1/resets", extensionAddress, ExtensionOrigins[0], body("org-odl")); got.Code != 204 || got.Header().Get("Clawmeter-Reading") != "" {
		t.Fatalf("resets = %d %q: %s", got.Code, got.Header().Get("Clawmeter-Reading"), got.Body.String())
	}
	summary, err := ReadSummaryFor("claude:odl")
	if err != nil {
		t.Fatal(err)
	}
	if len(summary.Credits) != 2 || !summary.ObservedAt.Equal(observed) || summary.MatchHash != AccountHash(summary.MatchSalt, "org-odl") {
		t.Fatalf("summary = %+v", summary)
	}
	if len(results) != 1 || !results[0].IsResets() || results[0].Resets.ResetCreditsTarget != "claude:odl" {
		t.Fatalf("results = %+v", results)
	}
	path, err := summaryPathFor("claude:odl")
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(path); err != nil || strings.Contains(string(raw), "org-odl") {
		t.Fatalf("saved summary holds the raw organization ID: %s, %v", raw, err)
	}

	// An organization Clawmeter doesn't track is accepted and dropped, and
	// the reply says so.
	if got := extensionRequest(handler, "POST", "/v1/resets", extensionAddress, ExtensionOrigins[0], body("org-other")); got.Code != 204 || got.Header().Get("Clawmeter-Reading") != "ignored" || len(results) != 1 {
		t.Fatalf("untracked = %d %q, results %d", got.Code, got.Header().Get("Clawmeter-Reading"), len(results))
	}
	for name, bad := range map[string]string{
		"no grants":  `{"observed_at":"` + observed.Format(time.RFC3339Nano) + `","organization":"org-odl"}`,
		"stale":      strings.Replace(body("org-odl"), observed.Format(time.RFC3339Nano), observed.Add(-time.Hour).Format(time.RFC3339Nano), 1),
		"bad grant":  strings.Replace(body("org-odl"), `"paused":false`, `"paused":null`, 1),
		"no count":   strings.Replace(body("org-odl"), `"resets_left":2`, `"resets_left":null`, 1),
		"null grant": strings.Replace(body("org-odl"), `"grants":[`, `"grants":[null,`, 1),
		"extra":      strings.Replace(body("org-odl"), `{"grants"`, `{"nonce":"x","grants"`, 1),
		"no account": strings.Replace(body("org-odl"), `"organization":"org-odl"`, `"organization":""`, 1),
	} {
		if got := extensionRequest(handler, "POST", "/v1/resets", extensionAddress, ExtensionOrigins[0], bad); got.Code != 400 {
			t.Errorf("%s = %d", name, got.Code)
		}
	}
	if len(results) != 1 {
		t.Fatalf("rejected readings were reported: %d", len(results))
	}
	if kept, err := ReadSummaryFor("claude:odl"); err != nil || kept.MatchSalt != summary.MatchSalt {
		t.Fatalf("a rejected reading replaced the summary: %+v, %v", kept, err)
	}

	// A delayed reading older than the saved one is dropped.
	observed = observed.Add(-30 * time.Second)
	if got := extensionRequest(handler, "POST", "/v1/resets", extensionAddress, ExtensionOrigins[0], body("org-odl")); got.Code != 204 || got.Header().Get("Clawmeter-Reading") != "" || len(results) != 1 {
		t.Fatalf("older reading = %d, results %d", got.Code, len(results))
	}
	if kept, err := ReadSummaryFor("claude:odl"); err != nil || kept.MatchSalt != summary.MatchSalt {
		t.Fatalf("an older reading replaced the summary: %+v, %v", kept, err)
	}
}

func TestExtensionJudgesGrantsOnTheReceiverClock(t *testing.T) {
	isolateUserCache(t)
	handler := ExtensionHandler(func() []Account { return testAccounts }, nil, noToken)
	// The reading is four minutes old; the grant started after it was read
	// but before it arrived, so it is usable now.
	now := time.Now()
	raw, err := json.Marshal(map[string]any{
		"observed_at": now.Add(-4 * time.Minute).UTC().Format(time.RFC3339Nano), "organization": "org-odl",
		"grants": []map[string]any{{"resets_left": 1, "starts_at": now.Add(-time.Minute).UTC().Format(time.RFC3339Nano),
			"ends_at": now.Add(time.Hour).UTC().Format(time.RFC3339Nano), "paused": false}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := extensionRequest(handler, "POST", "/v1/resets", extensionAddress, ExtensionOrigins[0], string(raw)); got.Code != 204 {
		t.Fatalf("resets = %d: %s", got.Code, got.Body.String())
	}
	if summary, err := ReadSummaryFor("claude:odl"); err != nil || len(summary.Credits) != 1 {
		t.Fatalf("summary = %+v, %v", summary, err)
	}
	// These grants came without a kind, as from an older extension, so the
	// count may include Fable resets.
	if summary, _ := ReadSummaryFor("claude:odl"); summary.Typed {
		t.Fatal("untyped grants saved as typed")
	}
}

func TestExtensionContactIsRecordedForAdmittedRequestsOnly(t *testing.T) {
	isolateUserCache(t)
	handler := ExtensionHandler(nil, nil, noToken)
	if !LastExtensionContact().IsZero() {
		t.Fatal("contact recorded before any request")
	}
	// A request from another origin is not the extension.
	extensionRequest(handler, "POST", "/v1/status", extensionAddress, "https://example.com", `{"status":"signed_out"}`)
	if !LastExtensionContact().IsZero() {
		t.Fatal("contact recorded for another origin")
	}
	// Even a reading Clawmeter rejects shows the extension is installed.
	extensionRequest(handler, "POST", "/v1/status", extensionAddress, ExtensionOrigins[0], `{"status":"other"}`)
	if at := LastExtensionContact(); time.Since(at) > time.Minute {
		t.Fatalf("contact = %v", at)
	}
}

// noToken is a user with no installed extension folder.
func noToken() (string, error) { return "", nil }

func TestExtensionPairsWithThisUsersExtension(t *testing.T) {
	isolateUserCache(t)
	send := func(handler http.Handler, token string) int {
		request := httptest.NewRequest("POST", "http://"+extensionAddress+"/v1/status", strings.NewReader(`{"status":"signed_out"}`))
		request.Host = extensionAddress
		request.Header.Set("Origin", ExtensionOrigins[0])
		if token != "" {
			request.Header.Set("Clawmeter-Token", token)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response.Code
	}
	folder := strings.Repeat("a", 64)
	token := func() (string, error) { return folder, nil }
	handler := ExtensionHandler(nil, nil, token)
	// Another user's extension is refused and does not count as contact.
	if got := send(handler, strings.Repeat("0", 64)); got != http.StatusUnauthorized {
		t.Fatalf("foreign token = %d", got)
	}
	if !LastExtensionContact().IsZero() {
		t.Fatal("a refused extension was recorded as contact")
	}
	// An extension from before pairing is accepted until a paired one speaks.
	if got := send(handler, ""); got != http.StatusNoContent {
		t.Fatalf("tokenless before pairing = %d", got)
	}
	if got := send(handler, folder); got != http.StatusNoContent {
		t.Fatalf("paired = %d", got)
	}
	if got := send(handler, ""); got != http.StatusUnauthorized {
		t.Fatalf("tokenless after pairing = %d", got)
	}
	// The receiver reads the folder each time, so a token another process
	// writes there is the one it accepts.
	folder = strings.Repeat("b", 64)
	if got := send(handler, strings.Repeat("a", 64)); got != http.StatusUnauthorized {
		t.Fatalf("replaced token = %d", got)
	}
	if got := send(handler, folder); got != http.StatusNoContent {
		t.Fatalf("new folder token = %d", got)
	}
	restarted := ExtensionHandler(nil, nil, token)
	if got := send(restarted, ""); got != http.StatusUnauthorized {
		t.Fatalf("tokenless after restart = %d", got)
	}
	// A cleared cache reopens the tokenless window until the next paired
	// reading.
	marker, err := pairedPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if got := send(restarted, ""); got != http.StatusNoContent {
		t.Fatalf("tokenless after a cleared cache = %d", got)
	}
	if got := send(restarted, folder); got != http.StatusNoContent {
		t.Fatalf("paired after a cleared cache = %d", got)
	}
	if got := send(restarted, ""); got != http.StatusUnauthorized {
		t.Fatalf("tokenless after pairing again = %d", got)
	}
	// Without a folder token nothing paired can be checked.
	if got := send(ExtensionHandler(nil, nil, noToken), folder); got != http.StatusUnauthorized {
		t.Fatalf("no folder = %d", got)
	}
	failing := ExtensionHandler(nil, nil, func() (string, error) { return "", os.ErrPermission })
	if got := send(failing, folder); got != http.StatusInternalServerError {
		t.Fatalf("unreadable folder = %d", got)
	}
	preflight := extensionRequest(handler, "OPTIONS", "/v1/status", extensionAddress, ExtensionOrigins[0], "")
	if !strings.Contains(preflight.Header().Get("Access-Control-Allow-Headers"), "Clawmeter-Token") {
		t.Fatalf("preflight allows %q", preflight.Header().Get("Access-Control-Allow-Headers"))
	}
}

func TestExtensionStoresTheNextCreditDate(t *testing.T) {
	isolateUserCache(t)
	handler := ExtensionHandler(func() []Account { return testAccounts }, nil, noToken)
	observed := time.Now().Add(-time.Minute).UTC()
	ends := observed.Add(10 * 24 * time.Hour).Format(time.RFC3339)
	body := func(extra string) string {
		return `{"observed_at":"` + observed.Format(time.RFC3339Nano) + `","organization":"org-odl","grants":[` +
			`{"resets_left":2,"starts_at":"2026-01-01T00:00:00Z","ends_at":"` + ends + `","paused":false}]` + extra + `}`
	}
	future := time.Now().Add(72 * time.Hour).UTC().Truncate(time.Second)
	past := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	for _, tc := range []struct {
		name  string
		extra string
		want  bool
		at    time.Time
	}{
		{"future", `,"next_credit_at":"` + future.Format(time.RFC3339) + `"`, true, future},
		{"absent", ``, false, time.Time{}},
		{"unparseable", `,"next_credit_at":"soon"`, false, time.Time{}},
		{"not a string", `,"next_credit_at":5`, false, time.Time{}},
		{"past", `,"next_credit_at":"` + past.Format(time.RFC3339) + `"`, false, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := extensionRequest(handler, "POST", "/v1/resets", extensionAddress, ExtensionOrigins[0], body(tc.extra)); got.Code != 204 {
				t.Fatalf("resets = %d: %s", got.Code, got.Body.String())
			}
			next, ok := NextCreditAt("claude:odl", "org-odl")
			if ok != tc.want || (ok && !next.Equal(tc.at)) {
				t.Fatalf("NextCreditAt() = %v, %v; want %v, %v", next, ok, tc.want, tc.at)
			}
			if _, ok := NextCreditAt("claude:odl", "org-other"); ok {
				t.Fatal("a date read for another organization was returned")
			}
		})
	}
}

func TestExtensionAccountFreshness(t *testing.T) {
	isolateUserCache(t)
	accounts := []Account{
		{Key: "claude", Label: "Account B"},
		{Key: "claude:odl", Label: ""},
	}
	folder := strings.Repeat("a", 64)
	handler := ExtensionHandler(func() []Account { return accounts }, nil,
		func() (string, error) { return folder, nil })
	get := func(method, host, origin, token string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, "http://"+extensionAddress+"/v1/account-freshness", nil)
		request.Host = host
		request.Header.Set("Origin", origin)
		if token != "" {
			request.Header.Set("Clawmeter-Token", token)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	// Brave (Chromium) sends no Origin on an extension's GET, so the extension POSTs this
	// read as it does its other calls. A GET is refused by its method.
	for _, tc := range []struct {
		name, method, host, origin string
		want                       int
	}{
		{"host", "POST", "localhost:17344", ExtensionOrigins[0], http.StatusForbidden},
		{"origin", "POST", extensionAddress, "https://platform.claude.com", http.StatusForbidden},
		{"no origin", "POST", extensionAddress, "", http.StatusForbidden},
		{"method", "GET", extensionAddress, ExtensionOrigins[0], http.StatusMethodNotAllowed},
		{"preflight", "OPTIONS", extensionAddress, ExtensionOrigins[0], http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := get(tc.method, tc.host, tc.origin, folder); got.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", got.Code, tc.want, got.Body.String())
			}
		})
	}
	if got := get("OPTIONS", extensionAddress, ExtensionOrigins[0], ""); !strings.Contains(got.Header().Get("Access-Control-Allow-Headers"), "Clawmeter-Token") {
		t.Fatalf("preflight allows %q", got.Header().Get("Access-Control-Allow-Headers"))
	}
	if got := get("POST", extensionAddress, ExtensionOrigins[0], strings.Repeat("0", 64)); got.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token = %d", got.Code)
	}

	now := time.Now()
	if err := WriteAPICreditPool(APICreditPool{
		Pool: poolHash("org-a"), Name: "Organization A", Currency: "USD",
		Balance: 100, MonthResetsAt: now.Add(24 * time.Hour), ObservedAt: now.Add(-120 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	// A retired pool is not a reading and is not named, as in status.
	if err := retireAPICreditPool(poolHash("org-retired"), now); err != nil {
		t.Fatal(err)
	}
	// A summary observed in the future, as after the clock was set back,
	// is age 0, and a blank label still names the account.
	if err := WriteSummary(GrantSummary{
		Credits: []time.Time{now.Add(24 * time.Hour)}, ObservedAt: now.Add(time.Minute),
		ResetCreditsTarget: "claude:odl", MatchSalt: "salt", MatchHash: "hash",
	}); err != nil {
		t.Fatal(err)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	openAIDir := filepath.Join(cache, "clawmeter", "openai-api-credits")
	if err := os.MkdirAll(openAIDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeSnapshot := func(pool string, snapshot map[string]any) {
		raw, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(openAIDir, pool+".json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeSnapshot(poolHash("org-c"), map[string]any{
		"pool": poolHash("org-c"), "name": "Organization C",
		"credits": map[string]any{"currency": "USD", "balance": 100, "grants": []any{},
			"observed_at": now.Add(-3600 * time.Second).UTC().Format(time.RFC3339Nano)},
	})
	// A link alone is not a balance, so its age is null.
	writeSnapshot(poolHash("org-d"), map[string]any{
		"pool": poolHash("org-d"), "name": "Organization D",
		"link": map[string]any{"state": "unlinked", "observed_at": now.UTC().Format(time.RFC3339Nano)},
	})

	got := get("POST", extensionAddress, ExtensionOrigins[0], folder)
	if got.Code != http.StatusOK {
		t.Fatalf("freshness = %d: %s", got.Code, got.Body.String())
	}
	if got.Header().Get("Content-Type") != "application/json" || got.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("headers = %q, %q", got.Header().Get("Content-Type"), got.Header().Get("Cache-Control"))
	}
	want := `{"accounts":[{"source":"api_credits","name":"Organization A","age_seconds":120,"live":true},{"source":"resets","name":"Account B","age_seconds":null,"live":false},{"source":"resets","name":"Claude account","age_seconds":0,"live":true},{"source":"openai","name":"Organization C","age_seconds":3600,"live":false},{"source":"openai","name":"Organization D","age_seconds":null,"live":false}]}`
	if got.Body.String() != want {
		t.Fatalf("body = %s\nwant %s", got.Body.String(), want)
	}
	// The paired reading above makes a token required from then on, as on
	// the POST routes.
	if got := get("POST", extensionAddress, ExtensionOrigins[0], ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("missing token = %d", got.Code)
	}
}

func TestExtensionAccountFreshnessEmptyAndFailedRead(t *testing.T) {
	isolateUserCache(t)
	handler := ExtensionHandler(nil, nil, noToken)
	got := extensionRequest(handler, "POST", "/v1/account-freshness", extensionAddress, ExtensionOrigins[0], "")
	if got.Code != http.StatusOK || got.Body.String() != `{"accounts":[]}` {
		t.Fatalf("empty freshness = %d %s", got.Code, got.Body.String())
	}
	// The question writes nothing: the OpenAI store is still not created.
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cache, "clawmeter", "openai-api-credits")); !os.IsNotExist(err) {
		t.Fatalf("freshness created the OpenAI store: %v", err)
	}

	accounts := []Account{{Key: "claude", Label: "Account B"}}
	handler = ExtensionHandler(func() []Account { return accounts }, nil, noToken)
	path, err := summaryPathFor("claude")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	got = extensionRequest(handler, "POST", "/v1/account-freshness", extensionAddress, ExtensionOrigins[0], "")
	if got.Code != http.StatusInternalServerError || strings.Contains(got.Body.String(), "accounts") {
		t.Fatalf("failed read = %d %s, want 500 with no list", got.Code, got.Body.String())
	}
}

func TestExtensionAccountFreshnessNeverLeavesOutADamagedReading(t *testing.T) {
	isolateUserCache(t)
	handler := ExtensionHandler(nil, nil, noToken)
	ask := func() *httptest.ResponseRecorder {
		return extensionRequest(handler, "POST", "/v1/account-freshness", extensionAddress, ExtensionOrigins[0], "")
	}
	// A retired pool is a marker, not a reading: it is skipped, and the list is still complete.
	if err := retireAPICreditPool(poolHash("org-retired"), time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := ask(); got.Code != http.StatusOK || got.Body.String() != `{"accounts":[]}` {
		t.Fatalf("retired pool = %d %s", got.Code, got.Body.String())
	}
	// A saved Console reading that cannot be read makes the whole answer unavailable.
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	damagedConsole := filepath.Join(dir, apiCreditFilePrefix+poolHash("org-damaged")[:16]+".json")
	if err := os.WriteFile(damagedConsole, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ask(); got.Code != http.StatusInternalServerError || strings.Contains(got.Body.String(), "accounts") {
		t.Fatalf("damaged Console reading = %d %s, want 500 with no list", got.Code, got.Body.String())
	}
	if err := os.Remove(damagedConsole); err != nil {
		t.Fatal(err)
	}
	// So does an OpenAI receipt that cannot be read. A file that is not a receipt is not one.
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	openAIDir := filepath.Join(cache, "clawmeter", "openai-api-credits")
	if err := os.MkdirAll(openAIDir, 0o700); err != nil {
		t.Fatal(err)
	}
	damagedReceipt := filepath.Join(openAIDir, poolHash("org-damaged")+".json")
	if err := os.WriteFile(damagedReceipt, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ask(); got.Code != http.StatusInternalServerError || strings.Contains(got.Body.String(), "accounts") {
		t.Fatalf("damaged OpenAI receipt = %d %s, want 500 with no list", got.Code, got.Body.String())
	}
	if err := os.Remove(damagedReceipt); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(openAIDir, "notes.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ask(); got.Code != http.StatusOK || got.Body.String() != `{"accounts":[]}` {
		t.Fatalf("file that is not a receipt = %d %s", got.Code, got.Body.String())
	}
}

func TestFreshnessEntryNamesBlankAccounts(t *testing.T) {
	now := time.Now()
	for source, want := range map[string]string{
		"api_credits": "Claude Console organization",
		"resets":      "Claude account",
		"openai":      "OpenAI organization",
	} {
		fallback := map[string]string{
			"api_credits": "Claude Console organization",
			"resets":      "Claude account",
			"openai":      "OpenAI organization",
		}[source]
		if entry := freshnessEntry(source, "", fallback, nil, now); entry.Name != want || entry.AgeSeconds != nil || entry.Live {
			t.Fatalf("%s blank name = %+v, want name %q, null age, not live", source, entry, want)
		}
	}
}
