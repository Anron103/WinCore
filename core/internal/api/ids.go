package api

import (
	"crypto/rand"
	"encoding/hex"
)

// newEventID returns a random 16-byte hex-encoded id. This is
// deliberately not a UUID library dependency — the Core's
// zero-external-dependency build (see core/go.mod) is worth keeping for
// as long as nothing actually needs more than "unique enough, cheap to
// generate."
func newEventID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand.Read failing means the OS RNG is broken —
		// extremely rare, and there's nothing sensible to do except make
		// it obvious rather than silently handing out a predictable id.
		panic("api: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b)
}
