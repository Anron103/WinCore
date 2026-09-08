// Package checkkit is the scaffolding a core/cmd/*check harness stands up
// before it can assert anything.
//
// 1,673 of the 9,497 lines across the fifteen harnesses were verbatim copies of
// each other: freeAddr byte-identical in seven files, healthAt in four, and the
// spawning half of newHarness about fifty identical lines in five. A bug in any
// of that was therefore fixed once per harness — or, in practice, once.
//
// Only the scaffolding is here. What each harness *asserts* stays in the
// harness: that is the part a reader is meant to read, and the README sends
// them to those package docs on purpose.
package checkkit

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/module/grpcmodule"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store/memstore"
	modulev1 "nexuscore/proto/gen/go/modulev1"
)

// FreeAddr returns a currently-free 127.0.0.1 address for a module to listen
// on. Small TOCTOU window, fine for a local proof harness.
func FreeAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return l.Addr().String(), nil
}

// HealthAt asks the module listening at addr whether it is healthy, retrying
// until timeout because a module that was just spawned may not be serving yet.
func HealthAt(addr string, timeout time.Duration) (bool, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return false, err
	}
	defer conn.Close()

	client := modulev1.NewModuleServiceClient(conn)
	deadline := time.Now().Add(timeout)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		resp, err := client.HealthCheck(ctx, &modulev1.HealthCheckRequest{})
		cancel()
		if err == nil {
			return resp.GetHealthy(), nil
		}
		if time.Now().After(deadline) {
			return false, err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Core is what a spawning harness stands up: a real bus, a real memstore, a
// real file-backed secrets store, and a module.Manager holding one
// grpcmodule.Proxy for the module under test. It is Core as it really is, minus
// the HTTP surface no module talks to.
type Core struct {
	Bus     *eventbus.Bus
	Store   *memstore.Store
	Secrets secrets.Store
	Manager *module.Manager
	Addr    string
	TmpDir  string

	moduleID string
}

// NewCore builds one for moduleID, spawning it as `bin module <moduleID>`.
//
// wrapSecrets, when non-nil, is given the real secrets store and returns what
// the module actually sees — obsidiancheck and notepadppcheck use it to count
// reads and assert their module performs none.
func NewCore(bin, moduleID string, wrapSecrets func(secrets.Store) secrets.Store) (*Core, error) {
	tmpDir, err := os.MkdirTemp("", moduleID+"check")
	if err != nil {
		return nil, fmt.Errorf("temp dir: %w", err)
	}

	// A real Core secrets backend, forced to the file store so this needs no OS
	// keyring — the same choice a headless server makes.
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		os.RemoveAll(tmpDir)
		return nil, err
	}
	os.Setenv(secrets.EnvSecretsKey, base64.StdEncoding.EncodeToString(key))
	secretStore, err := secrets.New(context.Background(), secrets.Config{
		ForceFile: true,
		FilePath:  filepath.Join(tmpDir, "secrets.enc"),
	})
	if err != nil {
		os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("secrets backend: %w", err)
	}
	visible := secrets.Store(secretStore)
	if wrapSecrets != nil {
		visible = wrapSecrets(secretStore)
	}

	bus := eventbus.New(0)
	st := memstore.New()
	mgr := module.NewManager(module.Deps{
		Bus:     bus,
		Store:   st,
		Secrets: visible,
		// Quiet: a failed Start is an expected outcome in several of these, and
		// the module's own stderr would otherwise interleave with results.
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	addr, err := FreeAddr()
	if err != nil {
		os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("pick module address: %w", err)
	}
	proxy := grpcmodule.New(grpcmodule.Config{
		Name:        moduleID,
		ModuleAddr:  addr,
		Command:     []string{bin, "module", moduleID},
		DialTimeout: 30 * time.Second,
	})
	if err := mgr.Register(proxy); err != nil {
		os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("register: %w", err)
	}

	return &Core{
		Bus: bus, Store: st, Secrets: visible, Manager: mgr,
		Addr: addr, TmpDir: tmpDir, moduleID: moduleID,
	}, nil
}

// Close stops every module and removes the temporary directory.
func (c *Core) Close() {
	_ = c.Manager.StopAll(context.Background())
	os.RemoveAll(c.TmpDir)
}

// ModuleInfo returns the Manager's record for the module under test.
func (c *Core) ModuleInfo() (module.Info, bool) {
	for _, info := range c.Manager.List() {
		if info.Name == c.moduleID {
			return info, true
		}
	}
	return module.Info{}, false
}

// StartFailure replaces Manager.StartAll's error with the module's own.
//
// StartAll reports only which modules failed, which is right for Core — it
// starts the rest and logs each error — and useless as a harness's entire
// output. The Manager records the real reason against the module; this reads it
// back.
func (c *Core) StartFailure(err error) error {
	info, ok := c.ModuleInfo()
	if !ok || info.Error == "" {
		return err
	}
	return fmt.Errorf("%w — the module reported: %s", err, info.Error)
}
