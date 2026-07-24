# core/internal/secrets

Backend-agnostic credential storage for NexusCore. See the package doc
comment in `secrets.go` for the full design; this file is setup notes.

## Wiring

Already wired into `main.go` — every module's `Deps.Secrets` is a working
`secrets.Store` if a backend is available, or a `secrets.Unavailable(err)`
stub (every call returns `err`) if not. The base Core (just `echomodule`)
runs fine either way; a module that actually calls `Deps.Secrets.Get(...)`
will get a clear error instead of a nil-pointer panic if secrets aren't
configured.

```go
token, err := deps.Secrets.Get(ctx, "discord.bot_token")
```

## Headless server setup

On Windows and desktop Linux this transparently uses the OS keyring. On a
headless Linux server/VPS with no Secret Service provider, generate a key
and set it before starting NexusCore:

```bash
openssl rand -base64 32          # save this
export NEXUSCORE_SECRETS_KEY="<paste it here>"
```

## If you hit a `golang.org/x/sys` resolution error

Only comes up in network-restricted environments (this package was built
and verified in exactly one). The fix already applied in `core/go.mod`:

```
replace golang.org/x/sys => github.com/golang/sys v0.27.0
```

Harmless to leave in permanently even on an unrestricted machine —
`github.com/golang/sys` is the same code `golang.org/x/sys` resolves to
either way.

## Verification status

`gofmt`, `go vet`, and `go build` (both `GOOS=linux` and `GOOS=windows`)
all pass as part of the full `core` module. `KeyringStore` needs a real OS
keyring to test, which the sandbox this was built in doesn't have —
verify that specific path manually on an actual Windows/Linux desktop
session. `FileStore` and the `New`/`Unavailable` fallback logic were
exercised directly (round-trip, wrong-key, missing-key, and the
no-keyring-available startup path all confirmed).
