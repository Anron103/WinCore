package notepadpp

import (
	modulev1 "nexuscore/proto/gen/go/modulev1"
	"nexuscore/proto/modulekit/folderkit"
)

// defaultModuleID is the id this binary assumes when Core did not name one:
// the historical compile-time constant, kept so a deployment that predates
// NEXUSCORE_MODULE_ID, or a hand-started process, behaves exactly as before.
const defaultModuleID = "notepadpp"

// spec is the whole of this module — see modules/obsidian/module.go for why
// there is so little of it, and why the topic verb is still here.
var spec = folderkit.Spec{
	DefaultID:   defaultModuleID,
	Nouns:       folderkit.Nouns{Item: "file", Place: "watched folder"},
	PathSetting: "folder_path",
	ChangedVerb: "file_changed",

	// The leading dot is load-bearing: hidden entries are not watched, so the
	// scratch file an atomic write goes through never produces an event of its
	// own.
	TempPrefix: ".nexuscore-notepadpp-",
	TempSuffix: ".tmp",
}

func newServer(coreAddr string) modulev1.ModuleServiceServer {
	return folderkit.NewServer(coreAddr, spec)
}
