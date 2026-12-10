package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDotEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	os.WriteFile(path, []byte("# comment\n\nOS_TEST_A=plain\nexport OS_TEST_B=\"quoted value\"\nOS_TEST_C='single'\r\nOS_TEST_KEEP=from-file\n"), 0o600)
	t.Setenv("OS_TEST_KEEP", "from-env")
	for _, k := range []string{"OS_TEST_A", "OS_TEST_B", "OS_TEST_C"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	if err := LoadDotEnv(path); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"OS_TEST_A": "plain", "OS_TEST_B": "quoted value", "OS_TEST_C": "single", "OS_TEST_KEEP": "from-env"} {
		if got := os.Getenv(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if err := LoadDotEnv(filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Fatalf("missing file: %v", err)
	}
	bad := filepath.Join(t.TempDir(), "bad")
	os.WriteFile(bad, []byte("NOT A PAIR\n"), 0o600)
	if err := LoadDotEnv(bad); err == nil {
		t.Fatal("accepted a malformed line")
	}
}

func TestPollIntervalBounds(t *testing.T) {
	for v, ok := range map[string]bool{"": true, "5m": true, "90m": true, "1m": false, "3h": false, "soon": false} {
		t.Setenv("REPRISE_POLL_INTERVAL", v)
		if _, err := Load(false); (err == nil) != ok {
			t.Errorf("interval %q: err = %v", v, err)
		}
	}
}

func TestNowPlayingIntervalBounds(t *testing.T) {
	for v, ok := range map[string]bool{"": true, "30s": true, "10m": true, "5s": false, "1h": false, "often": false} {
		t.Setenv("REPRISE_NOW_PLAYING_INTERVAL", v)
		if _, err := Load(false); (err == nil) != ok {
			t.Errorf("interval %q: err = %v", v, err)
		}
	}
}
