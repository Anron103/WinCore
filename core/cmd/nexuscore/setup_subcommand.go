package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"nexuscore/core/internal/config"
	"nexuscore/core/internal/secrets"
	"nexuscore/core/internal/store/pgstore"
	"nexuscore/deploy/migrations"
)

// runSetup implements `nexuscore setup`: get this machine from "a binary was
// unzipped here" to "Core will start", so that the only steps left are the ones
// that need a person — connecting bots and configuring the rest in the
// dashboard.
//
// # Why this exists as a subcommand and not a script
//
// The steps it performs were previously spread across SETUP.md §3, §4 and §12,
// docker-compose.dev.yml's comment about re-running psql, and the error
// messages Core prints at boot naming one migration file each. Every one of
// them was correct and none of them ran. An operator following them types a
// dozen commands and gets the order wrong once; the failure then looks like a
// defect in Core, because Core is what prints the error.
//
// It is a subcommand of the same binary rather than a second executable because
// the binary already carries everything it needs — the schema is embedded, and
// `nexuscore module <id>` established that this executable dispatches on its
// first argument. A separate installer would be a second thing to ship, version
// and keep in step with the schema it applies.
//
// # What it deliberately does not do
//
// It does not start the database. `docker compose up` is one command, it is in
// the operator's shell history, and a Core that owned a container lifecycle
// would have to answer for a container it did not create, cannot see the logs
// of, and must not delete. Detecting and reporting is the useful half; the
// destructive half stays where the operator can see it.
//
// It does not start Core either. Setup finishing and Core running are different
// states and an operator is entitled to look at the configuration between them.
//
// Exit status follows the convention the rest of this repository uses:
// 0 for "done", 1 for "a step did not hold", 2 for "could not run".
func runSetup(args []string) bool {
	if len(args) < 1 || args[0] != "setup" {
		return false
	}

	fs := flag.NewFlagSet("nexuscore setup", flag.ExitOnError)
	dsn := fs.String("database-url", os.Getenv("NEXUSCORE_DATABASE_URL"),
		"PostgreSQL DSN to prepare (default: $NEXUSCORE_DATABASE_URL)")
	checkOnly := fs.Bool("check", false,
		"report what is present and what is missing, then stop without changing anything")
	fs.Parse(args[1:]) //nolint:errcheck // ExitOnError has already exited on a bad flag

	if err := setup(*dsn, *checkOnly); err != nil {
		var cannotRun *cannotRunError
		if errors.As(err, &cannotRun) {
			fmt.Fprintln(os.Stderr, "setup:", err)
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	return true
}

// cannotRunError marks a refusal — something setup needs was not there — as
// distinct from a step that ran and failed. Conflating the two is the defect
// KB-35 was filed for, in the harness that adjudicates it.
type cannotRunError struct{ error }

func setup(dsn string, checkOnly bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	reportDocker(ctx)

	// The database half. Without a DSN there is nothing to migrate and Core
	// runs on memstore, which is a supported configuration and not a failure —
	// so this reports and returns rather than refusing.
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		fmt.Println("postgres     no NEXUSCORE_DATABASE_URL, so Core will use memstore (nothing survives a restart)")
		fmt.Println("             For a database that persists: start one, then re-run with -database-url")
		fmt.Println("               docker compose -f deploy/docker-compose.dev.yml up -d")
		return finish(ctx, "", checkOnly)
	}

	if err := reportPostgres(ctx, dsn); err != nil {
		return err
	}

	if checkOnly {
		fmt.Println("migrations   not applied: -check makes no changes")
		return finish(ctx, dsn, checkOnly)
	}

	applied, err := pgstore.Migrate(ctx, dsn, migrations.FS)
	if err != nil {
		return fmt.Errorf("applying the schema: %w", err)
	}
	fmt.Printf("migrations   %d applied, %s through %s\n", len(applied), applied[0], applied[len(applied)-1])
	return finish(ctx, dsn, checkOnly)
}

// reportDocker says whether Docker is usable, which is a different question
// from whether it is installed.
//
// `docker` on PATH with a stopped daemon is the ordinary state of a Windows
// machine that has rebooted and not been logged into yet — Docker Desktop
// installs the CLI as a normal program and starts the engine on login. A check
// that only looked for the binary would report Docker as present and then leave
// the operator to discover otherwise from a compose command that hangs.
func reportDocker(ctx context.Context) {
	if _, err := exec.LookPath("docker"); err != nil {
		fmt.Println("docker       not on PATH — fine if you have PostgreSQL another way")
		fmt.Println("             Otherwise install Docker Desktop and re-run: https://docs.docker.com/desktop/")
		return
	}
	// `docker info` talks to the daemon; `docker --version` does not, and is
	// the difference between the two states worth telling apart. The timeout is
	// generous because a Docker Desktop that is still starting answers slowly
	// rather than refusing.
	probe, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(probe, "docker", "info", "--format", "{{.ServerVersion}}").CombinedOutput()
	if err != nil {
		fmt.Println("docker       installed, but the daemon is not responding — start Docker Desktop and re-run")
		return
	}
	fmt.Printf("docker       engine %s responding\n", strings.TrimSpace(string(out)))
}

// reportPostgres separates the three states that look alike from the outside:
// nothing is listening, something is listening and refused us, and we are in.
func reportPostgres(ctx context.Context, dsn string) error {
	probe, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	st, err := pgstore.Open(probe, dsn)
	if err == nil {
		st.Close()
		fmt.Println("postgres     reachable, and it accepted this DSN")
		return nil
	}
	if pgstore.Unreachable(err) {
		fmt.Println("postgres     nothing is listening at the address NEXUSCORE_DATABASE_URL names")
		fmt.Println("             Start it, then re-run:")
		fmt.Println("               docker compose -f deploy/docker-compose.dev.yml up -d")
		return &cannotRunError{fmt.Errorf("no database to prepare: %w", err)}
	}
	// Reached a server and it said no: wrong password, wrong database name, TLS
	// required. That is a finding and the operator has to read it, so it is
	// returned rather than summarised.
	return fmt.Errorf("the database answered but refused this DSN: %w", err)
}

// finish reports the secrets backend and writes the settings file.
func finish(ctx context.Context, dsn string, checkOnly bool) error {
	reportSecrets(ctx)

	path := config.FilePath()
	if checkOnly {
		fmt.Printf("config       not written: -check makes no changes (would be %s)\n", path)
		return nil
	}
	written, generated, err := writeSettings(path, dsn)
	if err != nil {
		return err
	}
	if len(written) == 0 {
		fmt.Printf("config       %s already had everything; nothing was changed\n", filepath.Base(path))
	} else {
		fmt.Printf("config       wrote %s (%s)\n", path, strings.Join(written, ", "))
	}
	if generated {
		fmt.Println()
		fmt.Println("Next, and this is the part that needs you:")
		fmt.Println("  1. Start Core:            nexuscore")
		fmt.Println("  2. Open the dashboard:    the address in the log line 'listening'")
		fmt.Println("  3. Add bot tokens there, or with PUT /api/v1/secrets")
	}
	fmt.Println()
	fmt.Println("PASS: this machine is ready; what is left is configuration, not installation")
	return nil
}

// reportSecrets asks the question Core asks at boot, using the same code, so
// the answer cannot differ from what Core will do. secrets.New probes the OS
// keyring by round-tripping a throwaway value rather than trusting that it
// constructed, which is why this is worth doing here instead of guessing from
// runtime.GOOS.
func reportSecrets(ctx context.Context) {
	probe, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	if _, err := secrets.New(probe, secrets.Config{FilePath: os.Getenv("NEXUSCORE_SECRETS_PATH")}); err == nil {
		fmt.Println("secrets      the OS keyring works, so no key has to be set")
		return
	}
	// No keyring and no key. A key is generated and printed rather than saved,
	// because the settings file is explicitly not allowed to carry it: a file a
	// settings page can write is a file a settings page can be made to read
	// back, and a key that protects your bot tokens must not be readable from
	// the surface it protects them on. config.parseSettings refuses it too, so
	// this is the design agreeing with itself rather than a workaround.
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		fmt.Println("secrets      no OS keyring, and a key could not be generated here:", err)
		return
	}
	fmt.Println("secrets      no OS keyring on this machine, so Core needs a key. Export this before starting it,")
	fmt.Println("             and keep it: the stored tokens cannot be read back without it.")
	fmt.Printf("               export %s=%s\n", secrets.EnvSecretsKey, base64.StdEncoding.EncodeToString(key))
}

// writeSettings adds what is missing to the settings file and returns the names
// it added, plus whether it generated a credential.
//
// It never replaces a value that is already there. Re-running setup is
// something an operator does after adding a database or moving the binary, and
// a run that rotated the admin token would lock the dashboard out of the Core
// it just configured — silently, because a 401 looks like a wrong password.
func writeSettings(path, dsn string) (written []string, generated bool, err error) {
	settings, err := config.ReadFile(path)
	if err != nil {
		return nil, false, fmt.Errorf("reading %s: %w", path, err)
	}

	// The two credentials Core refuses to boot without. They live in the
	// settings file rather than the environment so that starting Core is one
	// command with nothing exported first — the file is created 0600 by
	// config.WriteFile, which is the same protection an exported variable in a
	// shell profile would have had, written down.
	for _, want := range []struct{ key, kind string }{
		{"NEXUSCORE_ADMIN_TOKEN", "admin token"},
		{"NEXUSCORE_WEBHOOK_SECRET", "webhook secret"},
	} {
		if strings.TrimSpace(settings[want.key]) != "" {
			continue
		}
		secret, err := randomSecret()
		if err != nil {
			return nil, false, fmt.Errorf("generating the %s: %w", want.kind, err)
		}
		settings[want.key] = secret
		written = append(written, want.kind+" generated")
		generated = true
	}

	if dsn != "" && strings.TrimSpace(settings["NEXUSCORE_DATABASE_URL"]) == "" {
		settings["NEXUSCORE_DATABASE_URL"] = dsn
		written = append(written, "database URL")
	}

	if len(written) == 0 {
		return nil, false, nil
	}
	if err := config.WriteFile(path, settings); err != nil {
		return nil, false, err
	}
	return written, generated, nil
}

// randomSecret returns 32 bytes of crypto/rand as hex — long enough that
// guessing it is not a strategy, and safe to paste into a shell, a header or a
// JSON file without quoting surprises.
func randomSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
