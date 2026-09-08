package config

import (
	"os"
	"strings"
	"testing"
)

// An environment variable set to empty is a mistake, not a request for the
// default — and it used to be taken as both a request for the default and a
// reason to skip the settings file.
//
// NEXUSCORE_CORS_ORIGINS= — a blank line in a .env, an unset Environment= in a
// unit file — took both wrong turns at once: ApplyFile skipped the tightened
// value in nexuscore.json because os.LookupEnv says the variable is set, and
// then getEnv ignored the empty value and handed back "*", which echoes any
// Origin back with Access-Control-Allow-Headers: Authorization.
//
// config/modules.go:63 already calls this exact trap folklore and fixed it for
// NEXUSCORE_MODULES, where an explicit empty *is* a value ("no modules"). For
// everything read through getEnv it is not a value, so it is an error that
// names the variable.
func TestAnEmptySettingIsRefusedRatherThanDefaulted(t *testing.T) {
	for _, key := range []string{
		"NEXUSCORE_CORS_ORIGINS",
		"NEXUSCORE_LISTEN_ADDR",
		"NEXUSCORE_ROLE",
		"NEXUSCORE_NODE_ID",
	} {
		t.Run(key, func(t *testing.T) {
			setRequired(t)
			t.Setenv(key, "")
			_, err := Load()
			if err == nil {
				t.Fatalf("%s= was accepted", key)
			}
			if !strings.Contains(err.Error(), key) {
				t.Errorf("error %q does not name %s, so nobody can act on it", err, key)
			}
		})
	}
}

// Unset is still the default, which is the whole single-node deployment.
func TestUnsetSettingsStillDefault(t *testing.T) {
	setRequired(t)
	for _, key := range []string{
		"NEXUSCORE_CORS_ORIGINS", "NEXUSCORE_LISTEN_ADDR", "NEXUSCORE_ROLE", "NEXUSCORE_NODE_ID",
	} {
		t.Setenv(key, "placeholder") // so the cleanup restores whatever was there
		os.Unsetenv(key)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load with nothing set: %v", err)
	}
	if cfg.CORSOrigins != "*" || cfg.ListenAddr != ":8080" {
		t.Errorf("defaults did not apply: CORS %q, listen %q", cfg.CORSOrigins, cfg.ListenAddr)
	}
}
