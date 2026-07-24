package secrets

import (
	"context"
	"errors"
	"fmt"

	"github.com/zalando/go-keyring"
)

// KeyringStore stores secrets in the OS-native credential store: Windows
// Credential Manager, macOS Keychain, or Linux Secret Service (D-Bus,
// typically GNOME Keyring). The keyring values themselves are handled
// internally by the underlying zalando/go-keyring library, selected
// per-OS at compile time, so this type needs no build tags of its own.
//
// The one piece of state it does carry is index: a names-only side-index
// (see index.go). go-keyring exposes Get/Set/Delete but nothing that
// lists the keys under a service, so KeyringStore records key names as
// they're written in order to answer List. index is nil for the throwaway
// KeyringStore used to probe the keyring in New — a probe must not leave a
// name behind — and non-nil for the store New actually returns.
type KeyringStore struct {
	index *nameIndex
}

func (KeyringStore) Get(_ context.Context, key string) (string, error) {
	v, err := keyring.Get(serviceName, key)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	return v, err
}

func (k KeyringStore) Set(_ context.Context, key, value string) error {
	if err := keyring.Set(serviceName, key, value); err != nil {
		return err
	}
	if k.index != nil {
		return k.index.add(key)
	}
	return nil
}

func (k KeyringStore) Delete(_ context.Context, key string) error {
	err := keyring.Delete(serviceName, key)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err // deleting a key that doesn't exist isn't an error — see Store.Delete
	}
	if k.index != nil {
		return k.index.remove(key)
	}
	return nil
}

func (k KeyringStore) List(_ context.Context) ([]string, error) {
	if k.index == nil {
		return nil, fmt.Errorf("secrets: keyring name index not configured")
	}
	return k.index.list()
}
