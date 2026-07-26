// Package grpcmodule bridges an out-of-process module into Core's in-process
// module.Manager. A Proxy is a module.Module — the Manager registers, starts,
// and stops it exactly like the in-process echomodule — but instead of doing
// the work itself, it (1) stands up Core's side of the contract (a CoreService
// server backed by the module.Deps it was handed) and (2) drives the remote
// module's ModuleService lifecycle over gRPC.
//
// The split of responsibilities is the whole point of the design: the module
// lives in its own process (its own go.mod, its own language even) and imports
// only the generated stubs from proto/gen/go/, never core/internal/*. Core
// never links the module's code either. The only thing crossing the boundary
// is gRPC traffic on this contract.
//
// Non-secret configuration a module needs — where to listen, where to reach
// Core, folder/vault paths, API base URLs — is handed to a spawned module via
// environment variables at spawn time, never over gRPC. Only live calls
// (publish, records, secrets) travel over the wire.
package grpcmodule

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"nexuscore/core/internal/module"
	modulev1 "nexuscore/proto/gen/go/modulev1"
)

// Environment variables a spawned module process receives at start. They
// carry non-secret wiring only — the addresses the two sides use to reach
// each other — deliberately over env rather than gRPC.
const (
	EnvCoreAddr   = "NEXUSCORE_CORE_ADDR"   // where the module dials CoreService
	EnvModuleAddr = "NEXUSCORE_MODULE_ADDR" // where the module serves ModuleService
)

// Config describes one out-of-process module the Proxy fronts.
type Config struct {
	// Name is the module's id (e.g. "ping", "discord") and the Proxy's
	// Module.Name(). It is the identity Core scopes the module's secrets and
	// records to, so it must match the module_id the module uses elsewhere.
	Name string

	// ModuleAddr is the address the module's ModuleService listens on, which
	// Core dials on Start. For a spawned module this is also the address the
	// module is told (via EnvModuleAddr) to listen on.
	ModuleAddr string

	// CoreAddr is the address this Proxy's CoreService server listens on for
	// calls back from the module. Empty means an ephemeral 127.0.0.1 port,
	// picked at Start and passed to a spawned module via EnvCoreAddr.
	CoreAddr string

	// Command, if non-empty, is spawned on Start to bring the module process
	// up (argv[0] is the binary). It inherits the current environment plus
	// EnvCoreAddr/EnvModuleAddr. Leave empty when the module process is
	// managed out of band and only needs to be dialed.
	Command []string

	// DialTimeout bounds how long Start waits for the module to become
	// reachable and accept its Start call. Zero means 5s.
	DialTimeout time.Duration
}

// Proxy is the Core-side stand-in for one out-of-process module. It satisfies
// module.Module with no change to that interface.
type Proxy struct {
	cfg Config

	mu     sync.Mutex
	srv    *grpc.Server
	lis    net.Listener
	conn   *grpc.ClientConn
	client modulev1.ModuleServiceClient
	cmd    *exec.Cmd
}

// New returns a Proxy for cfg. It does not start anything — the Manager calls
// Start once every module for this run is registered.
func New(cfg Config) *Proxy { return &Proxy{cfg: cfg} }

// Name reports the module id. Part of module.Module.
func (p *Proxy) Name() string { return p.cfg.Name }

// Start stands up Core's CoreService for this module, optionally spawns the
// module process, dials its ModuleService, and calls Start on it. It returns
// once the module's Start has returned — matching module.Module's contract
// that Start returns when the module is ready. On any failure it tears down
// whatever it had already brought up, so a failed Start leaves nothing behind.
func (p *Proxy) Start(ctx context.Context, deps module.Deps) (err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.cfg.Name == "" {
		return errors.New("grpcmodule: Config.Name is required")
	}
	if p.cfg.ModuleAddr == "" {
		return errors.New("grpcmodule: Config.ModuleAddr is required")
	}

	// Bring everything up, and unwind it if we return an error partway.
	defer func() {
		if err != nil {
			p.teardown(context.Background())
		}
	}()

	// 1. Core's side of the contract, listening before the module can call back.
	coreAddr := p.cfg.CoreAddr
	if coreAddr == "" {
		coreAddr = "127.0.0.1:0"
	}
	lis, err := net.Listen("tcp", coreAddr)
	if err != nil {
		return fmt.Errorf("grpcmodule %q: listen CoreService: %w", p.cfg.Name, err)
	}
	p.lis = lis
	srv := grpc.NewServer()
	p.srv = srv
	modulev1.RegisterCoreServiceServer(srv, newCoreService(p.cfg.Name, deps))
	// Serve the local srv, not p.srv: if Start fails further down, its
	// deferred unwind runs teardown and sets p.srv to nil before this
	// goroutine is scheduled, and Serve on a nil *grpc.Server panics — which
	// would take Core down with it. teardown's srv.Stop() still ends this
	// goroutine, because Stop acts on the same server value.
	go func() { _ = srv.Serve(lis) }()

	// 2. Optionally spawn the module process, telling it (over env, not gRPC)
	//    where to listen and where to find Core.
	if len(p.cfg.Command) > 0 {
		cmd := exec.Command(p.cfg.Command[0], p.cfg.Command[1:]...)
		cmd.Env = append(os.Environ(),
			EnvCoreAddr+"="+lis.Addr().String(),
			EnvModuleAddr+"="+p.cfg.ModuleAddr,
		)
		if deps.Logger != nil {
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
		}
		if err = cmd.Start(); err != nil {
			return fmt.Errorf("grpcmodule %q: spawn module: %w", p.cfg.Name, err)
		}
		p.cmd = cmd
	}

	// 3. Dial the module and 4. call Start, retrying only while it isn't yet
	//    reachable, up to DialTimeout.
	conn, err := grpc.NewClient(p.cfg.ModuleAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("grpcmodule %q: dial module: %w", p.cfg.Name, err)
	}
	p.conn = conn
	p.client = modulev1.NewModuleServiceClient(conn)

	if err = p.callStart(ctx); err != nil {
		return fmt.Errorf("grpcmodule %q: start module: %w", p.cfg.Name, err)
	}
	return nil
}

// callStart calls the module's Start RPC, retrying while the module is not yet
// listening (codes.Unavailable) until DialTimeout elapses. Any other error, or
// a reached-and-refused call, returns immediately.
func (p *Proxy) callStart(ctx context.Context) error {
	timeout := p.cfg.DialTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	deadline := time.Now().Add(timeout)

	for attempt := 0; ; attempt++ {
		callCtx, cancel := context.WithTimeout(ctx, time.Until(deadline))
		_, err := p.client.Start(callCtx, &modulev1.StartRequest{})
		cancel()
		if err == nil {
			return nil
		}
		if status.Code(err) != codes.Unavailable || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff(attempt)):
		}
	}
}

func backoff(attempt int) time.Duration {
	d := time.Duration(10<<attempt) * time.Millisecond
	if d > 200*time.Millisecond {
		d = 200 * time.Millisecond
	}
	return d
}

// Stop calls the module's Stop RPC, then tears down the process and Core's
// CoreService server. Part of module.Module.
func (p *Proxy) Stop(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	var stopErr error
	if p.client != nil {
		if _, err := p.client.Stop(ctx, &modulev1.StopRequest{}); err != nil {
			stopErr = fmt.Errorf("grpcmodule %q: stop module: %w", p.cfg.Name, err)
		}
	}
	p.teardown(ctx)
	return stopErr
}

// teardown releases everything Start acquired: the module client conn, the
// spawned process, and the CoreService server. Safe to call more than once and
// with only some fields set (used both by Stop and by Start's failure unwind).
func (p *Proxy) teardown(ctx context.Context) {
	if p.conn != nil {
		_ = p.conn.Close()
		p.conn = nil
		p.client = nil
	}
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() { _ = p.cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = p.cmd.Process.Kill()
			<-done
		}
		p.cmd = nil
	}
	if p.srv != nil {
		p.srv.Stop()
		p.srv = nil
	}
	p.lis = nil
}

// Ensure Proxy satisfies module.Module.
var _ module.Module = (*Proxy)(nil)
