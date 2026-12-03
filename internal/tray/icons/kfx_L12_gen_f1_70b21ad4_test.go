package icons

import "testing"

func TestNormalizeMeterLabelKeepsTwoAcceptedUnicodeCharacters(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"éA", "ÉA"},
		{" -界９Z ", "界９"},
		{"A-2Z", "A2"},
		{" !! ", ""},
	} {
		if got := normalizeMeterLabel(tc.input); got != tc.want {
			t.Errorf("normalizeMeterLabel(%q) = %q; want %q", tc.input, got, tc.want)
		}
	}
}
