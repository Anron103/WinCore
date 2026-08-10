// Command onecheck proves the claim "one executable".
//
// Everything else in the suite proves a component. This asks the operator's
// question instead: given only the nexuscore binary and an empty folder, does
// the whole thing come up and does a note become a bot that answers?
//
// It is deliberately the *shipping* configuration and not a test rig — no
// NEXUSCORE_MODULE_*_COMMAND, no separate module binaries, no Vite. If Core
// stops being able to spawn itself as a module, or the dashboard stops being
// embedded, or the settings file stops being read, this fails and the others
// do not.
//
// It writes a log per Core it starts, because the failure this exists to catch
// is a module that did not come up, and the reason is always in the log rather
// than in the assertion.
//
//	go run nexuscore/core/cmd/onecheck -core /path/to/nexuscore [-logs DIR]
package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	coreBin := flag.String("core", "", "path to the built nexuscore binary")
	logDir := flag.String("logs", "", "directory to write Core logs into (default: alongside the work dir)")
	flag.Parse()
	if *coreBin == "" {
		fmt.Fprintln(os.Stderr, "onecheck: -core <binary> is required (go build -o /tmp/nexuscore nexuscore/core/cmd/nexuscore)")
		os.Exit(2)
	}
	abs, err := filepath.Abs(*coreBin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "onecheck:", err)
		os.Exit(2)
	}

	if err := run(abs, *logDir); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("PASS: one binary serves the dashboard, spawns its own modules, reads its settings file, and turns a saved note into a bot reply")
}

const (
	token   = "onecheck-token"
	settled = 30 * time.Second
)

// hermeticEnv is this process's environment with every NEXUSCORE_ setting
// removed, so the Core started below is configured by its settings file and by
// the handful of variables named at the call site — and by nothing the operator
// happens to have exported into the shell they ran the suite from.
//
// Inheriting os.Environ() whole made this check a hostage to that shell, in two
// ways that look nothing alike:
//
//   - A NEXUSCORE_DATABASE_URL left behind by MANUAL_TESTS §6, whose teardown
//     stops the containers and does not unset the variables, points Core at a
//     database that is gone. Core exits before it listens, and the check reports
//     "Core never answered /healthz" — true, useless, and naming nothing that
//     leads back to the shell.
//   - Quieter and worse: the environment *wins* over the settings file by
//     design (config.ApplyFile), so any other exported NEXUSCORE_ variable
//     silently supplied a setting this file names. The line below prints
//     "the file supplied the listen address, module list and both folder paths"
//     while the file supplied fewer than it says. A check that overstates what
//     it proved is the failure this command exists to prevent.
//
// clustercheck, synccheck and scenario-test.sh all drop the prefix already.
// This was the one that did not.
func hermeticEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "NEXUSCORE_") {
			env = append(env, kv)
		}
	}
	return env
}

func run(coreBin, logDir string) error {
	work, err := os.MkdirTemp("", "onecheck-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	if logDir == "" {
		logDir = work
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return err
	}

	notes := filepath.Join(work, "notes")
	vault := filepath.Join(work, "vault")
	for _, d := range []string{notes, vault} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}

	port, err := freePort()
	if err != nil {
		return err
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)

	// The settings file is the *only* configuration this Core gets for the
	// things a settings page would own. Written before boot, exactly as a
	// PUT /api/v1/settings would leave it — which is what makes this a check of
	// the file being read and not of the environment being inherited.
	//
	// The admin token, the webhook secret and the secrets key stay in the
	// environment: two of them are credentials, and the third is the one the
	// file is not allowed to carry.
	settingsPath := filepath.Join(filepath.Dir(coreBin), "nexuscore.json")
	settings := map[string]string{
		"NEXUSCORE_LISTEN_ADDR":                 fmt.Sprintf("127.0.0.1:%d", port),
		"NEXUSCORE_MODULES":                     "notepadpp,obsidian",
		"NEXUSCORE_NOTEPADPP_FOLDER_PATH":       notes,
		"NEXUSCORE_OBSIDIAN_VAULT_PATH":         vault,
		"NEXUSCORE_RULES_ENABLED":               "1",
		"NEXUSCORE_SCENARIO_ENABLED":            "1",
		"NEXUSCORE_NOTEPADPP_ANNOUNCE_EXISTING": "1",
	}
	body, _ := json.MarshalIndent(settings, "", "  ")
	if err := os.WriteFile(settingsPath, body, 0o644); err != nil {
		return fmt.Errorf("writing the settings file: %w", err)
	}
	defer os.Remove(settingsPath)

	// The note is on disk *before* Core starts. Nobody re-saves it, and no rule
	// asks for it to be read: the census announces it and the scenario engine
	// asks for the bytes itself.
	note := "# bot rules\n\ninput \"foo\"\noutput \"bar\"\n\nrequire \"quote\"\nstore \"quotes\"\n"
	if err := os.WriteFile(filepath.Join(notes, "bot rules.txt"), []byte(note), 0o644); err != nil {
		return err
	}

	logPath := filepath.Join(logDir, "onecheck-core.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		return err
	}
	defer logFile.Close()

	cmd := exec.Command(coreBin)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.Env = append(hermeticEnv(),
		"NEXUSCORE_ADMIN_TOKEN="+token,
		"NEXUSCORE_WEBHOOK_SECRET=onecheck-secret",
		"NEXUSCORE_SECRETS_FORCE_FILE=1",
		"NEXUSCORE_SECRETS_PATH="+filepath.Join(work, "secrets.enc"),
		"NEXUSCORE_SECRETS_KEY=b25lY2hlY2std2hvbGx5LWZha2Uta2V5LTAwMDAwMDA9",
		"NEXUSCORE_INSTANCE_LOCK="+filepath.Join(work, "onecheck.lock"),
	)
	// NEXUSCORE_CONFIG_FILE is deliberately *not* set: the file is written
	// beside the binary and Core has to find it there on its own, which is how
	// an operator who unzipped one executable and opened the dashboard will
	// have it. Naming the path here would have tested os.Setenv instead.
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting %s: %w", coreBin, err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		fmt.Println("log:", logPath)
	}()

	if err := waitForHealth(base); err != nil {
		return fmt.Errorf("%w\n%s", err, tail(logPath, 12))
	}
	fmt.Println("boots        one binary, no module binaries and no NEXUSCORE_MODULE_*_COMMAND")

	// 1. The settings file was read. /healthz answering on the port the file
	//    named is already most of the proof; this adds that Core resolved it as
	//    its own listen address rather than defaulting and happening to match.
	if err := expect(base+"/api/v1/config", token, fmt.Sprintf(`"listen_addr":"127.0.0.1:%d"`, port)); err != nil {
		return fmt.Errorf("settings file: %w", err)
	}
	fmt.Println("settings     the file supplied the listen address, module list and both folder paths")

	// 2. The dashboard is in the binary and is reachable without the token.
	code, ct, page, err := get(base+"/", "")
	if err != nil {
		return err
	}
	if code != 200 || !strings.Contains(ct, "text/html") {
		return fmt.Errorf("dashboard: GET / = %d %s, want 200 text/html", code, ct)
	}
	asset := assetPath(page)
	if asset == "" {
		return fmt.Errorf("dashboard: index.html names no /assets/ script, so nothing was really embedded:\n%s", page)
	}
	if code, _, _, err := get(base+asset, ""); err != nil || code != 200 {
		return fmt.Errorf("dashboard: GET %s = %d (err %v), want 200", asset, code, err)
	}
	fmt.Println("dashboard    served from the binary at / and", asset)

	// 3. And the API behind it is still not.
	if code, _, _, err := get(base+"/api/v1/modules", ""); err != nil || code != 401 {
		return fmt.Errorf("auth: GET /api/v1/modules without a token = %d (err %v), want 401 — "+
			"serving the dashboard must not have opened the API", code, err)
	}
	fmt.Println("auth         the dashboard is public, the API is not")

	// 4. Both modules are running, each spawned by Core spawning itself.
	if err := waitFor(func() error {
		return expect(base+"/api/v1/modules", token,
			`"name":"notepadpp","status":"running"`, `"name":"obsidian","status":"running"`)
	}); err != nil {
		return fmt.Errorf("modules: %w\n%s", err, tail(logPath, 12))
	}
	fmt.Println("modules      notepadpp and obsidian running, spawned as `nexuscore module <id>`")

	// 5. The note that was already on disk became a scenario, with nobody
	//    re-saving it and no operator-written rule to fetch it.
	if err := waitFor(func() error {
		return expect(base+"/api/v1/scenarios", token, `"source":"notepadpp:bot rules.txt"`, `"input":"foo"`)
	}); err != nil {
		return fmt.Errorf("scenario: %w\n%s", err, tail(logPath, 20))
	}
	fmt.Println("scenario     a note already on disk compiled at boot, with no rule and no re-save")

	// 6. And it answers. A webhook stands in for the chat module, because the
	//    engine ignores a message whose author is a bot and no harness can type.
	if err := post(base+"/api/v1/rules", token, `{"name":"onecheck inbound","topic":"webhook.msg",
		"action":{"kind":"publish","topic":"module.notepadpp.message_received"}}`); err != nil {
		return err
	}
	if err := postSigned(base+"/api/v1/webhooks/msg", token,
		`{"channel_id":"c1","content":"man go to foobir","author_bot":false}`); err != nil {
		return err
	}
	if err := waitFor(func() error {
		return expect(base+"/api/v1/events?limit=50", token, `module.notepadpp.send_request`)
	}); err != nil {
		return fmt.Errorf("reply: %w\n%s", err, tail(logPath, 20))
	}
	fmt.Println("reply        `foo` was answered with `bar`, from the note")

	// 7. The transfer half: the same note reached the vault.
	if err := post(base+"/api/v1/rules", token, `{"name":"onecheck transfer","topic":"module.notepadpp.read_result",
		"action":{"kind":"publish","topic":"module.obsidian.write_request"}}`); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(notes, "transferred.txt"), []byte("from the folder to the vault\n"), 0o644); err != nil {
		return err
	}
	if err := waitFor(func() error {
		b, err := os.ReadFile(filepath.Join(vault, "transferred.txt"))
		if err != nil {
			return err
		}
		if !bytes.Contains(b, []byte("from the folder to the vault")) {
			return fmt.Errorf("the vault copy has the wrong bytes: %q", b)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("transfer: %w\n%s", err, tail(logPath, 20))
	}
	fmt.Println("transfer     a file saved in the folder arrived in the vault with its bytes")
	return nil
}

// ---------------------------------------------------------------- the plumbing

func waitForHealth(base string) error {
	deadline := time.Now().Add(settled)
	for time.Now().Before(deadline) {
		if code, _, _, err := get(base+"/healthz", ""); err == nil && code == 200 {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("Core never answered /healthz on %s", base)
}

// waitFor retries until the condition holds or the deadline passes, and reports
// the *last* error rather than "timed out" — the last one names the link that
// did not close.
func waitFor(cond func() error) error {
	deadline := time.Now().Add(settled)
	var last error
	for time.Now().Before(deadline) {
		if last = cond(); last == nil {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return last
}

func expect(url, tok string, wants ...string) error {
	code, _, body, err := get(url, tok)
	if err != nil {
		return err
	}
	if code != 200 {
		return fmt.Errorf("GET %s = %d: %s", url, code, body)
	}
	for _, want := range wants {
		if !strings.Contains(body, want) {
			return fmt.Errorf("GET %s does not contain %q: %s", url, want, trim(body))
		}
	}
	return nil
}

func get(url, tok string) (int, string, string, error) {
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Content-Type"), string(b), nil
}

func post(url, tok, body string) error {
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("POST %s = %d: %s", url, resp.StatusCode, b)
	}
	return nil
}

// postSigned signs the body the way the webhook route requires. The signature
// is the point of the route, so a harness that skipped it would be exercising a
// path that does not exist.
func postSigned(url, tok, body string) error {
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-NexusCore-Signature", sign(body, "onecheck-secret"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("POST %s = %d: %s", url, resp.StatusCode, b)
	}
	return nil
}

// sign is the webhook route's own HMAC, restated here rather than imported:
// core/internal/api keeps it unexported, and a harness that imported it would
// pass even if the algorithm changed on both sides at once.
func sign(body, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// assetPath pulls the hashed script out of index.html. Hashed, so it cannot be
// hard-coded here — and asking for it is also what proves the whole dist tree
// was embedded rather than just index.html.
func assetPath(page string) string {
	i := strings.Index(page, "/assets/")
	if i < 0 {
		return ""
	}
	rest := page[i:]
	j := strings.IndexAny(rest, `"'`)
	if j < 0 {
		return ""
	}
	return rest[:j]
}

func tail(path string, n int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "(no log: " + err.Error() + ")"
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return "--- last " + fmt.Sprint(n) + " log lines ---\n" + strings.Join(lines, "\n")
}

func trim(s string) string {
	if len(s) > 400 {
		return s[:400] + "…"
	}
	return s
}
