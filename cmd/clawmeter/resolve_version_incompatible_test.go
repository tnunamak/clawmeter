package main

import "testing"

func TestReleaseVersionOrDev_IncompatibleV2Release(t *testing.T) {
	for _, tc := range []struct{ version, want string }{
		{"v2.0.0+incompatible", "v2.0.0"},
		{"v0.34.4", "v0.34.4"},
		{"v2.0.1-0.20261127123456-abcdef123456+dirty", "dev"},
		{"v2.0.1-0.20261127123456-abcdef123456+incompatible", "dev"},
		{"v2.0.0+dirty", "dev"},
		{"v2.0.0+other", "dev"},
		{"(devel)", "dev"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			if got := releaseVersionOrDev(tc.version); got != tc.want {
				t.Errorf("releaseVersionOrDev(%q) = %q, want %q", tc.version, got, tc.want)
			}
		})
	}
}
