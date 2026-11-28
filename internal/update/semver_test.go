package update

import "testing"

func TestParseVersionNumericPrereleaseRules(t *testing.T) {
	for _, tag := range []string{"v1.2.3", "1.2.3-0", "1.2.3-01a", "1.2.3-rc.1+0007"} {
		t.Run(tag, func(t *testing.T) {
			if _, err := parseVersion(tag); err != nil {
				t.Fatalf("parseVersion(%q) rejected a valid version: %v", tag, err)
			}
		})
	}
	for _, tag := range []string{"1.2", "01.2.3", "1.2.3-00", "1.2.3-rc.01", "1.2.3-alpha..1"} {
		t.Run(tag, func(t *testing.T) {
			if _, err := parseVersion(tag); err == nil {
				t.Fatalf("parseVersion(%q) accepted an invalid version", tag)
			}
		})
	}
}

func TestNewerVersionSemverPrecedence(t *testing.T) {
	tests := []struct {
		name, current, next string
		want                bool
	}{
		{"patch", "v1.2.9", "1.2.10", true},
		{"same version", "1.2.3", "v1.2.3", false},
		{"release follows prerelease", "1.2.3-rc.1", "1.2.3", true},
		{"prerelease precedes release", "1.2.3", "1.2.3-rc.1", false},
		{"numeric identifiers", "1.2.3-rc.9", "1.2.3-rc.10", true},
		{"numeric before lexical", "1.2.3-9", "1.2.3-alpha", true},
		{"lexical after numeric", "1.2.3-alpha", "1.2.3-99", false},
		{"shorter prefix first", "1.2.3-alpha", "1.2.3-alpha.1", true},
		{"build metadata ignored", "1.2.3+1", "1.2.3+999", false},
		{"beyond uint64", "18446744073709551615.2.3", "18446744073709551616.2.3", true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := newerVersion(test.current, test.next)
			if err != nil || got != test.want {
				t.Fatalf("newerVersion(%q, %q) = %t, %v; want %t, nil", test.current, test.next, got, err, test.want)
			}
		})
	}
}

func TestNewerVersionRejectsInvalidInputOnEitherSide(t *testing.T) {
	for _, pair := range [][2]string{{"1.2.3-01", "1.2.4"}, {"1.2.3", "1.2.4-rc.01"}} {
		if newer, err := newerVersion(pair[0], pair[1]); err == nil || newer {
			t.Errorf("newerVersion(%q, %q) = %t, %v; want false and an error", pair[0], pair[1], newer, err)
		}
	}
}
