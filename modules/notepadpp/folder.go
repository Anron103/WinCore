package notepadpp

import (
	"fmt"

	"nexuscore/proto/modulekit"
	"nexuscore/proto/modulekit/folderkit"
)

// settingFolderPath names where the watched folder is configured. It is
// non-secret configuration, so it arrives over the environment at spawn time
// rather than over gRPC — the convention proto/module.proto states — and
// modulekit turns it into NEXUSCORE_<THIS INSTANCE>_FOLDER_PATH, which does not
// collide with Core's own NEXUSCORE_MODULE_<NAME>_COMMAND/_ADDR.
const settingFolderPath = "folder_path"

// settingAnnounceExisting asks this instance to publish a census of what is
// already in the folder at Start: NEXUSCORE_<THIS INSTANCE>_ANNOUNCE_EXISTING.
const settingAnnounceExisting = "announce_existing"

// envFolderPath is the historical name, kept as the fallback so a deployment
// written before instances had their own settings keeps working unchanged. For
// a module running under its own name the two are the same string.
const envFolderPath = "NEXUSCORE_NOTEPADPP_FOLDER_PATH"

// nouns is how this module names what it holds, so folderkit's errors read the
// way a Notepad++ user thinks. It is the entire difference between this module
// and modules/obsidian's filesystem half.
var nouns = folderkit.Nouns{Item: "file", Place: "watched folder"}

// tempPrefix and tempSuffix name the scratch file an atomic write goes through.
// The leading dot is load-bearing: hidden entries are not watched, so the temp
// file never produces an event of its own.
const (
	tempPrefix = ".nexuscore-notepadpp-"
	tempSuffix = ".tmp"
)

// openFolder reads the configured folder path and checks it is usable, so a
// misconfiguration is a clear Start failure rather than a module that comes up
// watching nothing.
//
// Per *instance*, not per binary. Two instances of this template
// (NEXUSCORE_MODULES=notes-a,notes-b) each read their own
// NEXUSCORE_<ID>_FOLDER_PATH, falling back to the historical
// NEXUSCORE_NOTEPADPP_FOLDER_PATH. Before this they both read one constant and
// watched **the same folder**, so every save was published twice and each
// instance saw the other's writes as external edits. KB-45 made identity
// configuration; this is the settings half of the same rule.
func openFolder(getenv func(string) string) (*folderkit.Dir, error) {
	raw, from := modulekit.SettingFrom(getenv, moduleID, defaultModuleID, settingFolderPath)
	d, err := folderkit.Open(raw, from, nouns)
	if err != nil {
		return nil, fmt.Errorf("notepadpp: %w", err)
	}
	return d, nil
}
