package sqlite

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/store"
)

var ctx = context.Background()

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func newRun(t *testing.T, s *Store, at time.Time, worker string, st store.Status) *store.Run {
	t.Helper()
	r := &store.Run{ID: events.NewRunID(at), Factory: "f", Worker: worker, Mode: "draft-pr", ModeSource: "default",
		Status: st, StartedAt: at, Task: "do it", TaskSource: "argument"}
	if st.Terminal() {
		r.EndedAt = at.Add(time.Minute)
	}
	if err := s.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestMigrationsFromEmpty(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	v, err := s.SchemaVersion(ctx)
	if err != nil || v != 1 {
		t.Fatalf("version %d %v", v, err)
	}
	if fi, err := os.Stat(filepath.Join(dir, DBFile)); err != nil || fi.Size() == 0 {
		t.Fatalf("db file: %v", err)
	}
	var mode string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Errorf("journal_mode %q %v", mode, err)
	}
	_ = s.Close()
	s2 := open(t, dir) // reopening applies nothing new
	if v, _ := s2.SchemaVersion(ctx); v != 1 {
		t.Errorf("version after reopen %d", v)
	}
	if _, err := s2.db.ExecContext(ctx, "PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	_ = s2.Close()
	if _, err := Open(ctx, dir); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Errorf("newer schema: %v", err)
	}
}

func TestRunCRUDAndFind(t *testing.T) {
	s := open(t, t.TempDir())
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	r := newRun(t, s, t0, "foreman", store.StatusRunning)
	if err := s.CreateRun(ctx, r); !errors.Is(err, store.ErrExists) {
		t.Errorf("duplicate create: %v", err)
	}
	r.Status, r.EndedAt = store.StatusSucceeded, t0.Add(time.Hour)
	r.Usage = events.Usage{InputTokens: 10, CostUSD: 0.25}
	r.Delivery = store.Delivery{Outcome: "opened", PRs: []string{"https://github.com/a/b/pull/1"}, Changed: true}
	r.Bases = []store.Base{{Repo: "a/b", Dir: "b", Branch: "main", SHA: "abc", Work: "fctl/x"}}
	if err := s.UpdateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetRun(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.StatusSucceeded || got.Usage.CostUSD != 0.25 || got.Delivery.PRs[0] != r.Delivery.PRs[0] || !got.EndedAt.Equal(r.EndedAt) || got.Bases[0].SHA != "abc" {
		t.Errorf("got %+v", got)
	}
	if got, err := s.FindRun(ctx, events.ShortID(r.ID)); err != nil || got.ID != r.ID {
		t.Errorf("FindRun short: %v %v", got, err)
	}
	if _, err := s.FindRun(ctx, "zzzzzzz"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("FindRun none: %v", err)
	}
	other := &store.Run{ID: r.ID[:6] + "0000000000", Factory: "f", Worker: "w", Mode: "report", Status: store.StatusFailed, StartedAt: t0}
	if err := s.CreateRun(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FindRun(ctx, r.ID[:6]); !errors.Is(err, events.ErrAmbiguousRun) {
		t.Errorf("FindRun ambiguous: %v", err)
	}
	if _, err := s.GetRun(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetRun: %v", err)
	}
	if err := s.UpdateRun(ctx, &store.Run{ID: "0000000000000000"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UpdateRun missing: %v", err)
	}
	if err := s.CreateRun(ctx, &store.Run{ID: "bad id"}); err == nil {
		t.Error("bad id accepted")
	}
}

func TestListFilters(t *testing.T) {
	s := open(t, t.TempDir())
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	a := newRun(t, s, t0, "foreman", store.StatusSucceeded)
	b := newRun(t, s, t0.Add(time.Minute), "fixer", store.StatusFailed)
	c := newRun(t, s, t0.Add(2*time.Minute), "foreman", store.StatusRunning)
	ids := func(rs []*store.Run) string {
		var out []string
		for _, r := range rs {
			out = append(out, r.ID)
		}
		return strings.Join(out, ",")
	}
	for name, tc := range map[string]struct {
		opts store.ListOptions
		want []*store.Run
	}{
		"all newest first": {store.ListOptions{}, []*store.Run{c, b, a}},
		"status":           {store.ListOptions{Status: []store.Status{store.StatusFailed, store.StatusSucceeded}}, []*store.Run{b, a}},
		"worker":           {store.ListOptions{Worker: "foreman"}, []*store.Run{c, a}},
		"limit":            {store.ListOptions{Limit: 1}, []*store.Run{c}},
		"none":             {store.ListOptions{Status: []store.Status{store.StatusCancelled}}, nil},
	} {
		got, err := s.ListRuns(ctx, tc.opts)
		if err != nil {
			t.Fatal(err)
		}
		if ids(got) != ids(tc.want) {
			t.Errorf("%s: got %s, want %s", name, ids(got), ids(tc.want))
		}
	}
}

func TestEventsAndConcurrentReaders(t *testing.T) {
	s := open(t, t.TempDir())
	r := newRun(t, s, time.Now(), "foreman", store.StatusRunning)
	const n = 300
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; i <= n; i++ {
			ev := events.Event{Type: events.SetupOutput, RunID: r.ID, Seq: int64(i), Time: time.Now(), Data: events.OutputData{Line: "line"}}
			if err := s.AppendEvents(ctx, ev); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var last int64
			for last < n {
				evs, err := s.Events(ctx, r.ID, 0)
				if err != nil {
					errs <- err
					return
				}
				for i, e := range evs {
					if e.Seq != int64(i+1) {
						errs <- errors.New("events out of order or with gaps")
						return
					}
				}
				if len(evs) > 0 {
					last = evs[len(evs)-1].Seq
				}
				if _, err := s.GetRun(ctx, r.ID); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	tail, err := s.Events(ctx, r.ID, n-2)
	if err != nil || len(tail) != 2 || tail[0].Seq != n-1 {
		t.Errorf("tail: %d %v", len(tail), err)
	}
	dup := events.Event{Type: events.SetupOutput, RunID: r.ID, Seq: 1, Time: time.Now(), Data: events.OutputData{}}
	if err := s.AppendEvents(ctx, dup); err == nil {
		t.Error("duplicate seq accepted")
	}
}

func TestMasking(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	const canary = "CANARY-secret-value-123456"
	r := &store.Run{ID: events.NewRunID(time.Now()), Factory: "f", Worker: "w", Mode: "report", Status: store.StatusRunning,
		StartedAt: time.Now(), Task: "use " + canary}
	s.RegisterSecrets(r.ID, secrets.NewMasker([]secrets.Secret{{Name: "TOKEN", Value: canary}}))
	if err := s.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	r.Error = "failed with " + canary
	if err := s.UpdateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvents(ctx, events.Event{Type: events.HarnessMessage, RunID: r.ID, Seq: 1, Time: time.Now(), Data: events.MessageData{Role: "assistant", Text: canary}}); err != nil {
		t.Fatal(err)
	}
	w, err := s.CreateArtifact(ctx, r.ID, store.ArtifactTranscript)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(w, "{\"text\":\""+canary[:10])
	_, _ = io.WriteString(w, canary[10:]+"\"}\n")
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	err = filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), canary) {
			t.Errorf("canary found in %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s2 := open(t, dir)
	got, _ := s2.GetRun(ctx, r.ID)
	if !strings.Contains(got.Task, "[redacted:TOKEN]") || !strings.Contains(got.Error, "[redacted:TOKEN]") {
		t.Errorf("record not masked: %+v", got)
	}
}

func TestArtifacts(t *testing.T) {
	s := open(t, t.TempDir())
	r := newRun(t, s, time.Now(), "foreman", store.StatusRunning)
	w, err := s.CreateArtifact(ctx, r.ID, store.ArtifactResult)
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := s.Artifacts(ctx, r.ID); len(list) != 0 {
		t.Errorf("artifact visible before Close: %v", list)
	}
	_, _ = io.WriteString(w, `{"summary":"x"}`)
	_ = w.Close()
	rc, err := s.OpenArtifact(ctx, r.ID, store.ArtifactResult)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(b) != `{"summary":"x"}` {
		t.Errorf("got %q", b)
	}
	list, _ := s.Artifacts(ctx, r.ID)
	if len(list) != 1 || list[0].Name != store.ArtifactResult || list[0].Size != 15 {
		t.Errorf("list %v", list)
	}
	for _, bad := range []string{"../x", "a/b", "", ".hidden"} {
		if _, err := s.CreateArtifact(ctx, r.ID, bad); err == nil {
			t.Errorf("name %q accepted", bad)
		}
	}
}

func TestOrphanRecovery(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	orphan := newRun(t, s, t0, "foreman", store.StatusRunning) // no lock: its process is gone
	live := newRun(t, s, t0.Add(time.Second), "foreman", store.StatusRunning)
	done := newRun(t, s, t0.Add(2*time.Second), "foreman", store.StatusSucceeded)

	// Another process (here: another store instance) holds live's lock.
	other := open(t, dir)
	unlock, err := other.Lock(ctx, live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lock(ctx, live.ID); !errors.Is(err, store.ErrLocked) {
		t.Errorf("second lock: %v", err)
	}
	// A crashed process leaves its lock file behind without holding it.
	_ = os.MkdirAll(s.RunDir(orphan.ID), 0o700)
	_ = os.WriteFile(filepath.Join(s.RunDir(orphan.ID), "lock"), []byte("99999\n"), 0o600)

	s.Now = func() time.Time { return t0.Add(time.Hour) }
	got, err := s.RecoverOrphans(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != orphan.ID {
		t.Fatalf("recovered %v", got)
	}
	r, _ := s.GetRun(ctx, orphan.ID)
	if r.Status != store.StatusFailed || r.Reason != store.ReasonInterrupted || !r.EndedAt.Equal(t0.Add(time.Hour)) {
		t.Errorf("orphan %+v", r)
	}
	if r, _ := s.GetRun(ctx, live.ID); r.Status != store.StatusRunning {
		t.Errorf("live run changed: %s", r.Status)
	}
	if r, _ := s.GetRun(ctx, done.ID); r.Status != store.StatusSucceeded {
		t.Errorf("finished run changed: %s", r.Status)
	}
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
	got, _ = s.RecoverOrphans(ctx)
	if len(got) != 1 || got[0].ID != live.ID {
		t.Errorf("after unlock recovered %v", got)
	}
	mine := newRun(t, s, t0.Add(3*time.Second), "foreman", store.StatusRunning)
	if _, err := s.Lock(ctx, mine.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.RecoverOrphans(ctx); len(got) != 0 {
		t.Errorf("recovered a run this process holds: %v", got)
	}
}
