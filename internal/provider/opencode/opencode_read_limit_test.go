package opencode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadServiceBoundsInput(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int
		want string
	}{
		{"normal", 1024, ""},
		{"exactly at limit", 64 * 1024, ""},
		{"first byte over limit", 64*1024 + 1, "limit"},
		{"large", 200 * 1024, "limit"},
		{"missing", 0, "OpenCode service file not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "service.json")
			p := &Provider{serviceFile: path}
			const doc = `{"url":"http://127.0.0.1:4096","password":"fixture-only"}`
			if tc.size > 0 {
				if err := os.WriteFile(path, []byte(doc+strings.Repeat(" ", tc.size-len(doc))), 0600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := p.readService()
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error = %v, want containing %q", err, tc.want)
				}
				return
			}
			if err != nil || got.URL != "http://127.0.0.1:4096" || got.Password != "fixture-only" {
				t.Errorf("expected unchanged valid fixture fields; error = %v", err)
			}
		})
	}
}
