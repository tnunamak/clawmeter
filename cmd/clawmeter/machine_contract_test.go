package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func machineSchema(t *testing.T, name string) *jsonschema.Schema {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "schemas", name))
	if err != nil {
		t.Fatal(err)
	}
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	location := "file:///" + name
	if err := c.AddResource(location, raw); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile(location)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func machineCacheDir(home string) string {
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(home, "AppData", "Local", "clawmeter")
	case "darwin":
		return filepath.Join(home, "Library", "Caches", "clawmeter")
	default:
		return filepath.Join(home, ".cache", "clawmeter")
	}
}

// Run the executable only with invented empty homes and local history. The
// configured-source states are exercised by the real serializers in contract.
func TestMachineExecutableOfflineContract(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("invented home cannot isolate executable discovery on Windows")
	}
	bin := buildBinary(t)
	statusSchema, historySchema := machineSchema(t, "status-v1.schema.json"), machineSchema(t, "history-v1.schema.json")
	for _, tc := range []struct{ name, cache string }{{"empty", ""}, {"old", "{\"version\":1,\"provider_data\":{\"fixture\":{\"provider\":\"fixture\",\"windows\":[{\"name\":\"7d\",\"utilization\":99}]}}}"}, {"damaged", "{unclosed"}} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			dir := machineCacheDir(home)
			if tc.cache != "" {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "usage.json"), []byte(tc.cache), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// No inherited tokens, configuration or executable discovery. A mistaken
			// HTTP request cannot reach a provider; the proxy points at a closed local port.
			env := []string{"HTTP_PROXY=http://127.0.0.1:9", "HTTPS_PROXY=http://127.0.0.1:9"}
			out, stderr, code := runWithHomeEnv(t, bin, home, env, "status", "--json", "--no-history")
			if code != 0 || stderr != "" {
				t.Fatalf("status exit %d stderr=%q, stdout=%q", code, stderr, out)
			}
			var raw map[string]any
			if err := json.Unmarshal([]byte(out), &raw); err != nil {
				t.Fatal(err)
			}
			if err := statusSchema.Validate(raw); err != nil {
				t.Fatal(err)
			}
			if len(raw["providers"].(map[string]any)) != 0 || raw["error"] != "no active providers" {
				t.Fatalf("empty home invented usage: %s", out)
			}
			agent, stderr, code := runWithHomeEnv(t, bin, home, env, "status", "--agent", "--no-history")
			if code != 0 || stderr != "" || !strings.HasPrefix(agent, "Quota: no active quota data") {
				t.Fatalf("agent exit %d stdout=%q stderr=%q", code, agent, stderr)
			}
		})
	}
	home := t.TempDir()
	dir := filepath.Join(machineCacheDir(home), "history")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	var lines []string
	for i := 2; i >= 1; i-- {
		m := map[string]any{"schema_version": 1, "reading_time": now.Add(time.Duration(i) * time.Hour), "recorded_at": now.Add(time.Duration(i)*time.Hour + time.Second), "provider": "fixture", "account": "Fixture", "source": "fixture", "window": "7d", "window_minutes": 10080, "used_percent": i, "resets_at": now.Add(7 * 24 * time.Hour), "age_seconds": 1}
		if i == 1 {
			m["observation_source"] = "statusline"
		}
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	if err := os.WriteFile(filepath.Join(dir, "usage-2026-01.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, stderr, code := runWithHome(t, bin, home, "history", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("history exit %d stdout=%q stderr=%q", code, out, stderr)
	}
	var rows []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var raw map[string]any
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			t.Fatal(err)
		}
		if err := historySchema.Validate(raw); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, raw)
	}
	if len(rows) != 2 || rows[0]["used_percent"] != float64(1) || rows[1]["used_percent"] != float64(2) || rows[0]["observation_source"] != "statusline" || rows[1]["observation_source"] != nil || rows[0]["window_minutes"] != float64(10080) || rows[0]["age_seconds"] != float64(1) {
		t.Fatalf("history order/units/optional fields: %s", out)
	}
}
