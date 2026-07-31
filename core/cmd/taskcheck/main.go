// Command taskcheck is the end-to-end verification for the task manager
// (core/internal/tasks, Plan K).
//
// It sits between the two harness shapes already in this repo. rulescheck and
// schedulercheck drive Core code with no process boundary, because the rule
// engine and the scheduler never leave the Core; pingcheck and the five module
// harnesses spawn a real binary, because the thing under test is a module. A
// task is neither: the store is Core code, but the whole feature only exists
// because a *module* can reach it, and a check that never crossed the wire
// would prove the store works and leave the contract untested.
//
// So this stands up Core's real infrastructure — the event bus, an in-memory
// store, a real module.Manager — registers real grpcmodule.Proxy instances with
// no Command (the module process is "managed out of band", which the Proxy
// already supports), and then calls CoreService over a genuine gRPC connection
// using the generated client stubs. That caller is the "fake caller" Plan K
// sanctions building against: no module reports task status yet, and adding
// that to one would be a different plan's work. Everything on Core's side of
// the connection is the real thing.
//
// It self-skips nothing and needs nothing installed. What it proves:
//
//   - a module with no task id opens a task over the wire, and Core assigns
//     the id, the owner and the timestamps — the module supplies none of them;
//   - reporting against that id moves the same task rather than opening a
//     second one, and the whole lifecycle pending -> running -> done lands in
//     the store the Core is actually using;
//   - a failed report carries its reason, and a later report clears it, so a
//     task can never read "running" while still holding the previous attempt's
//     error;
//   - a task is scoped to the module that opened it: a second module reporting
//     against the first module's task is refused, and refused as NotFound
//     rather than PermissionDenied, so nothing leaks about tasks it does not
//     own;
//   - the status field is required — the proto3 zero value is refused rather
//     than defaulted to "pending", because a forgotten field must not become a
//     claim about the job;
//   - ListTasks narrows by module and by status, which is what makes "what is
//     this module still doing" answerable;
//   - and the plan's one hard constraint: a module that never reports task
//     status is completely unaffected — it starts, publishes, saves records and
//     stops with no task ever created.
//
// It is a proof harness, not part of Core.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"nexuscore/core/internal/eventbus"
	"nexuscore/core/internal/module"
	"nexuscore/core/internal/module/grpcmodule"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store/memstore"
	"nexuscore/core/internal/tasks"
	modulev1 "nexuscore/proto/gen/go/modulev1"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("PASS: a module opens, advances and finishes tasks over the real contract, cannot touch another module's, and a module that never reports is unaffected")
}

func run() error {
	for _, step := range []func() error{
		checkOpensAndAdvances,
		checkFailureReason,
		checkScopedToModule,
		checkStatusRequired,
		checkFilters,
		checkSilentModuleIsUnaffected,
	} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------- the checks

func checkOpensAndAdvances() error {
	h, err := newHarness("ai")
	if err != nil {
		return err
	}
	defer h.close()

	opened, err := h.report(&modulev1.ReportTaskStatusRequest{
		Kind: "completion", Status: modulev1.TaskStatus_TASK_STATUS_PENDING,
	})
	if err != nil {
		return fmt.Errorf("opens: %w", err)
	}
	id := opened.GetId()
	if id == "" {
		return errors.New("opens: Core returned no task id, so the module has nothing to report against")
	}
	if opened.GetModuleId() != "ai" {
		return fmt.Errorf("opens: owner = %q, want the module's bound identity %q", opened.GetModuleId(), "ai")
	}
	if opened.GetKind() != "completion" {
		return fmt.Errorf("opens: kind = %q, want %q", opened.GetKind(), "completion")
	}
	if opened.GetCreatedAtUnixMs() == 0 || opened.GetUpdatedAtUnixMs() == 0 {
		return fmt.Errorf("opens: Core assigned no timestamps: %+v", opened)
	}

	// The rest of the lifecycle, each report naming the id Core handed back.
	for _, want := range []modulev1.TaskStatus{
		modulev1.TaskStatus_TASK_STATUS_RUNNING,
		modulev1.TaskStatus_TASK_STATUS_DONE,
	} {
		got, err := h.report(&modulev1.ReportTaskStatusRequest{TaskId: id, Status: want})
		if err != nil {
			return fmt.Errorf("advances to %v: %w", want, err)
		}
		if got.GetId() != id {
			return fmt.Errorf("advances: reporting against %q produced task %q instead", id, got.GetId())
		}
		if got.GetStatus() != want {
			return fmt.Errorf("advances: status = %v, want %v", got.GetStatus(), want)
		}
		// Kind is set once, at open. A later report must not blank it.
		if got.GetKind() != "completion" {
			return fmt.Errorf("advances: a later report lost the kind: %+v", got)
		}
	}

	// One task, in the store the Core is actually using — not a second one per
	// report, which is what an upsert keyed on the wrong thing would produce.
	all, err := h.store.ListTasks(context.Background(), tasks.Filter{})
	if err != nil {
		return fmt.Errorf("advances: list tasks: %w", err)
	}
	if len(all) != 1 {
		return fmt.Errorf("advances: the store holds %d tasks; want exactly the one that was opened", len(all))
	}
	if all[0].Status != tasks.StatusDone || all[0].ModuleID != "ai" {
		return fmt.Errorf("advances: stored task = %+v; want ai's task, done", all[0])
	}

	fmt.Printf("opens:        a module opened task %s over gRPC and Core assigned the id, owner and timestamps\n", id)
	fmt.Println("advances:     pending -> running -> done moved one task, not three, and landed in the store")
	return nil
}

func checkFailureReason() error {
	h, err := newHarness("ai")
	if err != nil {
		return err
	}
	defer h.close()

	opened, err := h.report(&modulev1.ReportTaskStatusRequest{
		Kind: "completion", Status: modulev1.TaskStatus_TASK_STATUS_RUNNING,
	})
	if err != nil {
		return fmt.Errorf("failure: %w", err)
	}
	id := opened.GetId()

	failed, err := h.report(&modulev1.ReportTaskStatusRequest{
		TaskId: id, Status: modulev1.TaskStatus_TASK_STATUS_FAILED, Error: "provider returned 500",
	})
	if err != nil {
		return fmt.Errorf("failure: %w", err)
	}
	if failed.GetError() != "provider returned 500" {
		return fmt.Errorf("failure: a failed task lost its reason: %q", failed.GetError())
	}

	// A retry clears it. A task that reads "running" while still carrying last
	// attempt's error is the record that gets misread at three in the morning.
	retried, err := h.report(&modulev1.ReportTaskStatusRequest{
		TaskId: id, Status: modulev1.TaskStatus_TASK_STATUS_RUNNING,
	})
	if err != nil {
		return fmt.Errorf("failure: %w", err)
	}
	if retried.GetError() != "" {
		return fmt.Errorf("failure: a retried task kept the previous attempt's error: %q", retried.GetError())
	}

	// Even when the caller insists, because the invariant is Core's.
	done, err := h.report(&modulev1.ReportTaskStatusRequest{
		TaskId: id, Status: modulev1.TaskStatus_TASK_STATUS_DONE, Error: "ignore me",
	})
	if err != nil {
		return fmt.Errorf("failure: %w", err)
	}
	if done.GetError() != "" {
		return fmt.Errorf("failure: a done task carried an error: %q", done.GetError())
	}

	fmt.Println("failure:      a failed task carries its reason and any later status clears it")
	return nil
}

// checkScopedToModule is the trust anchor from docs/ARCHITECTURE.md §9 applied
// to tasks. Each module talks to its own CoreService instance, bound to its own
// identity at construction, so there is no module_id on the request to forge —
// the check that has to exist is on the *update* path, where an id alone would
// otherwise be enough to march someone else's job to "failed".
func checkScopedToModule() error {
	h, err := newHarness("ai", "obsidian")
	if err != nil {
		return err
	}
	defer h.close()

	opened, err := h.reportAs("ai", &modulev1.ReportTaskStatusRequest{
		Kind: "completion", Status: modulev1.TaskStatus_TASK_STATUS_RUNNING,
	})
	if err != nil {
		return fmt.Errorf("scoping: %w", err)
	}
	id := opened.GetId()

	// NotFound rather than PermissionDenied: a PermissionDenied would confirm
	// the id exists and belongs to someone else, which is itself a fact about
	// tasks this module does not own.
	_, err = h.reportAs("obsidian", &modulev1.ReportTaskStatusRequest{
		TaskId: id, Status: modulev1.TaskStatus_TASK_STATUS_FAILED, Error: "not mine to fail",
	})
	if status.Code(err) != codes.NotFound {
		return fmt.Errorf("scoping: another module reporting against task %s returned %v (%v); want NotFound",
			id, status.Code(err), err)
	}

	still, err := h.store.GetTask(context.Background(), id)
	if err != nil {
		return fmt.Errorf("scoping: get task: %w", err)
	}
	if still.Status != tasks.StatusRunning || still.ModuleID != "ai" {
		return fmt.Errorf("scoping: another module changed the task: %+v", still)
	}

	// Each module's own tasks are its own, and the owner comes from the bound
	// identity even when the request tries to describe itself as something else.
	own, err := h.reportAs("obsidian", &modulev1.ReportTaskStatusRequest{
		Kind: "ai", Status: modulev1.TaskStatus_TASK_STATUS_DONE,
	})
	if err != nil {
		return fmt.Errorf("scoping: %w", err)
	}
	if own.GetModuleId() != "obsidian" {
		return fmt.Errorf("scoping: owner = %q, want the bound identity %q", own.GetModuleId(), "obsidian")
	}

	// An id nobody owns is the same answer as an id someone else owns.
	_, err = h.reportAs("ai", &modulev1.ReportTaskStatusRequest{
		TaskId: "no-such-task", Status: modulev1.TaskStatus_TASK_STATUS_DONE,
	})
	if status.Code(err) != codes.NotFound {
		return fmt.Errorf("scoping: an unknown task id returned %v; want NotFound", status.Code(err))
	}

	fmt.Println("scoping:      a module cannot move another module's task, and is told NotFound rather than denied")
	return nil
}

func checkStatusRequired() error {
	h, err := newHarness("ai")
	if err != nil {
		return err
	}
	defer h.close()

	// TASK_STATUS_UNSPECIFIED is proto3's zero value, so it is exactly what a
	// caller sends by forgetting the field. Defaulting it to "pending" would
	// turn that omission into a claim about the job.
	_, err = h.report(&modulev1.ReportTaskStatusRequest{Kind: "completion"})
	if status.Code(err) != codes.InvalidArgument {
		return fmt.Errorf("status-required: an unset status returned %v (%v); want InvalidArgument",
			status.Code(err), err)
	}

	all, err := h.store.ListTasks(context.Background(), tasks.Filter{})
	if err != nil {
		return fmt.Errorf("status-required: list tasks: %w", err)
	}
	if len(all) != 0 {
		return fmt.Errorf("status-required: a refused report still created %d task(s)", len(all))
	}

	fmt.Println("status-req:   an unset status is refused rather than defaulted, and nothing is written")
	return nil
}

func checkFilters() error {
	h, err := newHarness("ai", "obsidian")
	if err != nil {
		return err
	}
	defer h.close()

	if _, err := h.reportAs("ai", &modulev1.ReportTaskStatusRequest{
		Kind: "completion", Status: modulev1.TaskStatus_TASK_STATUS_RUNNING,
	}); err != nil {
		return fmt.Errorf("filters: %w", err)
	}
	if _, err := h.reportAs("ai", &modulev1.ReportTaskStatusRequest{
		Kind: "completion", Status: modulev1.TaskStatus_TASK_STATUS_DONE,
	}); err != nil {
		return fmt.Errorf("filters: %w", err)
	}
	if _, err := h.reportAs("obsidian", &modulev1.ReportTaskStatusRequest{
		Kind: "index", Status: modulev1.TaskStatus_TASK_STATUS_RUNNING,
	}); err != nil {
		return fmt.Errorf("filters: %w", err)
	}

	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		filter tasks.Filter
		want   int
	}{
		{"everything", tasks.Filter{}, 3},
		{"one module", tasks.Filter{ModuleID: "ai"}, 2},
		{"one status", tasks.Filter{Status: tasks.StatusRunning}, 2},
		{"module and status", tasks.Filter{ModuleID: "ai", Status: tasks.StatusRunning}, 1},
		{"limit", tasks.Filter{Limit: 2}, 2},
	} {
		got, err := h.store.ListTasks(ctx, tc.filter)
		if err != nil {
			return fmt.Errorf("filters (%s): %w", tc.name, err)
		}
		if len(got) != tc.want {
			return fmt.Errorf("filters (%s): %d tasks, want %d", tc.name, len(got), tc.want)
		}
	}

	// Newest first — the recent end is the one anybody is asking about.
	all, err := h.store.ListTasks(ctx, tasks.Filter{})
	if err != nil {
		return fmt.Errorf("filters: %w", err)
	}
	if all[0].ModuleID != "obsidian" {
		return fmt.Errorf("filters: ListTasks is not newest-first: %+v", all)
	}

	fmt.Println("filters:      ListTasks narrows by module and status, newest first")
	return nil
}

// checkSilentModuleIsUnaffected is Plan K's hard constraint, stated as an
// observation rather than as an absence of code. The module here does
// everything a module normally does — starts, publishes into its namespace,
// saves a record, stops — and never mentions a task. Nothing about it changes,
// and no task appears.
func checkSilentModuleIsUnaffected() error {
	h, err := newHarness("ping")
	if err != nil {
		return err
	}
	defer h.close()

	sub := h.bus.Subscribe("module.ping.*")
	defer h.bus.Unsubscribe(sub)

	client := h.clients["ping"]
	ctx := context.Background()

	if _, err := client.PublishEvent(ctx, &modulev1.PublishEventRequest{
		Event: &modulev1.Event{Topic: "module.ping.started", Payload: []byte(`{"ok":true}`)},
	}); err != nil {
		return fmt.Errorf("silent: publish: %w", err)
	}
	if _, err := client.SaveRecord(ctx, &modulev1.SaveRecordRequest{
		ModuleId: "ping", RecordType: "note", Payload: []byte(`{"n":1}`),
	}); err != nil {
		return fmt.Errorf("silent: save record: %w", err)
	}

	select {
	case evt := <-sub.C():
		if evt.Topic != "module.ping.started" {
			return fmt.Errorf("silent: unexpected event %q", evt.Topic)
		}
	case <-time.After(3 * time.Second):
		return errors.New("silent: the module's event never reached the bus")
	}

	all, err := h.store.ListTasks(ctx, tasks.Filter{})
	if err != nil {
		return fmt.Errorf("silent: list tasks: %w", err)
	}
	if len(all) != 0 {
		return fmt.Errorf("silent: a module that never reported still has %d task(s): %+v", len(all), all)
	}

	// And the Manager still thinks it is a perfectly ordinary module.
	for _, info := range h.mgr.List() {
		if info.Name == "ping" && info.Status != module.StatusRunning {
			return fmt.Errorf("silent: module status is %s, want running", info.Status)
		}
	}

	fmt.Println("silent:       a module that never reports task status publishes, stores and runs with no task created")
	return nil
}

// ------------------------------------------------------------------ harness

// harness is Core's real infrastructure plus one CoreService client per module,
// each dialing that module's own CoreService server. One server per module is
// not a convenience of the harness — it is how Core works: grpcmodule.Proxy
// stands up a separate CoreService bound to one identity for each module, and
// that binding is the trust anchor every scope check in this file rests on.
type harness struct {
	bus     *eventbus.Bus
	store   *memstore.Store
	mgr     *module.Manager
	ids     []string // registration order, so report() is deterministic
	clients map[string]modulev1.CoreServiceClient
	conns   []*grpc.ClientConn
	modules []*fakeModule
}

func newHarness(moduleIDs ...string) (*harness, error) {
	bus := eventbus.New(0)
	st := memstore.New()
	h := &harness{bus: bus, store: st, clients: map[string]modulev1.CoreServiceClient{}}

	// The same Deps main.go builds, including Tasks — which main.go fills from
	// the active store with no operator switch, because a task record causes
	// nothing to happen and nothing loads tasks at boot.
	h.mgr = module.NewManager(module.Deps{
		Bus:     bus,
		Store:   st,
		Secrets: secrets.Unavailable(errors.New("taskcheck: secrets backend not configured")),
		Tasks:   st,
		Logger:  quiet(),
	})

	for _, id := range moduleIDs {
		coreAddr, err := freeAddr()
		if err != nil {
			h.close()
			return nil, fmt.Errorf("pick core address: %w", err)
		}
		moduleAddr, err := freeAddr()
		if err != nil {
			h.close()
			return nil, fmt.Errorf("pick module address: %w", err)
		}

		// A real ModuleService, in this process. The Proxy is configured with
		// no Command, which is the supported "the module process is managed out
		// of band and only needs to be dialed" shape — so everything on Core's
		// side is the real thing and only the module is local.
		mod, err := serveFakeModule(moduleAddr)
		if err != nil {
			h.close()
			return nil, fmt.Errorf("serve module %q: %w", id, err)
		}
		h.modules = append(h.modules, mod)

		if err := h.mgr.Register(grpcmodule.New(grpcmodule.Config{
			Name:        id,
			ModuleAddr:  moduleAddr,
			CoreAddr:    coreAddr,
			DialTimeout: 10 * time.Second,
		})); err != nil {
			h.close()
			return nil, fmt.Errorf("register %q: %w", id, err)
		}

		conn, err := grpc.NewClient(coreAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			h.close()
			return nil, fmt.Errorf("dial core for %q: %w", id, err)
		}
		h.conns = append(h.conns, conn)
		h.clients[id] = modulev1.NewCoreServiceClient(conn)
		h.ids = append(h.ids, id)
	}

	if err := h.mgr.StartAll(context.Background()); err != nil {
		h.close()
		return nil, fmt.Errorf("start all: %w (statuses: %+v)", err, h.mgr.List())
	}
	return h, nil
}

// report calls ReportTaskStatus as the first module registered. It is the
// common case; reportAs is for the checks that need two.
func (h *harness) report(req *modulev1.ReportTaskStatusRequest) (*modulev1.Task, error) {
	if len(h.ids) == 0 {
		return nil, errors.New("taskcheck: harness has no modules")
	}
	return h.reportAs(h.ids[0], req)
}

func (h *harness) reportAs(moduleID string, req *modulev1.ReportTaskStatusRequest) (*modulev1.Task, error) {
	client, ok := h.clients[moduleID]
	if !ok {
		return nil, fmt.Errorf("taskcheck: no client for module %q", moduleID)
	}
	resp, err := client.ReportTaskStatus(context.Background(), req)
	if err != nil {
		return nil, err
	}
	return resp.GetTask(), nil
}

func (h *harness) close() {
	for _, c := range h.conns {
		_ = c.Close()
	}
	if h.mgr != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = h.mgr.StopAll(ctx)
		cancel()
	}
	for _, m := range h.modules {
		m.srv.Stop()
	}
}

// fakeModule is a minimal ModuleService: it accepts Start, Stop and
// HealthCheck and does nothing else. The calls this harness cares about run the
// other way, from the harness into CoreService, which is the direction task
// reporting travels.
type fakeModule struct {
	modulev1.UnimplementedModuleServiceServer
	srv *grpc.Server
}

func (f *fakeModule) Start(context.Context, *modulev1.StartRequest) (*modulev1.StartResponse, error) {
	return &modulev1.StartResponse{}, nil
}

func (f *fakeModule) Stop(context.Context, *modulev1.StopRequest) (*modulev1.StopResponse, error) {
	return &modulev1.StopResponse{}, nil
}

func (f *fakeModule) HealthCheck(context.Context, *modulev1.HealthCheckRequest) (*modulev1.HealthCheckResponse, error) {
	return &modulev1.HealthCheckResponse{Healthy: true}, nil
}

func serveFakeModule(addr string) (*fakeModule, error) {
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	srv := grpc.NewServer()
	mod := &fakeModule{srv: srv}
	modulev1.RegisterModuleServiceServer(srv, mod)
	go func() { _ = srv.Serve(lis) }()
	return mod, nil
}

// freeAddr returns a currently-free 127.0.0.1 address. There is a small window
// between closing this listener and the real one opening, which is acceptable
// for a loopback port in a test harness — the same caveat main.go's
// freeLoopbackAddr carries. docs/KNOWN_BUGS.md KB-20 wants this written once.
func freeAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return l.Addr().String(), nil
}

// quiet keeps the Manager's and the Proxy's logging out of the check output;
// what this harness reports is its own assertions.
func quiet() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
