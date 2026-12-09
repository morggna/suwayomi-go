package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigAndPrivateFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("port=19800\nauth_mode='NONE'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SUWAYOMI_GO_DATA_DIR", dir)
	config, err := Load()
	if err != nil || config.Port != 19800 || len(config.JWTSecret) < 32 {
		t.Fatal("configuration did not load", err)
	}
	second, err := Load()
	if err != nil || second.JWTSecret != config.JWTSecret {
		t.Fatal("JWT secret not persisted", err)
	}
	prefs, err := OpenPreferences(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = prefs.Set("99", map[string]string{"quality": "high"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"jwt.secret", "source_prefs.json"} {
		st, err := os.Stat(filepath.Join(dir, name))
		if err != nil || st.Mode().Perm() != 0600 {
			t.Fatalf("%s must use mode 0600", name)
		}
	}
	prefs, err = OpenPreferences(dir)
	if err != nil || prefs.Get("99")["quality"] != "high" {
		t.Fatal("preference not persisted", err)
	}
}
