package obsidian

import (
	"fmt"

	"nexuscore/proto/modulekit"
	"nexuscore/proto/modulekit/folderkit"
)

// settingVaultPath names where the vault is configured. It is
// non-secret configuration, so it arrives over the environment at spawn time
// rather than over gRPC — the convention proto/module.proto states — and
// modulekit turns it into NEXUSCORE_<THIS INSTANCE>_VAULT_PATH, which does not
// collide with Core's own NEXUSCORE_MODULE_<NAME>_COMMAND/_ADDR.
const settingVaultPath = "vault_path"

// settingAnnounceExisting asks this instance to publish a census of what is
// already in the folder at Start: NEXUSCORE_<THIS INSTANCE>_ANNOUNCE_EXISTING.
const settingAnnounceExisting = "announce_existing"

// envVaultPath is the historical name, kept as the fallback so a deployment
// written before instances had their own settings keeps working unchanged. For
// a module running under its own name the two are the same string.
const envVaultPath = "NEXUSCORE_OBSIDIAN_VAULT_PATH"

// nouns is how this module names what it holds, so folderkit's errors read the
// way a Obsidian user thinks. It is the entire difference between this module
// and modules/obsidian's filesystem half.
var nouns = folderkit.Nouns{Item: "note", Place: "vault"}

// tempPrefix and tempSuffix name the scratch file an atomic write goes through.
// The leading dot is load-bearing: hidden entries are not watched, so the temp
// file never produces an event of its own.
const (
	tempPrefix = ".nexuscore-obsidian-"
	tempSuffix = ".tmp"
)

// openVault reads the configured vault path and checks it is usable, so a
// misconfiguration is a clear Start failure rather than a module that comes up
// watching nothing.
//
// Per *instance*, not per binary. Two instances of this template
// (NEXUSCORE_MODULES=notes-a,notes-b) each read their own
// NEXUSCORE_<ID>_VAULT_PATH, falling back to the historical
// NEXUSCORE_OBSIDIAN_VAULT_PATH. Before this they both read one constant and
// watched **the same folder**, so every save was published twice and each
// instance saw the other's writes as external edits. KB-45 made identity
// configuration; this is the settings half of the same rule.
func openVault(getenv func(string) string) (*folderkit.Dir, error) {
	raw, from := modulekit.SettingFrom(getenv, moduleID, defaultModuleID, settingVaultPath)
	d, err := folderkit.Open(raw, from, nouns)
	if err != nil {
		return nil, fmt.Errorf("obsidian: %w", err)
	}
	return d, nil
}
