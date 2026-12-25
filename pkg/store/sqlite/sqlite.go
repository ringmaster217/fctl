// Package sqlite is the local run store: a SQLite database in WAL mode
// (modernc.org/sqlite, pure Go) with migrations embedded in the binary, and
// artifact files under runs/<id>/ next to it.
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/ringmaster217/fctl/internal/fsperm"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/store"
)

//go:embed migrations/*.sql
var migrations embed.FS

// DBFile is the database's file name inside the state directory.
const DBFile = "fctl.db"

// Store implements store.Store.
type Store struct {
	dir string
	db  *sql.DB
	// Now stamps recovered runs; nil means time.Now.
	Now func() time.Time

	mu      sync.Mutex
	maskers map[string]*secrets.Masker
	locks   map[string]*os.File
}

var _ store.Store = (*Store)(nil)

// Open opens (creating if needed) the store in dir and applies migrations.
// Everything in dir is kept owner-only: Open repairs looser modes with a
// warning (fsperm), and creates the database file 0600 before SQLite opens
// it, which gives its WAL and shared-memory files the same mode.
func Open(ctx context.Context, dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "runs"), 0o700); err != nil {
		return nil, err
	}
	if f, err := os.OpenFile(filepath.Join(dir, DBFile), os.O_CREATE|os.O_RDONLY, 0o600); err == nil {
		_ = f.Close()
	}
	if err := fsperm.FixTree(dir); err != nil {
		return nil, fmt.Errorf("checking the permissions of %s: %w", dir, err)
	}
	// Transactions read then write (the next pass number, appended event
	// sequence numbers), so they start IMMEDIATE: a deferred one that
	// upgrades to a write lock while another connection writes fails with
	// SQLITE_BUSY at once instead of waiting out busy_timeout, which broke
	// concurrent trials (fctl bench run --jobs).
	dsn := "file:" + filepath.Join(dir, DBFile) +
		"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, db: db, maskers: map[string]*secrets.Masker{}, locks: map[string]*os.File{}}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		if strings.Contains(err.Error(), "database is locked") || strings.Contains(err.Error(), "SQLITE_BUSY") {
			return nil, fault.New(fault.StateLocked,
				"Another fctl process is writing to "+dir+". Wait for it to finish; if none is running, check that nothing else has "+DBFile+" open.",
				fmt.Errorf("the state directory %s is locked: %w", dir, err))
		}
		return nil, err
	}
	return s, nil
}

// Dir returns the state directory.
func (s *Store) Dir() string { return s.dir }

// migrate applies every embedded migration newer than PRAGMA user_version,
// each in its own transaction.
func (s *Store) migrate(ctx context.Context) error {
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	slices.Sort(names)
	var current int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return fmt.Errorf("reading the store's schema version: %w", err)
	}
	if current > len(names) {
		return fmt.Errorf("the run store in %s has schema version %d, newer than this fctl understands (%d); upgrade fctl", s.dir, current, len(names))
	}
	for i := current; i < len(names); i++ {
		b, err := migrations.ReadFile(names[i])
		if err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(b)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("applying %s: %w", names[i], err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(i+1)); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// SchemaVersion returns the applied migration count.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v)
	return v, err
}

// Close implements store.Store. Locks held by this process are released.
func (s *Store) Close() error {
	s.mu.Lock()
	for id, f := range s.locks {
		_ = f.Close()
		delete(s.locks, id)
	}
	s.mu.Unlock()
	return s.db.Close()
}

// RegisterSecrets implements store.Store.
func (s *Store) RegisterSecrets(runID string, m *secrets.Masker) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.maskers[runID] = m
}

func (s *Store) masker(runID string) *secrets.Masker {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maskers[runID]
}

const timeFmt = time.RFC3339Nano

func fmtTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(timeFmt)
}

func (s *Store) encode(r *store.Run) ([]byte, error) {
	c := *r
	if m := s.masker(r.ID); !m.Empty() {
		c.Mask(m.String)
	}
	return json.Marshal(&c)
}

// CreateRun implements store.Store.
func (s *Store) CreateRun(ctx context.Context, r *store.Run) error {
	if !events.ValidRunID(r.ID) {
		return fmt.Errorf("store: invalid run ID %q", r.ID)
	}
	rec, err := s.encode(r)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO runs (id, factory, worker, status, mode, started_at, ended_at, record, bench_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Factory, r.Worker, string(r.Status), r.Mode, fmtTime(r.StartedAt), fmtTime(r.EndedAt), string(rec), benchID(r))
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("%w: %s", store.ErrExists, r.ID)
	}
	return err
}

// UpdateRun implements store.Store.
func (s *Store) UpdateRun(ctx context.Context, r *store.Run) error {
	rec, err := s.encode(r)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE runs SET factory = ?, worker = ?, status = ?, mode = ?, started_at = ?, ended_at = ?, record = ?, bench_id = ? WHERE id = ?`,
		r.Factory, r.Worker, string(r.Status), r.Mode, fmtTime(r.StartedAt), fmtTime(r.EndedAt), string(rec), benchID(r), r.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: %s", store.ErrNotFound, r.ID)
	}
	return nil
}

// benchID is the bench_id column: the trial's bench run, or NULL.
func benchID(r *store.Run) any {
	if r.Bench == nil || r.Bench.BenchID == "" {
		return nil
	}
	return r.Bench.BenchID
}

func decodeRun(rec string) (*store.Run, error) {
	var r store.Run
	if err := json.Unmarshal([]byte(rec), &r); err != nil {
		return nil, fmt.Errorf("store: corrupt run record: %w", err)
	}
	return &r, nil
}

// GetRun implements store.Store.
func (s *Store) GetRun(ctx context.Context, id string) (*store.Run, error) {
	var rec string
	err := s.db.QueryRowContext(ctx, `SELECT record FROM runs WHERE id = ?`, id).Scan(&rec)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", store.ErrNotFound, id)
	}
	if err != nil {
		return nil, err
	}
	return decodeRun(rec)
}

// FindRun implements store.Store.
func (s *Store) FindRun(ctx context.Context, prefix string) (*store.Run, error) {
	p := strings.ToLower(strings.TrimSpace(prefix))
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM runs WHERE id >= ? AND id < ? ORDER BY id`, p, p+"\x7f")
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	id, err := events.MatchRunID(ids, p)
	if err != nil {
		if errors.Is(err, events.ErrNoRun) {
			return nil, fmt.Errorf("%w: %w", store.ErrNotFound, err)
		}
		return nil, err
	}
	return s.GetRun(ctx, id)
}

// ListRuns implements store.Store.
func (s *Store) ListRuns(ctx context.Context, opts store.ListOptions) ([]*store.Run, error) {
	q := `SELECT record FROM runs`
	var where []string
	var args []any
	if len(opts.Status) > 0 {
		ph := make([]string, len(opts.Status))
		for i, st := range opts.Status {
			ph[i] = "?"
			args = append(args, string(st))
		}
		where = append(where, "status IN ("+strings.Join(ph, ", ")+")")
	}
	if opts.Worker != "" {
		where = append(where, "worker = ?")
		args = append(args, opts.Worker)
	}
	switch {
	case opts.Bench != "":
		where = append(where, "bench_id = ?")
		args = append(args, opts.Bench)
	case !opts.All:
		where = append(where, "bench_id IS NULL")
	}
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY id DESC"
	if opts.Limit > 0 {
		q += " LIMIT " + strconv.Itoa(opts.Limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []*store.Run{}
	for rows.Next() {
		var rec string
		if err := rows.Scan(&rec); err != nil {
			return nil, err
		}
		r, err := decodeRun(rec)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AppendEvents implements store.Store.
func (s *Store) AppendEvents(ctx context.Context, evs ...events.Event) error {
	if len(evs) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	for _, ev := range evs {
		if m := s.masker(ev.RunID); !m.Empty() {
			ev = ev.MapStrings(m.String)
		}
		b, err := json.Marshal(ev)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO events (run_id, seq, type, time, event) VALUES (?, ?, ?, ?, ?)`,
			ev.RunID, ev.Seq, string(ev.Type), fmtTime(ev.Time), string(b)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("store: appending event %d of run %s: %w", ev.Seq, ev.RunID, err)
		}
	}
	return tx.Commit()
}

// Events implements store.Store.
func (s *Store) Events(ctx context.Context, runID string, afterSeq int64) ([]events.Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT event FROM events WHERE run_id = ? AND seq > ? ORDER BY seq`, runID, afterSeq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []events.Event
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var ev events.Event
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// RunDir returns the directory holding a run's artifacts.
func (s *Store) RunDir(runID string) string { return filepath.Join(s.dir, "runs", runID) }

func (s *Store) artifactPath(runID, name string) (string, error) {
	if !events.ValidRunID(runID) {
		return "", fmt.Errorf("store: invalid run ID %q", runID)
	}
	if !store.ValidArtifactName(name) {
		return "", fmt.Errorf("store: invalid artifact name %q", name)
	}
	return filepath.Join(s.RunDir(runID), name), nil
}

type artifactWriter struct {
	red  *secrets.Redactor // nil when nothing is masked
	f    *os.File
	tmp  string
	path string
	done bool
}

func (w *artifactWriter) Write(p []byte) (int, error) {
	if w.red != nil {
		return w.red.Write(p)
	}
	return w.f.Write(p)
}

func (w *artifactWriter) Close() error {
	if w.done {
		return nil
	}
	w.done = true
	var err error
	if w.red != nil {
		err = w.red.Close()
	}
	if cerr := w.f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(w.tmp)
		return err
	}
	return os.Rename(w.tmp, w.path)
}

// CreateArtifact implements store.Store. The file appears under its name
// only when the writer is closed.
func (s *Store) CreateArtifact(_ context.Context, runID, name string) (io.WriteCloser, error) {
	p, err := s.artifactPath(runID, name)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(p), "."+name+".*")
	if err != nil {
		return nil, err
	}
	w := &artifactWriter{f: f, tmp: f.Name(), path: p}
	if m := s.masker(runID); !m.Empty() {
		w.red = m.Writer(f)
	}
	return w, nil
}

// OpenArtifact implements store.Store.
func (s *Store) OpenArtifact(_ context.Context, runID, name string) (io.ReadCloser, error) {
	p, err := s.artifactPath(runID, name)
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}

// Artifacts implements store.Store.
func (s *Store) Artifacts(_ context.Context, runID string) ([]store.ArtifactInfo, error) {
	ents, err := os.ReadDir(s.RunDir(runID))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []store.ArtifactInfo
	for _, e := range ents {
		if !e.Type().IsRegular() || !store.ValidArtifactName(e.Name()) || e.Name() == lockFile {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			return nil, err
		}
		out = append(out, store.ArtifactInfo{Name: e.Name(), Size: fi.Size()})
	}
	return out, nil
}

const lockFile = "lock"

// Lock implements store.Store with an exclusive flock on runs/<id>/lock,
// which also holds this process's PID for people reading the directory. The
// kernel drops the lock when the process dies, so a crash never leaves a run
// looking alive.
func (s *Store) Lock(_ context.Context, runID string) (func() error, error) {
	p, err := s.artifactPath(runID, lockFile)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	ok, err := tryLock(f)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !ok {
		_ = f.Close()
		return nil, fmt.Errorf("%w: %s", store.ErrLocked, runID)
	}
	_ = f.Truncate(0)
	_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	s.mu.Lock()
	s.locks[runID] = f
	s.mu.Unlock()
	return func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.locks[runID] != f {
			return nil
		}
		delete(s.locks, runID)
		return f.Close() // closing releases the flock
	}, nil
}

// LockHolder implements store.Store.
func (s *Store) LockHolder(_ context.Context, runID string) (int, error) {
	held, err := s.lockHeld(runID)
	if err != nil || !held {
		return 0, err
	}
	p, err := s.artifactPath(runID, lockFile)
	if err != nil {
		return 0, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, fmt.Errorf("lock file of run %s: %w", runID, err)
	}
	return pid, nil
}

// lockHeld reports whether some live process holds runID's lock.
func (s *Store) lockHeld(runID string) (bool, error) {
	s.mu.Lock()
	_, mine := s.locks[runID]
	s.mu.Unlock()
	if mine {
		return true, nil
	}
	p, err := s.artifactPath(runID, lockFile)
	if err != nil {
		return false, err
	}
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	ok, err := tryLock(f)
	if err != nil {
		return false, err
	}
	return !ok, nil // closing f releases the probe lock
}

// RecoverOrphans implements store.Store.
func (s *Store) RecoverOrphans(ctx context.Context) ([]*store.Run, error) {
	running, err := s.ListRuns(ctx, store.ListOptions{Status: []store.Status{store.StatusRunning}, All: true})
	if err != nil {
		return nil, err
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	var out []*store.Run
	for _, r := range running {
		held, err := s.lockHeld(r.ID)
		if err != nil {
			return out, err
		}
		if held {
			continue
		}
		r.Status = store.StatusFailed
		r.Reason = store.ReasonInterrupted
		if r.Error == "" {
			r.Error = "the fctl process running this run stopped before it finished"
		}
		r.EndedAt = now().UTC()
		if err := s.UpdateRun(ctx, r); err != nil {
			return out, err
		}
		out = append(out, r)
	}
	return out, nil
}
