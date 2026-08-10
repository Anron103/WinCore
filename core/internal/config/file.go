package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DefaultFileName is the settings file Core reads at startup, looked for beside
// the binary unless NEXUSCORE_CONFIG_FILE names another path.
const DefaultFileName = "nexuscore.json"

// SecretsKeyVar is the one setting the file may not carry.
//
// It is the key that decrypts every stored bot token. A settings page that can
// write it can also be made to read it back, and a UI that shows you the key
// protecting your credentials has undone the reason they are encrypted. It stays
// an environment variable or a file the operator controls — docs/ROADMAP.md
// Part 9.
const SecretsKeyVar = "NEXUSCORE_SECRETS_KEY"

// ApplyFile reads a settings file and exports every NEXUSCORE_* it names that
// is **not already set** in the environment. It reports how many it set.
//
// # Why the environment wins
//
// Every check harness, every MANUAL_TESTS section and every existing deployment
// configures Core with environment variables. If the file won, a settings file
// left in the working directory would silently override the command line of a
// test run — and scenario-test.sh unsets NEXUSCORE_* precisely so it is
// hermetic. Setting only what is unset makes that ordering true by
// construction, and it is why this is fifteen lines instead of a second
// configuration path threaded through Load.
//
// A missing file is not an error: it is the ordinary case for a Core configured
// the way every existing one is.
func ApplyFile(path string) (int, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("config: reading %s: %w", path, err)
	}
	settings, err := parseSettings(raw)
	if err != nil {
		return 0, fmt.Errorf("config: %s: %w", path, err)
	}
	n := 0
	for _, k := range sortedKeys(settings) {
		if _, set := os.LookupEnv(k); set {
			continue
		}
		if err := os.Setenv(k, settings[k]); err != nil {
			return n, fmt.Errorf("config: %s: setting %s: %w", path, k, err)
		}
		n++
	}
	return n, nil
}

// parseSettings decodes the file and refuses anything that is not a
// NEXUSCORE_ setting, so a typo lands as an error rather than as a key nothing
// ever reads.
func parseSettings(raw []byte) (map[string]string, error) {
	var settings map[string]string
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil, fmt.Errorf("not a JSON object of string values: %w", err)
	}
	for k := range settings {
		if !strings.HasPrefix(k, "NEXUSCORE_") {
			return nil, fmt.Errorf("%q is not a NEXUSCORE_ setting", k)
		}
		if k == SecretsKeyVar {
			return nil, fmt.Errorf("%s may not be stored here; keep it in the environment", SecretsKeyVar)
		}
	}
	return settings, nil
}

// WriteFile replaces the settings file with these settings.
//
// Written to a temporary file in the same directory and renamed over the
// target, so a Core reading it during the write sees the old file or the new
// one and never a half-written one — the same reason the secrets backend does
// it. Rename is atomic within a directory on every platform this runs on.
func WriteFile(path string, settings map[string]string) error {
	if _, err := parseSettings(mustJSON(settings)); err != nil {
		return err
	}
	body, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("config: encoding settings: %w", err)
	}
	body = append(body, '\n')

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".nexuscore-config-*")
	if err != nil {
		return fmt.Errorf("config: writing %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once the rename below succeeds
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return fmt.Errorf("config: writing %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("config: writing %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("config: replacing %s: %w", path, err)
	}
	return nil
}

// ReadFile returns what is stored, or an empty map if there is no file yet.
func ReadFile(path string) (map[string]string, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("config: reading %s: %w", path, err)
	}
	return parseSettings(raw)
}

// FilePath is where the settings file lives: NEXUSCORE_CONFIG_FILE, or
// DefaultFileName beside the binary.
//
// Beside the binary and not in the working directory, because the whole point
// of one executable is that you can run it from anywhere and it finds its own
// configuration. A Core started from a different cwd would otherwise come up
// with none and look freshly installed.
func FilePath() string {
	if p := strings.TrimSpace(os.Getenv("NEXUSCORE_CONFIG_FILE")); p != "" {
		return p
	}
	exe, err := os.Executable()
	if err != nil {
		return DefaultFileName
	}
	return filepath.Join(filepath.Dir(exe), DefaultFileName)
}

// EnvOverrides reports which of these settings the environment is currently
// overriding, so a settings page can say "saved, but the environment wins for
// these" rather than appearing to have had no effect.
func EnvOverrides(settings map[string]string) []string {
	var out []string
	for _, k := range sortedKeys(settings) {
		if _, set := os.LookupEnv(k); set {
			out = append(out, k)
		}
	}
	return out
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}
