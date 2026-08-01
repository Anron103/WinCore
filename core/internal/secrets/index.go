package secrets

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"sync"
)

// nameIndex is a persisted, names-only record of which keys a backend
// holds, for a backend that can't enumerate its own contents. The OS
// keyring (zalando/go-keyring) exposes only Get/Set/Delete/DeleteAll —
// there is no call that lists the keys stored under a service — so
// KeyringStore keeps this side-index of key *names* (never values) so
// Store.List has something to return.
//
// FileStore deliberately does not use this: its encrypted file already
// holds the authoritative set of key names, so listing from that is both
// simpler and immune to the index drifting out of sync with the real
// contents. The index exists only where the backend gives us no other
// way to know what's stored.
//
// The on-disk format is a plain JSON array of names, sorted — the same
// shape GET /api/v1/secrets returns, and trivially inspectable without
// leaking anything, since it holds names only.
//
// Note this can only see keys written through KeyringStore.Set: secrets
// placed in the OS keyring out of band won't appear, because there's no
// enumeration to back-fill from. That's an inherent cost of the keyring
// backend having no list operation, not a bug in the index.
type nameIndex struct {
	mu   sync.Mutex
	path string
}

func newNameIndex(path string) *nameIndex { return &nameIndex{path: path} }

func (n *nameIndex) load() (map[string]struct{}, error) {
	data, err := os.ReadFile(n.path)
	if os.IsNotExist(err) {
		return map[string]struct{}{}, nil
	} else if err != nil {
		return nil, err
	}
	set := map[string]struct{}{}
	if len(data) == 0 {
		return set, nil
	}
	var names []string
	if err := json.Unmarshal(data, &names); err != nil {
		return nil, fmt.Errorf("secrets: corrupt name index %s: %w", n.path, err)
	}
	for _, k := range names {
		set[k] = struct{}{}
	}
	return set, nil
}

func (n *nameIndex) save(set map[string]struct{}) error {
	names := make([]string, 0, len(set))
	for k := range set {
		names = append(names, k)
	}
	sort.Strings(names)
	data, err := json.MarshalIndent(names, "", "  ")
	if err != nil {
		return err
	}
	// Atomic for the same reason FileStore.save is: a truncated index is not a
	// lost credential, but it is a Store.List that under-reports what the
	// keyring holds, and the index cannot be rebuilt — the OS keyring has no
	// enumeration to back-fill from. See writeFileAtomic.
	return writeFileAtomic(n.path, data)
}

// add records key in the index. It's a no-op if key is already present.
func (n *nameIndex) add(key string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	set, err := n.load()
	if err != nil {
		return err
	}
	if _, ok := set[key]; ok {
		return nil
	}
	set[key] = struct{}{}
	return n.save(set)
}

// remove drops key from the index. It's a no-op if key isn't present,
// mirroring Store.Delete's "deleting a missing key isn't an error."
func (n *nameIndex) remove(key string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	set, err := n.load()
	if err != nil {
		return err
	}
	if _, ok := set[key]; !ok {
		return nil
	}
	delete(set, key)
	return n.save(set)
}

// list returns the recorded key names, sorted.
func (n *nameIndex) list() ([]string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	set, err := n.load()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(set))
	for k := range set {
		names = append(names, k)
	}
	sort.Strings(names)
	return names, nil
}
