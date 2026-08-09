package modulekit

import "testing"

// The variable names this package builds are the other half of a contract
// core/internal/config writes: an operator who spawned an instance with
// NEXUSCORE_MODULE_NOTES_A_COMMAND expects NEXUSCORE_NOTES_A_FOLDER_PATH to
// configure that same instance. If these two derivations ever disagree, every
// setting on a renamed instance silently reverts to the template's.
func TestSettingNameMatchesCoresDerivation(t *testing.T) {
	for _, tc := range []struct{ id, setting, want string }{
		{"notepadpp", "folder_path", "NEXUSCORE_NOTEPADPP_FOLDER_PATH"},
		{"notes-a", "folder_path", "NEXUSCORE_NOTES_A_FOLDER_PATH"},
		{"obsidian", "vault_path", "NEXUSCORE_OBSIDIAN_VAULT_PATH"},
		{"tg-alerts", "bot_token", "NEXUSCORE_TG_ALERTS_BOT_TOKEN"},
		{"ai", "base_url", "NEXUSCORE_AI_BASE_URL"},
	} {
		if got := SettingName(tc.id, tc.setting); got != tc.want {
			t.Errorf("SettingName(%q, %q) = %q, want %q", tc.id, tc.setting, got, tc.want)
		}
	}
}

// The defect this package exists to fix: a second instance must read its own
// setting, and must not silently inherit the template's.
func TestSettingPrefersThisInstance(t *testing.T) {
	t.Setenv("NEXUSCORE_NOTEPADPP_FOLDER_PATH", "/template")
	t.Setenv("NEXUSCORE_NOTES_B_FOLDER_PATH", "/instance-b")

	if got, from := Setting("notes-b", "notepadpp", "folder_path"); got != "/instance-b" {
		t.Errorf("instance read %q from %s, want /instance-b — two instances would share one folder",
			got, from)
	}
	// And the instance that has no setting of its own falls back, so every
	// deployment written before this existed keeps working.
	if got, from := Setting("notes-a", "notepadpp", "folder_path"); got != "/template" {
		t.Errorf("fallback read %q from %s, want /template", got, from)
	}
	// A module running under its own name is the same string twice; it must not
	// depend on which branch answered.
	if got, _ := Setting("notepadpp", "notepadpp", "folder_path"); got != "/template" {
		t.Errorf("the unrenamed case read %q, want /template", got)
	}
}

// Nothing set: the name reported is the per-instance one, because that is what
// the operator should set. Reporting the template's name is how somebody sets a
// variable, sees no change, and concludes the module is broken.
func TestSettingNamesThePerInstanceVariableWhenUnset(t *testing.T) {
	// "Unset" has to be *made* true, not assumed. This call consults two
	// variables, and the fallback — NEXUSCORE_NOTEPADPP_FOLDER_PATH — is one an
	// operator exports for real: MANUAL_TESTS.md §9.2 sets it, and a developer
	// who runs §9 and then ./autotest.sh in the same window had this test read
	// their own folder and report it as "nothing". The failure was in the test,
	// which is the worst place for it: the message accuses the code.
	//
	// t.Setenv restores both on cleanup, and SettingName is used rather than
	// the literals so the two cannot drift from what Setting actually looks up.
	t.Setenv(SettingName("notes-c", "folder_path"), "")
	t.Setenv(SettingName("notepadpp", "folder_path"), "")

	got, from := Setting("notes-c", "notepadpp", "folder_path")
	if got != "" {
		t.Fatalf("got %q from nothing", got)
	}
	if from != "NEXUSCORE_NOTES_C_FOLDER_PATH" {
		t.Errorf("an error would name %s, which the operator has no reason to set", from)
	}
}

func TestModuleIDFallsBackToTheHistoricalName(t *testing.T) {
	t.Setenv(EnvModuleID, "")
	if got := ModuleID("telegram"); got != "telegram" {
		t.Errorf("ModuleID with nothing set = %q, want telegram", got)
	}
	t.Setenv(EnvModuleID, "  tg-alerts  ")
	if got := ModuleID("telegram"); got != "tg-alerts" {
		t.Errorf("ModuleID = %q, want tg-alerts (trimmed)", got)
	}
}
