// Package migrations is deploy/migrations/*.sql, embedded, so a deployed
// binary carries its own schema and does not need this repository unpacked
// beside it.
//
// # Why the package is declared here rather than holding copies
//
// go:embed cannot reach outside its own package directory, which is the reason
// docs/KNOWN_BUGS.md KB-16 gave for not building a migration runner: the SQL
// would have to be *copied* into the Go tree, with deploy/migrations/ kept for
// docker compose, and "two copies that will drift unless a test asserts they
// are byte-identical" is a real cost.
//
// Declaring the package where the files already live removes the choice. The
// directory docker-entrypoint-initdb.d mounts and the directory the binary
// embeds are one directory, so there is no drift to detect and no equality test
// to keep honest. It costs one go.mod and one line in go.work.
//
// The postgres image ignores this file. Its entrypoint runs *.sql, *.sh and the
// compressed .sql variants and skips everything else, so a .go file sitting in
// the mounted directory is inert — verified against the image's own
// docker-entrypoint.sh, not assumed.
package migrations

import "embed"

// FS holds every migration, named as on disk, so callers sort by filename and
// get 0001 before 0002. Applying them is pgstore.Migrate's job: this package
// deliberately knows nothing about databases, which is what keeps deploy/ free
// of a driver dependency.
//
//go:embed *.sql
var FS embed.FS
