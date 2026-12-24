package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/store"
)

func parseTime(v sql.NullString) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	t, _ := time.Parse(timeFmt, v.String)
	return t
}

func (s *Store) mask(runID, text string) string {
	if m := s.masker(runID); !m.Empty() {
		return m.String(text)
	}
	return text
}

func encodeUsage(u events.Usage) string {
	b, _ := json.Marshal(u)
	return string(b)
}

func decodeUsage(raw string) events.Usage {
	var u events.Usage
	_ = json.Unmarshal([]byte(raw), &u)
	return u
}

// BeginScoringPass implements store.Store.
func (s *Store) BeginScoringPass(ctx context.Context, p *store.ScoringPass) error {
	if p.Status == "" {
		p.Status = store.PassRunning
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(n), 0) + 1 FROM scoring_passes WHERE run_id = ?`, p.RunID).Scan(&n); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO scoring_passes (run_id, n, trigger, factory_hash, status, error, started_at, ended_at, usage) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.RunID, n, p.Trigger, p.FactoryHash, p.Status, s.mask(p.RunID, p.Error), fmtTime(p.StartedAt), fmtTime(p.EndedAt), encodeUsage(p.Usage))
	if err != nil {
		if strings.Contains(err.Error(), "FOREIGN KEY") {
			return fmt.Errorf("%w: %s", store.ErrNotFound, p.RunID)
		}
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	p.ID, p.N = id, n
	return nil
}

// UpdateScoringPass implements store.Store.
func (s *Store) UpdateScoringPass(ctx context.Context, p *store.ScoringPass) error {
	res, err := s.db.ExecContext(ctx, `UPDATE scoring_passes SET status = ?, error = ?, ended_at = ?, usage = ? WHERE id = ?`,
		p.Status, s.mask(p.RunID, p.Error), fmtTime(p.EndedAt), encodeUsage(p.Usage), p.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("store: no scoring pass %d", p.ID)
	}
	return nil
}

// ScoringPasses implements store.Store.
func (s *Store) ScoringPasses(ctx context.Context, runID string) ([]*store.ScoringPass, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, run_id, n, trigger, factory_hash, status, error, started_at, ended_at, usage FROM scoring_passes WHERE run_id = ? ORDER BY n`, runID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*store.ScoringPass
	for rows.Next() {
		var p store.ScoringPass
		var started, ended sql.NullString
		var usage string
		if err := rows.Scan(&p.ID, &p.RunID, &p.N, &p.Trigger, &p.FactoryHash, &p.Status, &p.Error, &started, &ended, &usage); err != nil {
			return nil, err
		}
		p.StartedAt, p.EndedAt, p.Usage = parseTime(started), parseTime(ended), decodeUsage(usage)
		out = append(out, &p)
	}
	return out, rows.Err()
}

// AddScore implements store.Store.
func (s *Store) AddScore(ctx context.Context, sc *store.Score) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO scores (pass_id, run_id, scorer, scorer_slug, target, stage, scope, attempt, worker, judge, label, score, passed, reason, error,
		 model, model_source, usage, skip, sampled_out, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sc.PassID, sc.RunID, sc.Scorer, sc.ScorerSlug, sc.Target, sc.Stage, sc.Scope, sc.Attempt, sc.Worker, sc.Judge, sc.Label, sc.Score, sc.Passed,
		s.mask(sc.RunID, sc.Reason), s.mask(sc.RunID, sc.Error), sc.Model, sc.ModelSource, encodeUsage(sc.Usage), sc.Skip, sc.SampledOut, fmtTime(sc.CreatedAt))
	if err != nil {
		return err
	}
	sc.ID, err = res.LastInsertId()
	return err
}

// Scores implements store.Store.
func (s *Store) Scores(ctx context.Context, runID string, f store.ScoreFilter) ([]*store.Score, error) {
	q := `SELECT id, pass_id, run_id, scorer, scorer_slug, target, stage, scope, attempt, worker, judge, label, score, passed, reason, error,
		model, model_source, usage, skip, sampled_out, created_at FROM scores WHERE run_id = ?`
	args := []any{runID}
	switch {
	case f.All:
	case f.Pass != 0:
		q += ` AND pass_id = ?`
		args = append(args, f.Pass)
	default:
		q += ` AND pass_id = (SELECT MAX(id) FROM scoring_passes WHERE run_id = ?)`
		args = append(args, runID)
	}
	q += ` ORDER BY pass_id, id`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []*store.Score{}
	for rows.Next() {
		var sc store.Score
		var usage string
		var created sql.NullString
		if err := rows.Scan(&sc.ID, &sc.PassID, &sc.RunID, &sc.Scorer, &sc.ScorerSlug, &sc.Target, &sc.Stage, &sc.Scope, &sc.Attempt, &sc.Worker, &sc.Judge,
			&sc.Label, &sc.Score, &sc.Passed, &sc.Reason, &sc.Error, &sc.Model, &sc.ModelSource, &usage, &sc.Skip, &sc.SampledOut, &created); err != nil {
			return nil, err
		}
		sc.Usage, sc.CreatedAt = decodeUsage(usage), parseTime(created)
		out = append(out, &sc)
	}
	return out, rows.Err()
}

// CreateBenchRun implements store.Store.
func (s *Store) CreateBenchRun(ctx context.Context, b *store.BenchRun) error {
	if !events.ValidRunID(b.ID) {
		return fmt.Errorf("store: invalid bench ID %q", b.ID)
	}
	rec, err := json.Marshal(b)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO bench_runs (id, suite, factory_commit, factory_dirty, factory_hash, status, started_at, ended_at, record) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.Suite, b.FactoryCommit, b.FactoryDirty, b.FactoryHash, b.Status, fmtTime(b.StartedAt), fmtTime(b.EndedAt), string(rec))
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("%w: bench run %s", store.ErrExists, b.ID)
	}
	return err
}

// UpdateBenchRun implements store.Store.
func (s *Store) UpdateBenchRun(ctx context.Context, b *store.BenchRun) error {
	rec, err := json.Marshal(b)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE bench_runs SET suite = ?, factory_commit = ?, factory_dirty = ?, factory_hash = ?, status = ?, started_at = ?, ended_at = ?, record = ? WHERE id = ?`,
		b.Suite, b.FactoryCommit, b.FactoryDirty, b.FactoryHash, b.Status, fmtTime(b.StartedAt), fmtTime(b.EndedAt), string(rec), b.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: %s", store.ErrBenchNotFound, b.ID)
	}
	return nil
}

// GetBenchRun implements store.Store.
func (s *Store) GetBenchRun(ctx context.Context, id string) (*store.BenchRun, error) {
	p := strings.ToLower(strings.TrimSpace(id))
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM bench_runs WHERE id >= ? AND id < ? ORDER BY id`, p, p+"\x7f")
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var x string
		if err := rows.Scan(&x); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, x)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	match, err := events.MatchRunID(ids, p)
	if err != nil {
		if errors.Is(err, events.ErrNoRun) {
			return nil, fmt.Errorf("%w: %s", store.ErrBenchNotFound, id)
		}
		return nil, err
	}
	var rec string
	if err := s.db.QueryRowContext(ctx, `SELECT record FROM bench_runs WHERE id = ?`, match).Scan(&rec); err != nil {
		return nil, err
	}
	var b store.BenchRun
	if err := json.Unmarshal([]byte(rec), &b); err != nil {
		return nil, fmt.Errorf("store: corrupt bench run record: %w", err)
	}
	return &b, nil
}

// ListBenchRuns implements store.Store.
func (s *Store) ListBenchRuns(ctx context.Context, suite string) ([]*store.BenchRun, error) {
	q, args := `SELECT record FROM bench_runs`, []any{}
	if suite != "" {
		q += ` WHERE suite = ?`
		args = append(args, suite)
	}
	q += ` ORDER BY id DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []*store.BenchRun{}
	for rows.Next() {
		var rec string
		if err := rows.Scan(&rec); err != nil {
			return nil, err
		}
		var b store.BenchRun
		if err := json.Unmarshal([]byte(rec), &b); err != nil {
			return nil, fmt.Errorf("store: corrupt bench run record: %w", err)
		}
		out = append(out, &b)
	}
	return out, rows.Err()
}

// AddBenchTrial implements store.Store.
func (s *Store) AddBenchTrial(ctx context.Context, t *store.BenchTrial) error {
	rec, err := json.Marshal(t)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO bench_trials (bench_id, configuration, task, trial, seq, run_id, status, pass_id, record)
		 VALUES (?, ?, ?, ?, (SELECT COALESCE(MAX(seq), 0) + 1 FROM bench_trials WHERE bench_id = ?), ?, ?, ?, ?)`,
		t.BenchID, t.Configuration, t.Task, t.Trial, t.BenchID, t.RunID, t.Status, t.PassID, string(rec))
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("%w: trial %s of bench run %s", store.ErrExists, t.Key(), t.BenchID)
	}
	return err
}

// UpdateBenchTrial implements store.Store.
func (s *Store) UpdateBenchTrial(ctx context.Context, t *store.BenchTrial) error {
	if t.RunID != "" {
		t.Error = s.mask(t.RunID, t.Error)
	}
	rec, err := json.Marshal(t)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE bench_trials SET run_id = ?, status = ?, pass_id = ?, record = ? WHERE bench_id = ? AND configuration = ? AND task = ? AND trial = ?`,
		t.RunID, t.Status, t.PassID, string(rec), t.BenchID, t.Configuration, t.Task, t.Trial)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("store: no trial %s in bench run %s", t.Key(), t.BenchID)
	}
	return nil
}

// BenchTrials implements store.Store.
func (s *Store) BenchTrials(ctx context.Context, benchID string) ([]*store.BenchTrial, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT record FROM bench_trials WHERE bench_id = ? ORDER BY seq`, benchID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []*store.BenchTrial{}
	for rows.Next() {
		var rec string
		if err := rows.Scan(&rec); err != nil {
			return nil, err
		}
		var t store.BenchTrial
		if err := json.Unmarshal([]byte(rec), &t); err != nil {
			return nil, fmt.Errorf("store: corrupt bench trial record: %w", err)
		}
		out = append(out, &t)
	}
	return out, rows.Err()
}

// DeleteRun implements store.Store.
func (s *Store) DeleteRun(ctx context.Context, id string) error {
	if !events.ValidRunID(id) {
		return fmt.Errorf("store: invalid run ID %q", id)
	}
	rec, err := s.GetRun(ctx, id)
	if err != nil {
		return err
	}
	// A trial keeps what its bench report reads from the run.
	var trials []*store.BenchTrial
	if rec.Bench != nil {
		all, err := s.BenchTrials(ctx, rec.Bench.BenchID)
		if err != nil {
			return err
		}
		for _, t := range all {
			if t.RunID != id {
				continue
			}
			p := &store.PrunedTrial{Run: rec}
			if t.PassID != 0 {
				if p.Scores, err = s.Scores(ctx, id, store.ScoreFilter{Pass: t.PassID}); err != nil {
					return err
				}
				passes, err := s.ScoringPasses(ctx, id)
				if err != nil {
					return err
				}
				for _, sp := range passes {
					if sp.ID == t.PassID {
						p.Pass = sp
					}
				}
			}
			t.Pruned = p
			trials = append(trials, t)
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, t := range trials {
		b, err := json.Marshal(t)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE bench_trials SET record = ? WHERE bench_id = ? AND configuration = ? AND task = ? AND trial = ?`,
			string(b), t.BenchID, t.Configuration, t.Task, t.Trial); err != nil {
			return err
		}
	}
	// Scores name their run without a foreign key; passes and events go
	// with the run.
	if _, err := tx.ExecContext(ctx, `DELETE FROM scores WHERE run_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM scoring_passes WHERE run_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM events WHERE run_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM runs WHERE id = ?`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.maskers, id)
	s.mu.Unlock()
	return os.RemoveAll(s.RunDir(id))
}
