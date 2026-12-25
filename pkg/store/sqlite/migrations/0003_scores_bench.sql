-- M3: benchmark trials are runs with a bench_id; runs list hides them.
ALTER TABLE runs ADD COLUMN bench_id TEXT;
CREATE INDEX runs_bench ON runs (bench_id, id);

-- Scoring passes: one per automatic scoring, fctl score or benchmark judging.
CREATE TABLE scoring_passes (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id       TEXT    NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    n            INTEGER NOT NULL,
    trigger      TEXT    NOT NULL,
    factory_hash TEXT    NOT NULL DEFAULT '',
    status       TEXT    NOT NULL,
    error        TEXT    NOT NULL DEFAULT '',
    started_at   TEXT    NOT NULL,
    ended_at     TEXT,
    usage        TEXT    NOT NULL DEFAULT '{}',
    UNIQUE (run_id, n)
);

-- Scores: one row per judged or skipped target per pass.
CREATE TABLE scores (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    pass_id      INTEGER NOT NULL REFERENCES scoring_passes (id) ON DELETE CASCADE,
    run_id       TEXT    NOT NULL,
    scorer       TEXT    NOT NULL,
    scorer_slug  TEXT    NOT NULL,
    target       TEXT    NOT NULL,
    stage        TEXT    NOT NULL DEFAULT '',
    scope        TEXT    NOT NULL DEFAULT '',
    attempt      INTEGER NOT NULL DEFAULT 0,
    worker       TEXT    NOT NULL DEFAULT '',
    judge        TEXT    NOT NULL DEFAULT '',
    label        TEXT    NOT NULL DEFAULT '',
    score        REAL    NOT NULL DEFAULT 0,
    passed       INTEGER NOT NULL DEFAULT 0,
    reason       TEXT    NOT NULL DEFAULT '',
    error        TEXT    NOT NULL DEFAULT '',
    model        TEXT    NOT NULL DEFAULT '',
    model_source TEXT    NOT NULL DEFAULT '',
    usage        TEXT    NOT NULL DEFAULT '{}',
    skip         TEXT    NOT NULL DEFAULT '',
    sampled_out  INTEGER NOT NULL DEFAULT 0,
    created_at   TEXT    NOT NULL
);
CREATE INDEX scores_run ON scores (run_id, pass_id);

-- Bench runs and their trials: filter columns, and the whole record as JSON.
CREATE TABLE bench_runs (
    id             TEXT PRIMARY KEY,
    suite          TEXT    NOT NULL,
    factory_commit TEXT    NOT NULL DEFAULT '',
    factory_dirty  INTEGER NOT NULL DEFAULT 0,
    factory_hash   TEXT    NOT NULL DEFAULT '',
    status         TEXT    NOT NULL,
    started_at     TEXT    NOT NULL,
    ended_at       TEXT,
    record         TEXT    NOT NULL
);
CREATE INDEX bench_runs_suite ON bench_runs (suite, id);

CREATE TABLE bench_trials (
    bench_id      TEXT    NOT NULL REFERENCES bench_runs (id) ON DELETE CASCADE,
    configuration TEXT    NOT NULL,
    task          TEXT    NOT NULL,
    trial         INTEGER NOT NULL,
    seq           INTEGER NOT NULL,
    run_id        TEXT    NOT NULL DEFAULT '',
    status        TEXT    NOT NULL,
    pass_id       INTEGER NOT NULL DEFAULT 0,
    record        TEXT    NOT NULL,
    PRIMARY KEY (bench_id, configuration, task, trial)
);
