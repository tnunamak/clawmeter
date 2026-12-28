package browserext

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/tnunamak/clawmeter/extension"
)

var testPairing = []byte(`{"token":"one"}`)

func TestInstallWritesThePairingForThisUserOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "extension")
	if err := installTo(dir, testPairing); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, pairingFile)
	if !private(path) {
		t.Fatal("pairing file is not private")
	}
	// A new token is a different installation.
	other := []byte(`{"token":"two"}`)
	if installed(dir, other) {
		t.Fatal("a folder with another token counts as installed")
	}
	if err := installTo(dir, other); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != string(other) {
		t.Fatalf("pairing = %s, %v", data, err)
	}
	// A pairing others can read is rewritten.
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		if installed(dir, other) {
			t.Fatal("a readable pairing counts as installed")
		}
	}
}

func TestInstallKeepsTheFolderTokenAcrossProcesses(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("LOCALAPPDATA", data)
	t.Setenv("HOME", data)
	if token, err := Token(); err != nil || token != "" {
		t.Fatalf("token before install = %q, %v", token, err)
	}
	if _, err := Install(); err != nil {
		t.Fatal(err)
	}
	first, err := Token()
	if err != nil || len(first) != 64 {
		t.Fatalf("token = %q, %v", first, err)
	}
	// Another install, as from the command line while the tray runs, keeps it.
	if _, err := Install(); err != nil {
		t.Fatal(err)
	}
	if again, err := Token(); err != nil || again != first {
		t.Fatalf("token changed: %q, %v", again, err)
	}
	// A copy others could read is replaced with a new token.
	if runtime.GOOS != "windows" {
		dir, _ := Dir()
		if err := os.Chmod(filepath.Join(dir, pairingFile), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Install(); err != nil {
			t.Fatal(err)
		}
		if again, err := Token(); err != nil || again == first || len(again) != 64 {
			t.Fatalf("exposed token kept: %q, %v", again, err)
		}
	}
}

func TestInstallWritesTheExtensionAndRemovesStaleFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "extension")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "old.js")
	if err := os.WriteFile(stale, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := installTo(dir, testPairing); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"manifest.json", "background.js", "popup.html", filepath.Join("icons", "icon-128.png")} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s missing: %v", name, err)
		}
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale file kept: %v", err)
	}
	// A second install leaves the files as they are.
	before, _ := os.Stat(filepath.Join(dir, "manifest.json"))
	if err := installTo(dir, testPairing); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(filepath.Join(dir, "manifest.json"))
	if !before.ModTime().Equal(after.ModTime()) {
		t.Error("an unchanged file was rewritten")
	}
}

func TestSetupURLCarriesTheFolderInTheFragment(t *testing.T) {
	got := SetupURL("/home/a b/.local/share/clawmeter/extension")
	if got != SetupPage+"#dir=%2Fhome%2Fa+b%2F.local%2Fshare%2Fclawmeter%2Fextension" {
		t.Fatalf("SetupURL = %q", got)
	}
}

func TestInstallReplacesLinksWithoutWritingThroughThem(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(filepath.Join(outside, "icons"), 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(outside, "icons", "icon-128.png")
	if err := os.WriteFile(keep, []byte("not ours"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The install folder's icons folder links outside it.
	dir := filepath.Join(root, "clawmeter", "extension")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "icons"), filepath.Join(dir, "icons")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if err := installTo(dir, testPairing); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(keep); string(data) != "not ours" {
		t.Fatal("wrote through a link")
	}
	if info, err := os.Lstat(filepath.Join(dir, "icons")); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("icons = %v, %v", info, err)
	}
	if !installed(dir, testPairing) {
		t.Fatal("install incomplete")
	}

	// The install folder itself is a link: it becomes a real folder.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	if err := installTo(dir, testPairing); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(keep); string(data) != "not ours" {
		t.Fatal("wrote through the linked folder")
	}
	if info, err := os.Lstat(dir); err != nil || info.Mode()&os.ModeSymlink != 0 || !installed(dir, testPairing) {
		t.Fatalf("folder = %v, %v", info, err)
	}
}

func TestConcurrentInstallsLeaveOneCompleteFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "extension")
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- installTo(dir, testPairing)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if !installed(dir, testPairing) {
		t.Fatal("install incomplete")
	}
	entries, _ := os.ReadDir(filepath.Dir(dir))
	if len(entries) != 1 {
		t.Fatalf("staging left behind: %v", entries)
	}
}

// The worker finds out that its files were replaced by this one line.
func TestInstallWritesTheBuildIntoTheWorker(t *testing.T) {
	source, err := extension.Files.ReadFile("background.js")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(source), sourceBuild); n != 1 {
		t.Fatalf("background.js holds %q %d times", sourceBuild, n)
	}
	dir := filepath.Join(t.TempDir(), "extension")
	if err := installTo(dir, testPairing); err != nil {
		t.Fatal(err)
	}
	installedWorker, err := os.ReadFile(filepath.Join(dir, "background.js"))
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`(?m)^const build = "[0-9a-f]{16}";$`)
	if !line.Match(installedWorker) {
		t.Fatal("the installed worker has no build")
	}
	if line.ReplaceAllString(string(installedWorker), sourceBuild) != string(source) {
		t.Fatal("more than the build changed")
	}
}
