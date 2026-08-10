package notepadpp

import (
	"strings"
	"testing"
)

// The path rules, the payload shapes, the op vocabulary, the atomic write and
// the self-write guard are tested in proto/modulekit/folderkit — that is where
// they live now (KB-20), and testing them again here is the duplication this
// module just stopped carrying.
//
// What is left is what is genuinely this module's: the topic names. They are
// its public contract, different from modules/obsidian's on purpose, and nothing in
// the shared package can check them.

// Every topic must stay inside this module's own namespace, or Core's scope
// check rejects the publish outright (proto/module.proto, Event.topic).
func TestTopicsAreScopedToThisModule(t *testing.T) {
	for _, topic := range []string{topicChanged, topicWriteRequest, topicReadRequest, topicReadResult} {
		if !strings.HasPrefix(topic, "module."+moduleID+".") {
			t.Errorf("topic %q is outside the module.%s. namespace Core enforces", topic, moduleID)
		}
	}
	// Spelled out, because these strings are the module's public contract: a
	// consumer subscribes to them by hand, and scenario-test.sh's transfer rules
	// name them literally.
	for _, tc := range []struct{ got, want string }{
		{topicChanged, "module.notepadpp.file_changed"},
		{topicWriteRequest, "module.notepadpp.write_request"},
		{topicReadRequest, "module.notepadpp.read_request"},
		{topicReadResult, "module.notepadpp.read_result"},
	} {
		if tc.got != tc.want {
			t.Errorf("topic = %q, want %q", tc.got, tc.want)
		}
	}
}
