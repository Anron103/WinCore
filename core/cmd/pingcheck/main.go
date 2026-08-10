// Command pingcheck is the end-to-end verification for the gRPC module
// contract. It stands up Core's real infrastructure — the event bus and an
// in-memory store — registers the throwaway ping module through
// grpcmodule.New via module.Manager (with no change to module.go or Manager),
// starts everything, and confirms the event ping publishes over CoreService
// lands both on the live bus and in the store, which is exactly what
// GET /api/v1/events serializes.
//
// It is a proof harness, not part of Core. Point -ping at the built ping
// binary.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"time"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/module/grpcmodule"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store/memstore"
)

func main() {
	pingBin := flag.String("core", "", "path to the built nexuscore binary; the module runs as `nexuscore module ping`")
	flag.Parse()
	if *pingBin == "" {
		fmt.Fprintln(os.Stderr, "pingcheck: -core <binary> is required")
		os.Exit(2)
	}

	if err := run(*pingBin); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("PASS: ping event reached both the event bus and the store")
}

func run(pingBin string) error {
	// Core's real infrastructure — the same types main.go wires up.
	bus := eventbus.New(0)
	st := memstore.New()
	deps := module.Deps{
		Bus:     bus,
		Store:   st,
		Secrets: secrets.Unavailable(errors.New("pingcheck: secrets backend not configured")),
		Logger:  slog.New(slog.NewTextHandler(os.Stderr, nil)),
	}
	mgr := module.NewManager(deps)

	// Subscribe before starting, so we also observe live bus delivery (not
	// just the persisted copy). StartAll starts modules only after every
	// module is registered, so this subscription is in place in time.
	sub := bus.Subscribe("module.ping.*")
	defer bus.Unsubscribe(sub)

	// Register the out-of-process ping module exactly like any module.
	moduleAddr, err := freeAddr()
	if err != nil {
		return fmt.Errorf("pick module address: %w", err)
	}
	proxy := grpcmodule.New(grpcmodule.Config{
		Name:        "ping",
		ModuleAddr:  moduleAddr,
		Command:     []string{pingBin, "module", "ping"},
		DialTimeout: 10 * time.Second,
	})
	if err := mgr.Register(proxy); err != nil {
		return fmt.Errorf("register: %w", err)
	}

	ctx := context.Background()
	if err := mgr.StartAll(ctx); err != nil {
		return fmt.Errorf("start all: %w (statuses: %+v)", err, mgr.List())
	}
	defer func() { _ = mgr.StopAll(context.Background()) }()

	// 1. Live bus delivery.
	var live eventbus.Event
	select {
	case live = <-sub.C():
	case <-time.After(3 * time.Second):
		return errors.New("timed out waiting for ping event on the bus")
	}
	if err := checkEvent(live); err != nil {
		return fmt.Errorf("bus event: %w", err)
	}
	fmt.Printf("bus:   %s from %q id=%s payload=%s\n", live.Topic, live.Source, live.ID, live.Payload)

	// 2. Persisted copy — what GET /api/v1/events returns.
	evts, err := st.ListEvents(ctx, 0)
	if err != nil {
		return fmt.Errorf("list events: %w", err)
	}
	var found *eventbus.Event
	for i := range evts {
		if evts[i].Topic == "module.ping.started" {
			found = &evts[i]
			break
		}
	}
	if found == nil {
		return fmt.Errorf("event not found in store; got %d event(s)", len(evts))
	}
	if err := checkEvent(*found); err != nil {
		return fmt.Errorf("store event: %w", err)
	}
	fmt.Printf("store: %s from %q id=%s payload=%s\n", found.Topic, found.Source, found.ID, found.Payload)

	// The module went through the Manager and ended up running.
	for _, info := range mgr.List() {
		fmt.Printf("module %q status=%s err=%q\n", info.Name, info.Status, info.Error)
		if info.Name == "ping" && info.Status != module.StatusRunning {
			return fmt.Errorf("ping module status is %s, want running", info.Status)
		}
	}
	return nil
}

func checkEvent(e eventbus.Event) error {
	if e.Topic != "module.ping.started" {
		return fmt.Errorf("topic = %q, want module.ping.started", e.Topic)
	}
	if e.Source != "ping" {
		return fmt.Errorf("source = %q, want ping (Core-assigned identity)", e.Source)
	}
	if e.ID == "" {
		return errors.New("id is empty; Core should assign one")
	}
	if e.CreatedAt.IsZero() {
		return errors.New("created_at is zero; Core should assign one")
	}
	return nil
}

// freeAddr returns a currently-free 127.0.0.1 address for the module to listen
// on. Small TOCTOU window, fine for a local proof harness.
func freeAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return l.Addr().String(), nil
}
