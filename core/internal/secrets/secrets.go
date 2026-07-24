// Package secrets provides a small, backend-agnostic interface for storing
// the credentials NexusCore modules need at runtime — Discord/Telegram bot
// tokens, AI API keys, webhook secrets, DB credentials — so they never sit
// in a plain config file that might get synced (see the Sync Manager
// design in docs/NexusCore_Consolidated_Architecture.md §7) to a device
// that shouldn't have them.
//
// Two backends are provided:
//
//   - KeyringStore wraps the OS-native credential store: Windows Credential
//     Manager, macOS Keychain, or the Secret Service D-Bus interface on
//     Linux (typically backed by GNOME Keyring). This is the default and
//     preferred backend on any machine with a desktop session — i.e. the
//     Windows Core case this package was built for first.
//
//   - FileStore is an AES-256-GCM encrypted file, for headless Linux
//     servers/VPS with no Secret Service provider running (no desktop
//     session, no D-Bus session bus — the "server" role node from §6 of
//     the consolidated architecture doc is the real-world case this
//     covers). It needs an explicit 32-byte key supplied out of band; see
//     EnvSecretsKey below. This package deliberately does not derive a
//     key from a passphrase — a KDF over low-entropy input is a false
//     sense of security, not a fix for it.
//
// New picks a backend automatically by actually testing it, not just
// constructing it: it round-trips a throwaway value through the OS
// keyring, and only falls back to FileStore if that real probe fails.
// That is what surfaces "no keyring on this machine" at startup instead
// of at the first real credential read.
package secrets

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrNotFound is returned by Get when the key has no stored value. All
// backends normalize their own "not found" errors to this one, so callers
// can use errors.Is(err, secrets.ErrNotFound) regardless of which backend
// is active.
var ErrNotFound = errors.New("secrets: key not found")

// EnvSecretsKey is the environment variable FileStore reads its
// encryption key from when the OS keyring isn't available. Generate one
// with:
//
//	openssl rand -base64 32
const EnvSecretsKey = "NEXUSCORE_SECRETS_KEY"

// serviceName namespaces every key this package writes to the OS keyring,
// so NexusCore's entries don't collide with any other application's.
const serviceName = "nexuscore"

// Store is the interface the rest of NexusCore uses to read and write
// secrets. Callers should namespace keys as "<module_id>.<credential>" —
// e.g. "discord.bot_token", "telegram.bot_token", "ai.api_key",
// "postgres.dsn" — matching the module_id values used elsewhere (Sync
// Manager, Module Manager). This package doesn't enforce the convention,
// but the rest of the codebase should follow it so keys don't collide
// across modules.
type Store interface {
	// Get returns the stored value for key, or ErrNotFound if it isn't set.
	Get(ctx context.Context, key string) (string, error)
	// Set stores value under key, overwriting any existing value.
	Set(ctx context.Context, key, value string) error
	// Delete removes key. Deleting a key that doesn't exist is not an error.
	Delete(ctx context.Context, key string) error
	// List returns the names of every stored key, sorted, for the admin
	// API (GET /api/v1/secrets). It returns key *names* only and never a
	// stored value under any circumstance — so it's safe to expose over
	// HTTP in a way Get deliberately isn't.
	List(ctx context.Context) ([]string, error)
}

// Config controls backend selection for New.
type Config struct {
	// ForceFile skips the OS-keyring probe and goes straight to FileStore.
	// Set this explicitly for headless servers/CI rather than relying on
	// probe-then-fallback, so a temporarily-flaky keyring probe can never
	// silently switch a real server onto the wrong backend.
	ForceFile bool

	// FilePath is where FileStore reads/writes its encrypted file when
	// active. Defaults to "<os.UserConfigDir()>/nexuscore/secrets.enc" if
	// left empty. Normally set this from the same config source as
	// everything else — see core/internal/config.
	FilePath string
}

// New selects a backend and returns a ready-to-use Store.
//
// Selection order:
//  1. If cfg.ForceFile is set, use FileStore (requires EnvSecretsKey).
//  2. Otherwise, probe the OS keyring with a real write/read/delete
//     round-trip. If it succeeds, use KeyringStore.
//  3. If the probe fails and EnvSecretsKey is set, fall back to FileStore.
//  4. If neither works, return an error. Callers that can run without
//     secrets (the base Core, with only echomodule registered) should
//     fall back to Unavailable(err) rather than treat this as fatal —
//     see main.go. Callers that require a real credential should not.
func New(ctx context.Context, cfg Config) (Store, error) {
	if cfg.ForceFile {
		return newFileStoreFromEnv(cfg.FilePath)
	}

	// Probe with a stateless throwaway (no name index) so the probe key's
	// Set/Delete never touch the on-disk name index. Only once the probe
	// succeeds do we hand back a KeyringStore wired to the index, so real
	// Set/Delete calls maintain the names List reads back.
	if err := probe(ctx, &KeyringStore{}); err == nil {
		return &KeyringStore{index: newNameIndex(indexPath(cfg.FilePath))}, nil
	} else if os.Getenv(EnvSecretsKey) == "" {
		return nil, fmt.Errorf(
			"secrets: OS keyring unavailable (%w) and %s is not set — "+
				"on a headless server, generate a key with `openssl rand -base64 32` "+
				"and set %s, or pass Config{ForceFile: true} explicitly",
			err, EnvSecretsKey, EnvSecretsKey,
		)
	}

	return newFileStoreFromEnv(cfg.FilePath)
}

// probe verifies a Store backend actually works by round-tripping a
// throwaway value, rather than trusting that "no error constructing it"
// means "actually usable."
func probe(ctx context.Context, s Store) error {
	const probeKey = "__nexuscore_probe__"
	if err := s.Set(ctx, probeKey, "ok"); err != nil {
		return fmt.Errorf("probe write failed: %w", err)
	}
	defer s.Delete(ctx, probeKey) //nolint:errcheck // best-effort cleanup of a throwaway key
	v, err := s.Get(ctx, probeKey)
	if err != nil {
		return fmt.Errorf("probe read failed: %w", err)
	}
	if v != "ok" {
		return fmt.Errorf("probe read back %q, expected \"ok\"", v)
	}
	return nil
}

// unavailableStore is returned by Unavailable — every call fails with the
// same explanatory error, so a module that actually tries to read a
// credential gets a clear message instead of a nil-pointer panic, while a
// module that never touches Deps.Secrets (echomodule, and anything else
// with no credentials of its own) is completely unaffected by secrets
// being unconfigured.
type unavailableStore struct{ err error }

// Unavailable returns a Store where every call fails with err. Use this
// as the fallback when New fails and the caller wants to keep running
// anyway — see main.go, which logs a warning and keeps the base Core up
// even with no working secrets backend, since echomodule doesn't need
// one and a fresh checkout shouldn't be blocked on keyring setup just to
// prove the core loop works.
func Unavailable(err error) Store { return unavailableStore{err: err} }

func (u unavailableStore) Get(context.Context, string) (string, error) { return "", u.err }
func (u unavailableStore) Set(context.Context, string, string) error   { return u.err }
func (u unavailableStore) Delete(context.Context, string) error        { return u.err }
func (u unavailableStore) List(context.Context) ([]string, error)      { return nil, u.err }

// BackendName reports which concrete backend a Store is, for the admin
// config route (GET /api/v1/config -> "secrets_backend"). It returns
// "keyring", "file", or "unavailable" — matching the three outcomes of
// New/Unavailable — and "unknown" for anything else (which shouldn't
// happen for a Store this package produced).
func BackendName(s Store) string {
	switch s.(type) {
	case *KeyringStore:
		return "keyring"
	case *FileStore:
		return "file"
	case unavailableStore:
		return "unavailable"
	default:
		return "unknown"
	}
}

// indexPath returns where the keyring name index lives. It mirrors
// FileStore's own path logic so both backends keep their state in the
// same place: next to filePath when one is configured, otherwise under
// "<os.UserConfigDir()>/nexuscore/".
func indexPath(filePath string) string {
	if filePath != "" {
		return filepath.Join(filepath.Dir(filePath), "secrets.index.json")
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "nexuscore", "secrets.index.json")
}
