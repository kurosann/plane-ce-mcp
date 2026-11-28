package main

import "testing"

// TestEffectiveVersionPrefersInjectedVersion pins the release path: when the
// linker injects a version, no build info may override it.
func TestEffectiveVersionPrefersInjectedVersion(t *testing.T) {
	orig := version
	t.Cleanup(func() { version = orig })

	version = "9.9.9"
	if got := effectiveVersion(); got != "9.9.9" {
		t.Fatalf("effectiveVersion() = %q, want the injected 9.9.9", got)
	}
}

// TestEffectiveVersionFallsBackSafely covers the default path: a plain build
// and `go test` both report no usable module version, so the constant wins and
// the result is never empty.
func TestEffectiveVersionFallsBackSafely(t *testing.T) {
	orig := version
	t.Cleanup(func() { version = orig })

	version = defaultVersion
	got := effectiveVersion()
	if got == "" {
		t.Fatal("effectiveVersion() is empty")
	}
	if mv := moduleVersion(); mv != "" {
		if got != mv {
			t.Fatalf("effectiveVersion() = %q, want build-info version %q", got, mv)
		}
		return
	}
	if got != defaultVersion {
		t.Fatalf("effectiveVersion() = %q, want default %q", got, defaultVersion)
	}
}

// TestNormalizeModuleVersion pins how build stamps reach users: tag prefix and
// VCS metadata are removed, and unusable stamps are rejected.
func TestNormalizeModuleVersion(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"v1.0.2", "1.0.2"},
		{"1.0.2", "1.0.2"},
		{"v1.0.1+dirty", "1.0.1"},
		{"1.0.1+dirty", "1.0.1"},
		{"v1.2.0-rc1", "1.2.0-rc1"},
		{"", ""},
		{"(devel)", ""},
		{"v", ""},
	}
	for _, c := range cases {
		if got := normalizeModuleVersion(c.raw); got != c.want {
			t.Errorf("normalizeModuleVersion(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}
