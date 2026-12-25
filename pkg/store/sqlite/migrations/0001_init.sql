-- Runs: a few columns for filtering and sorting, the whole record as JSON.
CREATE TABLE runs (
    id         TEXT PRIMARY KEY,
    factory    TEXT NOT NULL,
    worker     TEXT NOT NULL,
    status     TEXT NOT NULL,
    mode       TEXT NOT NULL,
    started_at TEXT NOT NULL,
    ended_at   TEXT,
    record     TEXT NOT NULL
);
CREATE INDEX runs_status ON runs (status);
CREATE INDEX runs_started ON runs (started_at);

-- The event log: append-only, ordered by seq within a run.
CREATE TABLE events (
    run_id TEXT    NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    seq    INTEGER NOT NULL,
    type   TEXT    NOT NULL,
    time   TEXT    NOT NULL,
    event  TEXT    NOT NULL,
    PRIMARY KEY (run_id, seq)
);
