package autostart

import (
	"strings"
	"testing"
)

func TestRootIsSentToTheDesktopUserOnMacAndLinux(t *testing.T) {
	for _, tc := range []struct {
		os     string
		uid    int
		refuse bool
	}{{"darwin", 0, true}, {"darwin", 501, false}, {"linux", 0, true}, {"linux", 1000, false}, {"windows", -1, false}} {
		err := userError("--install", tc.os, tc.uid)
		if (err != nil) != tc.refuse {
			t.Fatalf("%s uid %d: %v", tc.os, tc.uid, err)
		}
		if tc.refuse && (!strings.Contains(err.Error(), "tray --install as the logged-in desktop user") || !strings.Contains(err.Error(), "without sudo")) {
			t.Fatalf("refusal must explain what to do: %v", err)
		}
	}
}

func TestRootWithoutOwnEntryGetsUninstallGuidanceOnLinux(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		err := userError("--uninstall", goos, 0)
		if err == nil || !strings.Contains(err.Error(), "tray --uninstall as the logged-in desktop user") || !strings.Contains(err.Error(), "without sudo") {
			t.Fatalf("%s root uninstall guidance: %v", goos, err)
		}
		if err := userError("--uninstall", goos, 1000); err != nil {
			t.Fatalf("%s desktop user refused: %v", goos, err)
		}
	}
}
