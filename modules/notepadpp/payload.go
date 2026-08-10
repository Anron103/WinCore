package notepadpp

import "nexuscore/proto/modulekit/folderkit"

// The four topics this module owns. All sit in the "module.<module_id>."
// namespace the contract requires (Core rejects anything else on publish — see
// proto/module.proto, Event.topic).
//
// The topic *names* stay here and not in folderkit, deliberately: "file_changed"
// and the Obsidian module's own verb are different strings that different rules
// are written against, and folding them into the shared package would mean one
// module choosing the other's vocabulary. The payload *shapes* are shared,
// because those genuinely are one contract — see folderkit.ReadResult on why
// read_result and write_request must keep agreeing.
var (
	// topicChanged carries one change inside the watched folder, published by this
	// module. Payload is a JSON folderkit.Changed.
	topicChanged = "module." + moduleID + ".file_changed"

	// topicWriteRequest is the request to write one file into the watched folder.
	// This module subscribes to it; anything on the bus may publish it. Payload
	// is a JSON folderkit.WriteRequest.
	topicWriteRequest = "module." + moduleID + ".write_request"

	// topicReadRequest asks for the contents of one file. This module
	// subscribes to it; anything on the bus may publish it. Payload is a JSON
	// folderkit.ReadRequest.
	//
	// It exists because file_changed announces that something changed and cannot
	// say what is in it — a size and a hash, deliberately, so that saving a large
	// file does not put its bytes on the bus and into the event store for
	// every subscriber. Something that wants the contents has to ask, and this is
	// the asking. docs/SCENARIO_SPEC.md §5.
	topicReadRequest = "module." + moduleID + ".read_request"

	// topicReadResult answers one read_request. Payload is a JSON
	// folderkit.ReadResult.
	topicReadResult = "module." + moduleID + ".read_result"
)

// The payload shapes, the op vocabulary, the path rules, the atomic write and
// the self-write guard all live in folderkit now: they were byte-identical in
// this module and in modules/obsidian, and every fix to them had to be made twice.
// docs/KNOWN_BUGS.md KB-20.
type (
	changed      = folderkit.Changed
	writeRequest = folderkit.WriteRequest
	readResult   = folderkit.ReadResult
)

const (
	opCreated  = folderkit.OpCreated
	opModified = folderkit.OpModified
	opDeleted  = folderkit.OpDeleted
	opRenamed  = folderkit.OpRenamed
	opExisting = folderkit.OpExisting
)

var mergeOp = folderkit.MergeOp
