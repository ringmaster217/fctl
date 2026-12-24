package sqlite

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/store"
)

func TestScoringPassesAndScores(t *testing.T) {
	s := open(t, t.TempDir())
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	r := newRun(t, s, at, "foreman", store.StatusSucceeded)
	other := newRun(t, s, at.Add(time.Second), "foreman", store.StatusSucceeded)

	if got, err := s.Scores(ctx, r.ID, store.ScoreFilter{}); err != nil || len(got) != 0 {
		t.Fatalf("scores of an unscored run: %v %v", got, err)
	}
	p1 := &store.ScoringPass{RunID: r.ID, Trigger: store.TriggerAuto, FactoryHash: "h1", StartedAt: at}
	if err := s.BeginScoringPass(ctx, p1); err != nil {
		t.Fatal(err)
	}
	if p1.N != 1 || p1.ID == 0 || p1.Status != store.PassRunning {
		t.Fatalf("pass %+v", p1)
	}
	po := &store.ScoringPass{RunID: other.ID, Trigger: store.TriggerAuto, StartedAt: at}
	if err := s.BeginScoringPass(ctx, po); err != nil || po.N != 1 {
		t.Fatalf("other run's pass %+v %v", po, err)
	}
	add := func(p *store.ScoringPass, sc store.Score) *store.Score {
		t.Helper()
		sc.PassID, sc.RunID, sc.CreatedAt = p.ID, p.RunID, at
		if err := s.AddScore(ctx, &sc); err != nil {
			t.Fatal(err)
		}
		return &sc
	}
	a := add(p1, store.Score{Scorer: "Quality", ScorerSlug: "quality", Target: store.TargetStages, Stage: "implement", Attempt: 3, Judge: store.JudgeClassification,
		Label: "approve", Score: 1, Passed: true, Reason: "good", Model: "m", ModelSource: "scorerDefaults", Usage: events.Usage{InputTokens: 5, CostUSD: 0.01}})
	add(p1, store.Score{Scorer: "Quality", ScorerSlug: "quality", Target: store.TargetStages, Stage: "lint", Attempt: 4, Skip: "sampled out", SampledOut: true})
	add(p1, store.Score{Scorer: "Task", ScorerSlug: "task", Target: store.TargetTask, Judge: store.JudgeSandboxed, Error: "no answer", Model: "m"})
	add(po, store.Score{Scorer: "Quality", ScorerSlug: "quality", Target: store.TargetStages, Label: "block"})
	p1.Status, p1.EndedAt, p1.Usage = store.PassDone, at.Add(time.Minute), events.Usage{InputTokens: 5, CostUSD: 0.01}
	if err := s.UpdateScoringPass(ctx, p1); err != nil {
		t.Fatal(err)
	}

	p2 := &store.ScoringPass{RunID: r.ID, Trigger: store.TriggerScore, FactoryHash: "h2", StartedAt: at.Add(time.Hour)}
	if err := s.BeginScoringPass(ctx, p2); err != nil || p2.N != 2 {
		t.Fatalf("second pass %+v %v", p2, err)
	}
	add(p2, store.Score{Scorer: "Quality", ScorerSlug: "quality", Target: store.TargetStages, Stage: "implement", Attempt: 3, Label: "block", Reason: "bad"})

	latest, err := s.Scores(ctx, r.ID, store.ScoreFilter{})
	if err != nil || len(latest) != 1 || latest[0].Label != "block" || latest[0].PassID != p2.ID {
		t.Fatalf("latest pass: %+v %v", latest, err)
	}
	first, err := s.Scores(ctx, r.ID, store.ScoreFilter{Pass: p1.ID})
	if err != nil || len(first) != 3 {
		t.Fatalf("first pass: %v %v", first, err)
	}
	got := first[0]
	if got.ID != a.ID || got.Label != "approve" || !got.Passed || got.Reason != "good" || got.Usage.CostUSD != 0.01 || got.ModelSource != "scorerDefaults" ||
		!got.CreatedAt.Equal(at) || got.Judge != store.JudgeClassification || !got.Judged() {
		t.Errorf("score read back as %+v", got)
	}
	if !first[1].SampledOut || first[1].Skip != "sampled out" || first[1].Judged() || first[1].Errored() {
		t.Errorf("skipped score %+v", first[1])
	}
	if !first[2].Errored() {
		t.Errorf("errored score %+v", first[2])
	}
	all, err := s.Scores(ctx, r.ID, store.ScoreFilter{All: true})
	if err != nil || len(all) != 4 || all[3].PassID != p2.ID {
		t.Fatalf("all passes: %v %v", all, err)
	}
	passes, err := s.ScoringPasses(ctx, r.ID)
	if err != nil || len(passes) != 2 || passes[0].Status != store.PassDone || passes[0].Usage.CostUSD != 0.01 || !passes[0].EndedAt.Equal(at.Add(time.Minute)) ||
		passes[1].Trigger != store.TriggerScore || passes[1].FactoryHash != "h2" {
		t.Fatalf("passes %+v %v", passes, err)
	}
	if err := s.BeginScoringPass(ctx, &store.ScoringPass{RunID: "20261223-100000-zzzzzz", Trigger: "auto", StartedAt: at}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("pass for a missing run: %v", err)
	}
}

func TestScoreMasking(t *testing.T) {
	s := open(t, t.TempDir())
	r := newRun(t, s, time.Now(), "foreman", store.StatusSucceeded)
	const canary = "CANARY-judge-secret-987654"
	s.RegisterSecrets(r.ID, secrets.NewMasker([]secrets.Secret{{Name: "TOKEN", Value: canary}}))
	p := &store.ScoringPass{RunID: r.ID, Trigger: store.TriggerAuto, StartedAt: time.Now()}
	if err := s.BeginScoringPass(ctx, p); err != nil {
		t.Fatal(err)
	}
	sc := &store.Score{PassID: p.ID, RunID: r.ID, Scorer: "q", ScorerSlug: "q", Target: store.TargetTask, Reason: "found " + canary + " in the diff",
		Error: "judge printed " + canary, CreatedAt: time.Now()}
	if err := s.AddScore(ctx, sc); err != nil {
		t.Fatal(err)
	}
	p.Error = "pass failed: " + canary
	if err := s.UpdateScoringPass(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Scores(ctx, r.ID, store.ScoreFilter{})
	if len(got) != 1 || strings.Contains(got[0].Reason, canary) || strings.Contains(got[0].Error, canary) || !strings.Contains(got[0].Reason, "[redacted:TOKEN]") {
		t.Errorf("score not masked: %+v", got)
	}
	ps, _ := s.ScoringPasses(ctx, r.ID)
	if strings.Contains(ps[0].Error, canary) {
		t.Errorf("pass not masked: %+v", ps[0])
	}
}

func TestBenchRunsAndTrials(t *testing.T) {
	s := open(t, t.TempDir())
	at := time.Date(2026, 12, 23, 11, 0, 0, 0, time.UTC)
	b := &store.BenchRun{ID: events.NewRunID(at), Suite: "stats-bench", SuiteName: "Stats", Factory: "f", FactoryDir: "/f", FactoryCommit: "abc",
		FactoryDirty: true, FactoryHash: "h", Configurations: []string{"a", "b"}, Tasks: []string{"fix", "median"}, Trials: 2, Deliver: "report",
		Status: store.BenchRunning, StartedAt: at}
	if err := s.CreateBenchRun(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateBenchRun(ctx, b); !errors.Is(err, store.ErrExists) {
		t.Errorf("duplicate bench run: %v", err)
	}
	b2 := &store.BenchRun{ID: events.NewRunID(at.Add(time.Hour)), Suite: "other", Status: store.BenchFinished, StartedAt: at.Add(time.Hour)}
	if err := s.CreateBenchRun(ctx, b2); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetBenchRun(ctx, b.ID[:len(b.ID)-2])
	if err != nil || got.Suite != "stats-bench" || got.Trials != 2 || !got.FactoryDirty || len(got.Configurations) != 2 {
		t.Fatalf("get %+v %v", got, err)
	}
	if _, err := s.GetBenchRun(ctx, "20200101"); !errors.Is(err, store.ErrBenchNotFound) {
		t.Errorf("missing bench run: %v", err)
	}
	b.Status, b.EndedAt = store.BenchCancelled, at.Add(time.Minute)
	if err := s.UpdateBenchRun(ctx, b); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListBenchRuns(ctx, "stats-bench")
	if err != nil || len(list) != 1 || list[0].Status != store.BenchCancelled {
		t.Fatalf("list %+v %v", list, err)
	}
	if all, _ := s.ListBenchRuns(ctx, ""); len(all) != 2 || all[0].ID != b2.ID {
		t.Errorf("list all, newest first: %+v", all)
	}

	trials := []*store.BenchTrial{
		{BenchID: b.ID, Configuration: "a", Task: "fix", Trial: 1, Status: store.TrialPending},
		{BenchID: b.ID, Configuration: "b", Task: "fix", Trial: 1, Status: store.TrialPending},
		{BenchID: b.ID, Configuration: "a", Task: "median", Trial: 1, Status: store.TrialPending},
	}
	for _, tr := range trials {
		if err := s.AddBenchTrial(ctx, tr); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddBenchTrial(ctx, trials[0]); !errors.Is(err, store.ErrExists) {
		t.Errorf("duplicate trial: %v", err)
	}
	trials[1].RunID, trials[1].Status, trials[1].PassID, trials[1].StartedAt = "20261223-110001-aaaaaa", store.TrialPassed, 7, at
	if err := s.UpdateBenchTrial(ctx, trials[1]); err != nil {
		t.Fatal(err)
	}
	gotT, err := s.BenchTrials(ctx, b.ID)
	if err != nil || len(gotT) != 3 || gotT[1].Status != store.TrialPassed || gotT[1].PassID != 7 || gotT[1].RunID == "" || gotT[2].Task != "median" {
		t.Fatalf("trials %+v %v", gotT, err)
	}
	if err := s.UpdateBenchTrial(ctx, &store.BenchTrial{BenchID: b.ID, Configuration: "z", Task: "fix", Trial: 1}); err == nil {
		t.Error("updating a missing trial succeeded")
	}
}

func TestTrialRunsHiddenFromList(t *testing.T) {
	s := open(t, t.TempDir())
	at := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	plain := newRun(t, s, at, "foreman", store.StatusSucceeded)
	trial := &store.Run{ID: events.NewRunID(at.Add(time.Second)), Factory: "f", Worker: "foreman", Mode: "report", Status: store.StatusRunning, StartedAt: at,
		Bench:     &store.BenchRef{BenchID: "20261223-115959-bbbbbb", Suite: "s", Configuration: "a", Task: "fix", Trial: 1},
		Overrides: &store.Overrides{Configuration: "a", Workers: []store.WorkerOverride{{Worker: "foreman", Model: "claude-haiku-5-5"}}}}
	if err := s.CreateRun(ctx, trial); err != nil {
		t.Fatal(err)
	}
	ids := func(opts store.ListOptions) string {
		rs, err := s.ListRuns(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rs {
			out = append(out, r.ID)
		}
		return strings.Join(out, ",")
	}
	if got := ids(store.ListOptions{}); got != plain.ID {
		t.Errorf("default list %q", got)
	}
	if got := ids(store.ListOptions{Bench: "20261223-115959-bbbbbb"}); got != trial.ID {
		t.Errorf("--bench list %q", got)
	}
	if got := ids(store.ListOptions{All: true}); got != trial.ID+","+plain.ID {
		t.Errorf("--all list %q", got)
	}
	got, err := s.GetRun(ctx, trial.ID)
	if err != nil || got.Bench == nil || got.Bench.Configuration != "a" || got.Overrides == nil || got.Overrides.Workers[0].Model != "claude-haiku-5-5" {
		t.Fatalf("trial record %+v %v", got, err)
	}
	// An orphaned trial is recovered like any run.
	rec, err := s.RecoverOrphans(ctx)
	if err != nil || len(rec) != 1 || rec[0].ID != trial.ID {
		t.Errorf("recovered %v %v", rec, err)
	}
}

// TestMigrationFromM2 opens a database at schema version 2 with runs in it
// and checks that it migrates, its runs list as before and can be scored.
func TestMigrationFromM2(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, DBFile))
	if err != nil {
		t.Fatal(err)
	}
	var qs []string
	for _, name := range []string{"migrations/0001_init.sql", "migrations/0002_status_index.sql"} {
		b, err := migrations.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		qs = append(qs, string(b))
	}
	const rec = `{"id":"20261222-100000-abcdef","factory":"f","factoryDir":"/f","factoryDirty":false,"task":"fix it","taskSource":"argument",` +
		`"worker":"foreman","mode":"draft-pr","modeSource":"default","status":"succeeded","startedAt":"2026-12-22T10:00:00Z",` +
		`"endedAt":"2026-12-22T10:05:00Z","usage":{"inputTokens":1,"outputTokens":2,"cacheReadTokens":0,"cacheWriteTokens":0,"costUsd":0.1},` +
		`"delivery":{"changed":true},"blueprint":true,"stages":[{"attempt":1,"stage":"triage","usage":{"inputTokens":1,"outputTokens":2,"cacheReadTokens":0,"cacheWriteTokens":0,"costUsd":0.1}}]}`
	qs = append(qs, "PRAGMA user_version = 2",
		`INSERT INTO runs VALUES ('20261222-100000-abcdef', 'f', 'foreman', 'succeeded', 'draft-pr', '2026-12-22T10:00:00Z', '2026-12-22T10:05:00Z', '`+rec+`')`)
	for _, q := range qs {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	_ = db.Close()

	s := open(t, dir)
	if v, _ := s.SchemaVersion(ctx); v != 3 {
		t.Fatalf("version %d", v)
	}
	runs, err := s.ListRuns(ctx, store.ListOptions{})
	if err != nil || len(runs) != 1 || runs[0].Bench != nil || !runs[0].Blueprint || len(runs[0].Stages) != 1 {
		t.Fatalf("M2 runs after migration: %+v %v", runs, err)
	}
	p := &store.ScoringPass{RunID: runs[0].ID, Trigger: store.TriggerScore, StartedAt: time.Now()}
	if err := s.BeginScoringPass(ctx, p); err != nil || p.N != 1 {
		t.Fatalf("scoring an M2 run: %+v %v", p, err)
	}
}

// TestConcurrentWrites runs read-then-write transactions on several runs at
// once, as concurrent benchmark trials do: none may fail with SQLITE_BUSY.
func TestConcurrentWrites(t *testing.T) {
	s := open(t, t.TempDir())
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	var runs []*store.Run
	for i := range 4 {
		runs = append(runs, newRun(t, s, at.Add(time.Duration(i)*time.Second), "foreman", store.StatusSucceeded))
	}
	errs := make(chan error, 4*20)
	var wg sync.WaitGroup
	for _, r := range runs {
		wg.Add(1)
		go func(r *store.Run) {
			defer wg.Done()
			for i := range 10 {
				errs <- s.BeginScoringPass(ctx, &store.ScoringPass{RunID: r.ID, Trigger: store.TriggerBench, StartedAt: at})
				errs <- s.AppendEvents(ctx, events.Event{RunID: r.ID, Seq: int64(i + 1), Time: at, Type: events.PhaseStarted, Data: events.PhaseData{Phase: events.PhaseScore, Note: strconv.Itoa(i)}})
			}
		}(r)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range runs {
		if ps, _ := s.ScoringPasses(ctx, r.ID); len(ps) != 10 || ps[9].N != 10 {
			t.Errorf("run %s: %d passes", r.ID, len(ps))
		}
	}
}

func TestDeleteRun(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	at := time.Date(2026, 12, 23, 13, 0, 0, 0, time.UTC)
	keep := newRun(t, s, at, "foreman", store.StatusSucceeded)
	b := &store.BenchRun{ID: events.NewRunID(at), Suite: "s", Status: store.BenchFinished, StartedAt: at}
	if err := s.CreateBenchRun(ctx, b); err != nil {
		t.Fatal(err)
	}
	r := &store.Run{ID: events.NewRunID(at.Add(time.Second)), Factory: "f", Worker: "foreman", Mode: "report", Status: store.StatusSucceeded,
		StartedAt: at, EndedAt: at.Add(time.Minute), Usage: events.Usage{CostUSD: 0.5},
		Bench: &store.BenchRef{BenchID: b.ID, Suite: "s", Configuration: "a", Task: "fix", Trial: 1}}
	if err := s.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvents(ctx, events.Event{RunID: r.ID, Seq: 1, Time: at, Type: events.RunStarted, Data: events.RunStartedData{Worker: "foreman"}}); err != nil {
		t.Fatal(err)
	}
	w, err := s.CreateArtifact(ctx, r.ID, store.ArtifactTranscript)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	p := &store.ScoringPass{RunID: r.ID, Trigger: store.TriggerBench, Status: store.PassDone, StartedAt: at}
	if err := s.BeginScoringPass(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := s.AddScore(ctx, &store.Score{PassID: p.ID, RunID: r.ID, Scorer: "Correctness", ScorerSlug: "correctness", Target: store.TargetTask, Score: 1, Passed: true, CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	tr := &store.BenchTrial{BenchID: b.ID, Configuration: "a", Task: "fix", Trial: 1, Status: store.TrialPassed, RunID: r.ID, PassID: p.ID}
	if err := s.AddBenchTrial(ctx, tr); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteRun(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRun(ctx, r.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("record left: %v", err)
	}
	if evs, err := s.Events(ctx, r.ID, 0); err != nil || len(evs) != 0 {
		t.Errorf("events left: %v %v", evs, err)
	}
	if got, err := s.Scores(ctx, r.ID, store.ScoreFilter{}); err != nil || len(got) != 0 {
		t.Errorf("scores left: %v %v", got, err)
	}
	if got, err := s.ScoringPasses(ctx, r.ID); err != nil || len(got) != 0 {
		t.Errorf("passes left: %v %v", got, err)
	}
	if _, err := os.Stat(s.RunDir(r.ID)); !os.IsNotExist(err) {
		t.Errorf("artifacts left: %v", err)
	}
	trials, err := s.BenchTrials(ctx, b.ID)
	if err != nil || len(trials) != 1 {
		t.Fatalf("trials %v %v", trials, err)
	}
	pr := trials[0].Pruned
	if pr == nil || pr.Run == nil || pr.Run.Usage.CostUSD != 0.5 || pr.Pass == nil || pr.Pass.ID != p.ID || len(pr.Scores) != 1 || pr.Scores[0].Score != 1 {
		t.Errorf("pruned trial %+v", pr)
	}
	if _, err := s.GetRun(ctx, keep.ID); err != nil {
		t.Errorf("other run: %v", err)
	}
	if err := s.DeleteRun(ctx, r.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting twice: %v", err)
	}
	if err := s.DeleteRun(ctx, "../x"); err == nil {
		t.Error("deleted an invalid run ID")
	}
}
