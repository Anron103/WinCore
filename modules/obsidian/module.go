package obsidian

import (
	modulev1 "nexuscore/proto/gen/go/modulev1"
	"nexuscore/proto/modulekit/folderkit"
)

// defaultModuleID is the id this binary assumes when Core did not name one:
// the historical compile-time constant, kept so a deployment that predates
// NEXUSCORE_MODULE_ID, or a hand-started process, behaves exactly as before.
const defaultModuleID = "obsidian"

// spec is the whole of this module.
//
// It used to be 533 lines beside modules/notepadpp's 534, differing by 203 diff
// lines that were almost entirely noun swaps — note for file, vault for watched
// folder, v for f. folderkit had already absorbed the payload shapes, the path
// rules, the atomic write and the self-write guard; the watcher and the server
// lifecycle were what was left behind, and they are there now too. What is
// genuinely this module's is below.
//
// The topic verb in particular stays here rather than becoming one shared name:
// "note_changed" is what rules are written against, and folding it together
// with "file_changed" would mean one module adopting the other's vocabulary for
// no gain.
var spec = folderkit.Spec{
	DefaultID:   defaultModuleID,
	Nouns:       folderkit.Nouns{Item: "note", Place: "vault"},
	PathSetting: "vault_path",
	ChangedVerb: "note_changed",

	// The leading dot is load-bearing: hidden entries are not watched, so the
	// scratch file an atomic write goes through never produces an event of its
	// own.
	TempPrefix: ".nexuscore-obsidian-",
	TempSuffix: ".tmp",
}

func newServer(coreAddr string) modulev1.ModuleServiceServer {
	return folderkit.NewServer(coreAddr, spec)
}
