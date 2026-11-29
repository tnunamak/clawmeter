package opencode

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// No test in this package may touch the developer's real cache: the monthly
// reset store lives in the cache directory, and a fake reset left there would be
// measured against by the next real fetch. TestMain points every cache lookup at
// a temp directory and fails the run if a test left the store in it, which means
// the test used New() without setting resetsFile.
func TestMain(m *testing.M) {
	cache, err := os.MkdirTemp("", "opencode-cache-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Setenv("XDG_CACHE_HOME", cache)
	os.Setenv("LocalAppData", cache)
	os.Setenv("HOME", cache)
	code := m.Run()
	if _, err := os.Stat(filepath.Join(cache, "clawmeter", resetsFileName)); err == nil {
		fmt.Fprintln(os.Stderr, "FAIL: a test wrote the monthly reset store to the cache directory; set p.resetsFile to a temp file")
		code = 1
	}
	os.RemoveAll(cache)
	os.Exit(code)
}
