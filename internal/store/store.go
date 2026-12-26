// Package store keeps runs, markers and findings in PostgreSQL. No other package touches
// the tables.
package store

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vtalla-hq/borderline/internal/model"
	"github.com/vtalla-hq/borderline/internal/people"
)

// LateWindow is how far back a run looks for older runs' values, so that data sent hours
// later by a batch job is still recognised.
const LateWindow = 7 * 24 * time.Hour

var (
	// ErrDuplicate means the ID was already stored.
	ErrDuplicate = errors.New("already stored")
	// ErrNotFound means there is no such run.
	ErrNotFound = errors.New("no such run")
)

// Keys for PostgreSQL advisory locks. Any fixed numbers will do.
const (
	migrateLock = 7_201_001
	slotLock    = 7_201_002
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store is a PostgreSQL connection pool.
type Store struct{ pool *pgxpool.Pool }

// Open connects and brings the schema up to date.
func Open(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	s := &Store{pool}
	if err := s.migrate(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("database: %w", err)
	}
	return s, nil
}

// Close releases the connections.
func (s *Store) Close() { s.pool.Close() }

func (s *Store) migrate(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Two processes may start at the same time.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, migrateLock); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
			return err
		}
		files, err := fs.Glob(migrations, "migrations/*.sql") // sorted by name
		if err != nil {
			return err
		}
		for _, f := range files {
			tag, err := tx.Exec(ctx, `INSERT INTO schema_migrations (name) VALUES ($1) ON CONFLICT DO NOTHING`, f)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			sql, err := migrations.ReadFile(f)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return fmt.Errorf("%s: %w", f, err)
			}
		}
		return nil
	})
}

// CreateRun picks the slot used longest ago, makes the people and stores their markers.
func (s *Store) CreateRun(ctx context.Context, namespace, matcher string, count int) (people.File, error) {
	var file people.File
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, slotLock); err != nil {
			return err
		}
		var slot int
		if err := tx.QueryRow(ctx, `
			SELECT s FROM generate_series(0, $1 - 1) AS s LEFT JOIN runs ON runs.slot = s
			GROUP BY s ORDER BY max(runs.started_at) NULLS FIRST, s LIMIT 1`, people.Slots).Scan(&slot); err != nil {
			return err
		}
		id, err := people.NewRunID(slot)
		if err != nil {
			return err
		}
		if file, err = people.Generate(id, count); err != nil {
			return err
		}
		// clock_timestamp, because now() is when this transaction began, before it waited
		// for the lock. That would let two runs be ordered wrongly.
		if _, err := tx.Exec(ctx, `INSERT INTO runs (id, slot, namespace, matcher, started_at) VALUES ($1, $2, $3, $4, clock_timestamp())`,
			id, slot, namespace, matcher); err != nil {
			return err
		}
		for _, m := range file.Markers() {
			if _, err := tx.Exec(ctx, `INSERT INTO markers (run_id, person_id, field, value, forms) VALUES ($1, $2, $3, $4, $5)`,
				m.RunID, m.PersonID, string(m.Field), m.Value, m.Forms); err != nil {
				return err
			}
		}
		return nil
	})
	return file, err
}

// Markers returns what a run should look for: its own values, and those of runs started in
// the same namespace within LateWindow. If a slot was reused, the newest run owns the values.
func (s *Store) Markers(ctx context.Context, runID string) ([]people.Marker, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.run_id, m.person_id, m.field, m.value, m.forms
		FROM (
			SELECT DISTINCT ON (r.slot) r.id, r.started_at
			FROM runs r JOIN runs cur ON cur.id = $1
			WHERE r.namespace = cur.namespace AND r.started_at <= cur.started_at
			  AND r.started_at > cur.started_at - $2::interval
			ORDER BY r.slot, r.started_at DESC
		) recent JOIN markers m ON m.run_id = recent.id
		ORDER BY recent.started_at DESC, m.person_id, m.field`, runID, LateWindow)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (people.Marker, error) {
		var m people.Marker
		err := row.Scan(&m.RunID, &m.PersonID, &m.Field, &m.Value, &m.Forms)
		return m, err
	})
}

// FinishRun ends a run with status finished or failed.
func (s *Store) FinishRun(ctx context.Context, runID, status string) error {
	_, err := s.pool.Exec(ctx, `UPDATE runs SET status = $2, finished_at = clock_timestamp() WHERE id = $1`, runID, status)
	return err
}

// SaveSensor records that a sensor is alive and how many events it has lost.
func (s *Store) SaveSensor(ctx context.Context, runID, kind, instance string, dropped int64) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO sensors (run_id, kind, instance, dropped_events) VALUES ($1, $2, $3, $4)
		ON CONFLICT (run_id, kind, instance) DO UPDATE
		SET dropped_events = GREATEST(sensors.dropped_events, excluded.dropped_events), last_seen = now()`,
		runID, kind, instance, dropped)
	return err
}

// Capture is one request that was read, with what was found in it. In Findings and
// Unreadable, the source, destination and capture ID are taken from the capture.
type Capture struct {
	ID          string
	RunID       string
	Source      model.Source
	Destination model.Destination
	Method      string
	Path        string
	BodyBytes   int64
	StartedAt   time.Time
	Findings    []model.Finding
	Unreadable  []model.Unreadable
}

// SaveCapture stores a capture and everything found in it, or nothing at all. It returns
// how many findings were stored.
func (s *Store) SaveCapture(ctx context.Context, c Capture) (int, error) {
	stored := 0
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		dest, err := saveDestination(ctx, tx, c.RunID, c.Destination)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO captures (id, run_id, destination_id, source_namespace, source_workload, source_pod, source_ip,
				method, path, body_bytes, started_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			c.ID, c.RunID, dest, c.Source.Namespace, c.Source.Workload, c.Source.Pod, c.Source.IP,
			c.Method, c.Path, c.BodyBytes, c.StartedAt); err != nil {
			return err
		}
		for _, f := range c.Findings {
			// A repeated header can hold the same value twice; that is one finding.
			tag, err := tx.Exec(ctx, `
				INSERT INTO findings (id, run_id, capture_id, marker_run_id, person_id, field, fingerprint, part, header,
					steps, byte_offset, excerpt, joined_with)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::text[]::uuid[])
				ON CONFLICT (capture_id, marker_run_id, person_id, field, part, header, steps) DO NOTHING`,
				f.ID, c.RunID, c.ID, f.Marker.RunID, f.Marker.PersonID, f.Field, f.Fingerprint, f.Evidence.Part, f.Evidence.Header,
				list(f.Evidence.Steps), f.Evidence.Offset, f.Evidence.Excerpt, list(f.Evidence.JoinedWith))
			if err != nil {
				return err
			}
			stored += int(tag.RowsAffected())
		}
		for _, u := range c.Unreadable {
			if err := insertUnreadable(ctx, tx, c.RunID, dest, &c.ID, nil, c.Source, u); err != nil {
				return err
			}
		}
		return nil
	})
	return stored, duplicate(err)
}

// Connection is one outbound connection seen by eBPF.
type Connection struct {
	ID          string
	RunID       string
	Source      model.Source
	Destination model.Destination
	Protocol    string // tcp or udp
	Route       string // proxy, cluster or direct
	StartedAt   time.Time
}

// SaveConnection stores a connection. If unreadable is not nil it is stored with it.
func (s *Store) SaveConnection(ctx context.Context, c Connection, unreadable *model.Unreadable) error {
	return duplicate(pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		dest, err := saveDestination(ctx, tx, c.RunID, c.Destination)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO connections (id, run_id, destination_id, source_namespace, source_workload, source_pod, source_ip,
				protocol, route, started_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
			c.ID, c.RunID, dest, c.Source.Namespace, c.Source.Workload, c.Source.Pod, c.Source.IP,
			c.Protocol, c.Route, c.StartedAt); err != nil {
			return err
		}
		if unreadable == nil {
			return nil
		}
		return insertUnreadable(ctx, tx, c.RunID, dest, nil, &c.ID, c.Source, *unreadable)
	}))
}

// SaveUnreadable stores traffic that a sensor could not read.
func (s *Store) SaveUnreadable(ctx context.Context, runID string, u model.Unreadable) error {
	return duplicate(pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		dest, err := saveDestination(ctx, tx, runID, u.Destination)
		if err != nil {
			return err
		}
		return insertUnreadable(ctx, tx, runID, dest, nil, nil, u.Source, u)
	}))
}

func insertUnreadable(ctx context.Context, tx pgx.Tx, runID string, dest int64, captureID, connectionID *string, src model.Source, u model.Unreadable) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO unreadable (id, run_id, destination_id, capture_id, connection_id, source_namespace, source_workload,
			source_pod, source_ip, reason, detail, seen_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		u.ID, runID, dest, captureID, connectionID, src.Namespace, src.Workload, src.Pod, src.IP, u.Reason, u.Detail, u.SeenAt)
	return err
}

func saveDestination(ctx context.Context, tx pgx.Tx, runID string, d model.Destination) (int64, error) {
	evidence, err := json.Marshal(d.Location.Evidence)
	if err != nil {
		return 0, err
	}
	var id int64
	// The do-nothing-looking update makes RETURNING give the existing row's ID.
	err = tx.QueryRow(ctx, `
		INSERT INTO destinations (run_id, host, ip, port, vendor, country, region, left_quebec, left_quebec_grade,
			left_canada, left_canada_grade, evidence)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (run_id, host, ip, port) DO UPDATE SET host = excluded.host
		RETURNING id`,
		runID, d.Host, d.IP, d.Port, d.Vendor, d.Location.Country, d.Location.Region,
		string(d.Location.LeftQuebec.Answer), string(d.Location.LeftQuebec.Grade),
		string(d.Location.LeftCanada.Answer), string(d.Location.LeftCanada.Grade), evidence).Scan(&id)
	return id, err
}

// Report builds the report for a run from one consistent view of the database.
func (s *Store) Report(ctx context.Context, runID string) (model.Report, error) {
	var (
		run        model.Run
		cov        model.Coverage
		findings   []model.Finding
		unreadable []model.Unreadable
	)
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	err := pgx.BeginTxFunc(ctx, s.pool, opts, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT id, namespace, matcher, status, started_at, finished_at FROM runs WHERE id = $1`, runID).
			Scan(&run.ID, &run.Namespace, &run.Matcher, &run.Status, &run.StartedAt, &run.FinishedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: %s", ErrNotFound, runID)
		}
		if err != nil {
			return err
		}
		run.StartedAt = run.StartedAt.UTC()
		if run.FinishedAt != nil {
			t := run.FinishedAt.UTC()
			run.FinishedAt = &t
		}

		if err := tx.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM captures WHERE run_id = $1),
			       (SELECT coalesce(sum(body_bytes), 0)::bigint FROM captures WHERE run_id = $1),
			       (SELECT count(*) FROM connections WHERE run_id = $1),
			       (SELECT count(*) FROM connections WHERE run_id = $1 AND route = 'direct'),
			       (SELECT coalesce(sum(dropped_events), 0)::bigint FROM sensors WHERE run_id = $1),
			       (SELECT count(*) FROM sensors WHERE run_id = $1 AND kind = 'proxy'),
			       (SELECT count(*) FROM sensors WHERE run_id = $1 AND kind = 'ebpf')`, runID).
			Scan(&cov.Captures, &cov.BodyBytes, &cov.Connections, &cov.DirectConnections, &cov.DroppedEvents,
				&cov.ProxySensors, &cov.EBPFSensors); err != nil {
			return err
		}

		rows, err := tx.Query(ctx, `
			SELECT f.id::text, f.fingerprint, f.field, f.marker_run_id, f.person_id, m.value,
			       c.id::text, c.method, c.path, f.part, f.header, f.steps, f.byte_offset, f.excerpt, f.joined_with::text[], f.found_at,
			       c.source_namespace, c.source_workload, c.source_pod, c.source_ip, `+destinationColumns+`
			FROM findings f
			JOIN captures c ON c.id = f.capture_id
			JOIN destinations d ON d.id = c.destination_id
			JOIN markers m ON (m.run_id, m.person_id, m.field) = (f.marker_run_id, f.person_id, f.field)
			WHERE f.run_id = $1 ORDER BY f.found_at, f.id`, runID)
		if err != nil {
			return err
		}
		findings, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.Finding, error) {
			var f model.Finding
			e := &f.Evidence
			err := scan(row, &f.Destination, &f.ID, &f.Fingerprint, &f.Field, &f.Marker.RunID, &f.Marker.PersonID, &f.Marker.Value,
				&e.CaptureID, &e.Method, &e.Path, &e.Part, &e.Header, &e.Steps, &e.Offset, &e.Excerpt, &e.JoinedWith, &f.FoundAt,
				&f.Source.Namespace, &f.Source.Workload, &f.Source.Pod, &f.Source.IP)
			f.FoundAt = f.FoundAt.UTC()
			return f, err
		})
		if err != nil {
			return err
		}

		rows, err = tx.Query(ctx, `
			SELECT u.id::text, u.source_namespace, u.source_workload, u.source_pod, u.source_ip, u.reason, u.detail,
			       coalesce(u.capture_id::text, ''), u.seen_at, `+destinationColumns+`
			FROM unreadable u JOIN destinations d ON d.id = u.destination_id
			WHERE u.run_id = $1 ORDER BY u.seen_at, u.id`, runID)
		if err != nil {
			return err
		}
		unreadable, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.Unreadable, error) {
			var u model.Unreadable
			err := scan(row, &u.Destination, &u.ID, &u.Source.Namespace, &u.Source.Workload, &u.Source.Pod, &u.Source.IP,
				&u.Reason, &u.Detail, &u.CaptureID, &u.SeenAt)
			u.SeenAt = u.SeenAt.UTC()
			return u, err
		})
		return err
	})
	if err != nil {
		return model.Report{}, err
	}
	return model.NewReport(time.Now(), run, cov, findings, unreadable), nil
}

const destinationColumns = `d.host, d.ip, d.port, d.vendor, d.country, d.region, d.left_quebec, d.left_quebec_grade,
	d.left_canada, d.left_canada_grade, d.evidence`

// scan reads the given columns followed by destinationColumns.
func scan(row pgx.CollectableRow, d *model.Destination, into ...any) error {
	l := &d.Location
	return row.Scan(append(into, &d.Host, &d.IP, &d.Port, &d.Vendor, &l.Country, &l.Region,
		&l.LeftQuebec.Answer, &l.LeftQuebec.Grade, &l.LeftCanada.Answer, &l.LeftCanada.Grade, &l.Evidence)...)
}

// list keeps a nil slice from becoming NULL.
func list(s []string) []string { return append([]string{}, s...) }

func duplicate(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" { // unique_violation
		return ErrDuplicate
	}
	return err
}
