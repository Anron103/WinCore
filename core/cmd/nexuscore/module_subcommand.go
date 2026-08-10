package main

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"nexuscore/modules/ai"
	"nexuscore/modules/discord"
	"nexuscore/modules/notepadpp"
	"nexuscore/modules/obsidian"
	"nexuscore/modules/ping"
	"nexuscore/modules/telegram"
)

// bundledModules is every module this binary can run as `nexuscore module <id>`.
//
// # Why one binary and still one process per module
//
// Core imports the module packages so there is a single executable to ship, and
// then spawns itself to run one. The process boundary is unchanged, and that is
// the point: the Windows job object that reaps a module with Core (KB-7) and the
// folder-claim marker that stops two watchers on one folder (KB-9) both assume a
// process per module, and MANUAL_TESTS §3 is the check that they hold.
//
// The direction of the dependency is Core → module, never the reverse. A module
// still imports only nexuscore/proto, so nothing here weakens the boundary that
// keeps a module out of core/internal.
var bundledModules = map[string]func(){
	"ai":        ai.Serve,
	"discord":   discord.Serve,
	"notepadpp": notepadpp.Serve,
	"obsidian":  obsidian.Serve,
	"ping":      ping.Serve,
	"telegram":  telegram.Serve,
}

// runBundledModule handles `nexuscore module <id>` and reports whether it did.
//
// It runs before configuration is loaded, because a module reads none of Core's
// configuration: modulekit.Serve takes the two addresses Core passes at spawn
// and nothing else. Loading Core's config first would make a module refuse to
// start over a database URL it never opens.
func runBundledModule(args []string) bool {
	if len(args) < 2 || args[0] != "module" {
		return false
	}
	id := args[1]
	serve, ok := bundledModules[id]
	if !ok {
		fmt.Fprintf(os.Stderr, "nexuscore: no module %q in this binary (have: %s)\n", id, bundledModuleList())
		os.Exit(2)
	}
	serve() // blocks until the process ends
	return true
}

// bundledModuleList names them for an error message, sorted so the message does
// not change between runs over a map.
func bundledModuleList() string {
	names := make([]string, 0, len(bundledModules))
	for name := range bundledModules {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// selfCommand is the command line that runs this binary as module id.
//
// os.Executable is resolved once per spawn rather than remembered, because a
// Core that was replaced on disk while running should spawn the module it is
// itself made of — and because the error, if the path cannot be found, belongs
// to the module that needed it rather than to startup.
func selfCommand(id string) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("module %q: cannot find this binary to run it as a module: %w", id, err)
	}
	return []string{exe, "module", id}, nil
}
