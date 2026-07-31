package pgstore

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	coresync "nexuscore/core/internal/sync"
)

// Sync Manager support: the database half of core/internal/sync (Plan M,
// docs/ARCHITECTURE.md §7).
//
// It lives here for the reason rules.go, schedules.go and tasks.go do — this is
// the package with a driver — but it is a different *kind* of thing from those
// three, and the difference is worth stating. They persist application data.
// This one issues DDL: CREATE PUBLICATION and CREATE SUBSCRIPTION, statements
// that change how the server itself behaves and that an operator would normally
// expect to write by hand.
//
// That is why none of it happens unless NEXUSCORE_SYNC_ENABLED is set, why the
// exact statements are written out in
// deploy/migrations/0006_module_records_sync.sql so what a running Core did is
// reproducible and reviewable, and why Store.Open still does not run migrations
// — the table this replicates is the operator's to create, and only the
// replication of it is Core's.

var _ coresync.Applier = (*Store)(nil) // compile-time check: Store satisfies the Sync Manager's Applier

// LogicalReplicationReady reports whether this server can actually do logical
// replication.
//
// It exists because the failure it catches is silent. CREATE PUBLICATION
// succeeds on a server running wal_level = replica: the catalog row appears,
// nothing errors, and the publication then streams nothing to anybody, forever.
// A subscriber shows a subscription that is enabled and a table that never
// changes. Checking one setting at startup turns that into a boot error naming
// the setting and the fact that changing it needs a restart of PostgreSQL, not
// of Core.
func (s *Store) LogicalReplicationReady(ctx context.Context) error {
	var walLevel string
	if err := s.db.QueryRowContext(ctx, `SHOW wal_level`).Scan(&walLevel); err != nil {
		return fmt.Errorf("pgstore: reading wal_level: %w", err)
	}
	if walLevel != "logical" {
		return fmt.Errorf(
			"pgstore: this server has wal_level = %q, so logical replication cannot work: "+
				"set wal_level = logical in postgresql.conf and restart PostgreSQL "+
				"(deploy/docker-compose.dev.yml already does)", walLevel)
	}

	// The sync_scope column, checked separately from the table. A subscriber
	// missing it does not fail at boot — it fails in its apply worker, whose
	// errors only ever reach the PostgreSQL log, so the visible symptom is a
	// table that stays empty. Naming the migration here is the difference
	// between a five-second fix and an afternoon.
	var hasScope bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (
		   SELECT 1 FROM information_schema.columns
		   WHERE table_name = 'module_records' AND column_name = 'sync_scope')`,
	).Scan(&hasScope); err != nil {
		return fmt.Errorf("pgstore: checking module_records.sync_scope: %w", err)
	}
	if !hasScope {
		return fmt.Errorf(
			"pgstore: module_records has no sync_scope column — run " +
				"deploy/migrations/0006_module_records_sync.sql against this database " +
				"(and against every peer's, publisher and subscriber alike)")
	}
	return nil
}

// EnsurePublications makes this database's publications match pubs exactly:
// creating what is missing, dropping what is no longer wanted.
//
// Dropping is the half that is easy to leave out and wrong to. A publication is
// created from NEXUSCORE_MODULES, so removing a module from that list has to
// remove its publication too — otherwise this node goes on offering a module it
// no longer runs, a subscriber goes on asking for it, and the rows simply stop
// arriving with nothing anywhere saying why. Only names under this package's
// own prefix are considered, so a publication some other system created on the
// same database is never touched.
func (s *Store) EnsurePublications(ctx context.Context, pubs []coresync.Publication) (created, dropped []string, err error) {
	existing, err := s.ownPublications(ctx)
	if err != nil {
		return nil, nil, err
	}
	have := make(map[string]bool, len(existing))
	for _, e := range existing {
		have[e] = true
	}

	want := make(map[string]bool, len(pubs))
	for _, p := range pubs {
		want[p.Name] = true
		if have[p.Name] {
			continue
		}
		if _, err := s.db.ExecContext(ctx, p.DDL()); err != nil {
			return created, dropped, fmt.Errorf("pgstore: %s: %w", p.DDL(), err)
		}
		created = append(created, p.Name)
	}

	for _, e := range existing {
		if want[e] {
			continue
		}
		if _, err := s.db.ExecContext(ctx, (coresync.Publication{Name: e}).DropDDL()); err != nil {
			return created, dropped, fmt.Errorf("pgstore: dropping publication %s: %w", e, err)
		}
		dropped = append(dropped, e)
	}
	return created, dropped, nil
}

// PeerPublications lists the sync publications on the peer at conninfo.
//
// This is the only call in Core that opens a connection to another machine, and
// it is worth being precise about what it is and is not. It is a plain SELECT
// against the peer's catalog — no protocol, no handshake, no state left behind
// — and it exists because a subscription must not name a publication that does
// not exist: PostgreSQL creates such a subscription with only a WARNING and
// then kills its apply worker on the first START_REPLICATION, taking that
// peer's whole stream down with it. Asking first is what makes "the modules
// this node runs" a safe list to subscribe by.
//
// The replication itself is not this connection. That one is made by the local
// PostgreSQL server to the peer's, on the same conninfo, and Core is not part
// of it.
func (s *Store) PeerPublications(ctx context.Context, conninfo string) ([]string, error) {
	peer, err := sql.Open("postgres", conninfo)
	if err != nil {
		return nil, fmt.Errorf("pgstore: peer connection: %w", err)
	}
	defer peer.Close()
	// One connection, used once and closed. A pool here would keep an idle
	// connection open to every peer for the life of the process, to do
	// something that happens once at startup.
	peer.SetMaxOpenConns(1)

	rows, err := peer.QueryContext(ctx, publicationQuery)
	if err != nil {
		return nil, fmt.Errorf("pgstore: listing peer publications: %w", err)
	}
	defer rows.Close()
	return scanNames(rows, "peer publications")
}

// SubscriptionPublications returns an existing subscription's publication list,
// and whether the subscription exists.
//
// pg_subscription is readable only by a superuser; pg_stat_subscription is not,
// but it does not carry the publication list. Reading the catalog is what makes
// the idempotency check possible, so a Core that cannot read it says so here
// rather than re-creating every subscription on every restart.
func (s *Store) SubscriptionPublications(ctx context.Context, name string) ([]string, bool, error) {
	var pubs []string
	err := s.db.QueryRowContext(ctx,
		`SELECT subpublications FROM pg_subscription
		 WHERE subname = $1 AND subdbid = (SELECT oid FROM pg_database WHERE datname = current_database())`,
		name,
	).Scan(pqStringArray{&pubs})
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("pgstore: reading subscription %s: %w", name, err)
	}
	return pubs, true, nil
}

// CreateSubscription creates one. It is not wrapped in a transaction because
// PostgreSQL refuses CREATE SUBSCRIPTION inside one when it creates a slot,
// which it does here.
func (s *Store) CreateSubscription(ctx context.Context, name, conninfo string, pubs []string) error {
	if _, err := s.db.ExecContext(ctx, coresync.CreateSubscriptionDDL(name, conninfo, pubs)); err != nil {
		// The statement is not in the error: it carries the connection string,
		// which can carry a password. The name, the publications and the
		// server's own message are enough to act on.
		return fmt.Errorf("pgstore: creating subscription %s to %v: %w", name, pubs, err)
	}
	return nil
}

// DropSubscription removes one, and with it the replication slot it holds on
// the peer. That second part is why a peer has to be reachable to drop cleanly:
// a slot orphaned on an unreachable publisher pins WAL on that publisher
// indefinitely, which is the failure that fills a disk. The error says so.
func (s *Store) DropSubscription(ctx context.Context, name string) error {
	if _, err := s.db.ExecContext(ctx, coresync.DropSubscriptionDDL(name)); err != nil {
		return fmt.Errorf(
			"pgstore: dropping subscription %s (if the peer is unreachable, disassociate "+
				"the slot with ALTER SUBSCRIPTION %s SET (slot_name = NONE) first, then drop "+
				"the slot on the peer by hand — an orphaned slot holds the peer's WAL forever): %w",
			name, name, err)
	}
	return nil
}

// publicationQuery lists this package's publications and nothing else. The
// prefix is matched with an explicit ESCAPE so the underscores in it are
// literal rather than LIKE's single-character wildcard — without it,
// "nexuscore_sync_%" also matches a publication called "nexuscoreXsyncY...",
// which is unlikely but is the kind of thing that is only unlikely until it is
// not.
const publicationQuery = `SELECT pubname FROM pg_publication WHERE pubname LIKE 'nexuscore\_sync\_%' ESCAPE '\' ORDER BY pubname`

func (s *Store) ownPublications(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, publicationQuery)
	if err != nil {
		return nil, fmt.Errorf("pgstore: listing publications: %w", err)
	}
	defer rows.Close()
	return scanNames(rows, "publications")
}

func scanNames(rows *sql.Rows, what string) ([]string, error) {
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("pgstore: scan %s: %w", what, err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pgstore: %s: %w", what, err)
	}
	return out, nil
}

// pqStringArray scans a PostgreSQL name[] into a []string.
//
// lib/pq ships pq.StringArray for exactly this, and it is not used because
// nothing else in this package imports a pq type: the driver is registered by
// blank import and reached only through database/sql, which is what makes
// "swapping the driver later touches only this package" true rather than
// aspirational (see the package comment). Parsing one array literal is a
// smaller price than a pq type in a struct field.
type pqStringArray struct{ dest *[]string }

func (a pqStringArray) Scan(src any) error {
	var raw string
	switch v := src.(type) {
	case nil:
		*a.dest = nil
		return nil
	case string:
		raw = v
	case []byte:
		raw = string(v)
	default:
		return fmt.Errorf("pgstore: cannot scan %T as a name[]", src)
	}

	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "{") || !strings.HasSuffix(raw, "}") {
		return fmt.Errorf("pgstore: %q is not an array literal", raw)
	}
	raw = raw[1 : len(raw)-1]
	if raw == "" {
		*a.dest = nil
		return nil
	}

	// Publication names are identifiers this package generated, so they hold
	// no comma and no quote — but the literal may still quote them, and a
	// parser that assumed otherwise would be relying on a promise made
	// somewhere else.
	var out []string
	var cur strings.Builder
	inQuotes, escaped := false, false
	for _, r := range raw {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case r == '\\':
			escaped = true
		case r == '"':
			inQuotes = !inQuotes
		case r == ',' && !inQuotes:
			out = append(out, cur.String())
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	out = append(out, cur.String())
	*a.dest = out
	return nil
}
