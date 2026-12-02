package opencode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadServiceBounds(t *testing.T) {
	dir := t.TempDir()
	p := &Provider{serviceFile: filepath.Join(dir, "service.json")}
	check := func(want string) {
		t.Helper()
		if _, err := p.readService(); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("readService error = %v, want %q", err, want)
		}
	}
	check("service file not found")
	if err := os.WriteFile(p.serviceFile, []byte(strings.Repeat(" ", 70<<10)), 0600); err != nil {
		t.Fatal(err)
	}
	check("service file is too large")
	valid := `{"url":"http://127.0.0.1:43123","password":"fixture-not-a-secret"}`
	if err := os.WriteFile(p.serviceFile, []byte(valid), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := p.readService()
	if err != nil || info.URL != "http://127.0.0.1:43123" {
		t.Fatalf("valid service file did not parse: %v", err)
	}
	p.serviceFile = dir
	check("cannot read OpenCode service file")
}
