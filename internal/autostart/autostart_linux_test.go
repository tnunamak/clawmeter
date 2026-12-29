package autostart

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEscapeDesktopExec(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "/usr/bin/clawmeter", `"/usr/bin/clawmeter"`},
		{"space", "/home/joe smith/bin/clawmeter", `"/home/joe smith/bin/clawmeter"`},
		{"backslash", `C:\Program Files\clawmeter.exe`, `"C:\\Program Files\\clawmeter.exe"`},
		{"dollar", "/opt/$user/clawmeter", `"/opt/\$user/clawmeter"`},
		{"quote", `/tmp/"weird"/clawmeter`, `"/tmp/\"weird\"/clawmeter"`},
		{"backtick", "/tmp/`cmd`/clawmeter", "\"/tmp/\\`cmd\\`/clawmeter\""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := escapeDesktopExec(c.in)
			if got != c.want {
				t.Fatalf("escapeDesktopExec(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestRenderDesktopEntryContainsExec(t *testing.T) {
	out := renderDesktopEntry("/home/joe smith/bin/clawmeter")
	if !strings.Contains(out, `Exec="/home/joe smith/bin/clawmeter" tray`) {
		t.Fatalf("desktop entry missing escaped Exec line:\n%s", out)
	}
	if !strings.Contains(out, "Type=Application") {
		t.Fatalf("desktop entry missing Type line:\n%s", out)
	}
}

func TestDesktopEntryEnablesGNOMEAutostart(t *testing.T) {
	entry := renderDesktopEntry("/bin/clawmeter")
	for _, line := range strings.Split(entry, "\n") {
		if line == "X-GNOME-Autostart-enabled=true" {
			return
		}
	}
	t.Fatalf("GNOME would not start the enabled application: %s", entry)
}

func TestSudoUninstallRefusesPreservedHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("SUDO_UID", "1234")
	path, err := desktopPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Uninstall(); err == nil {
		t.Error("uninstall accepted another home directory")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "fixture" {
		t.Fatalf("login entry = %q, %v", got, err)
	}
}
