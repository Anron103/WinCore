package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const defaultFileName = "secrets.enc"

// pathConversionHint names the one cause of an invalid key that is not the
// operator's mistake, so the error says what to do instead of only what is
// wrong.
//
// Git Bash rewrites an environment value that looks like a POSIX path into a
// Windows one before a native binary sees it, and base64 whose first character
// is "/" looks exactly like one — `openssl rand -base64 32`, which is what
// every document here tells you to run, produces such a key about one time in
// sixty-four. What arrives is `C:/Program Files/Git/<the rest of the key>`, and
// the original is not recoverable from it: the only fix is at the shell, before
// the value is passed.
//
// Detected on the value rather than by GOOS because the conversion happens in
// the shell — a key mangled on a Windows host and copied into a Linux
// deployment's settings arrives with the same shape and the same cause.
func pathConversionHint(raw string) string {
	if len(raw) < 2 || (raw[1] != ':' && !strings.HasPrefix(raw, `\\`)) {
		return ""
	}
	return fmt.Sprintf(" — this value is a Windows path, so a shell rewrote it: "+
		"Git Bash converts an environment value beginning with \"/\", which base64 keys "+
		"sometimes do. Re-export it with MSYS2_ENV_CONV_EXCL=%s set, or generate another key",
		EnvSecretsKey)
}

// FileStore is an AES-256-GCM encrypted JSON file. It's the fallback for
// machines with no OS keyring available — a headless Linux VPS with no
// Secret Service/D-Bus session is the main real-world case (see the
// "server+aggregate" node role in the docs/ARCHITECTURE.md §6).
//
// Each value is encrypted with its own random nonce, so writing one key
// never requires re-encrypting the others. The file itself is plain JSON
// with base64-encoded ciphertext values — readable structure, unreadable
// contents.
type FileStore struct {
	mu   sync.Mutex
	path string
	key  [32]byte
}

func newFileStoreFromEnv(path string) (*FileStore, error) {
	raw := os.Getenv(EnvSecretsKey)
	if raw == "" {
		return nil, fmt.Errorf("secrets: %s is not set", EnvSecretsKey)
	}
	keyBytes, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("secrets: %s is not valid base64: %w%s", EnvSecretsKey, err, pathConversionHint(raw))
	}
	if len(keyBytes) != 32 {
		return nil, fmt.Errorf(
			"secrets: %s must decode to exactly 32 bytes, got %d (generate one with: openssl rand -base64 32)",
			EnvSecretsKey, len(keyBytes),
		)
	}
	if path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			dir = "."
		}
		path = filepath.Join(dir, "nexuscore", defaultFileName)
	}
	fs := &FileStore{path: path}
	copy(fs.key[:], keyBytes)
	return fs, nil
}

// encryptedFile is the on-disk JSON shape. Values maps key -> base64(nonce
// || ciphertext || auth tag).
type encryptedFile struct {
	Values map[string]string `json:"values"`
}

func (f *FileStore) load() (encryptedFile, error) {
	ef := encryptedFile{Values: map[string]string{}}
	data, err := os.ReadFile(f.path)
	if os.IsNotExist(err) {
		return ef, nil
	} else if err != nil {
		return ef, err
	}
	if len(data) == 0 {
		return ef, nil
	}
	if err := json.Unmarshal(data, &ef); err != nil {
		return ef, fmt.Errorf("secrets: corrupt secrets file %s: %w", f.path, err)
	}
	if ef.Values == nil {
		ef.Values = map[string]string{}
	}
	return ef, nil
}

// save replaces the encrypted file. It goes through writeFileAtomic rather
// than os.WriteFile because every credential lives in this one file: a
// truncating write that is interrupted loses all of them, not just the one
// being written. See writeFileAtomic for the reasoning.
func (f *FileStore) save(ef encryptedFile) error {
	data, err := json.MarshalIndent(ef, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(f.path, data)
}

func (f *FileStore) cipher() (cipher.AEAD, error) {
	block, err := aes.NewCipher(f.key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (f *FileStore) Get(_ context.Context, key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	ef, err := f.load()
	if err != nil {
		return "", err
	}
	stored, ok := ef.Values[key]
	if !ok {
		return "", ErrNotFound
	}
	raw, err := base64.StdEncoding.DecodeString(stored)
	if err != nil {
		return "", fmt.Errorf("secrets: corrupt entry for %q: %w", key, err)
	}
	gcm, err := f.cipher()
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", fmt.Errorf("secrets: corrupt entry for %q: too short", key)
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("secrets: decrypt failed for %q (wrong %s?): %w", key, EnvSecretsKey, err)
	}
	return string(plaintext), nil
}

func (f *FileStore) Set(_ context.Context, key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	gcm, err := f.cipher()
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	ciphertext := gcm.Seal(nonce, nonce, []byte(value), nil)

	ef, err := f.load()
	if err != nil {
		return err
	}
	ef.Values[key] = base64.StdEncoding.EncodeToString(ciphertext)
	return f.save(ef)
}

func (f *FileStore) Delete(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	ef, err := f.load()
	if err != nil {
		return err
	}
	delete(ef.Values, key)
	return f.save(ef)
}

// List returns the stored key names, sorted. It reads them straight from
// the encrypted file's own key set — the authoritative record of what
// this store holds — so it needs no separate side-index (unlike
// KeyringStore) and can never drift from the real contents. Only key
// names are touched here; no value is decrypted or returned.
func (f *FileStore) List(_ context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	ef, err := f.load()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(ef.Values))
	for k := range ef.Values {
		names = append(names, k)
	}
	sort.Strings(names)
	return names, nil
}
