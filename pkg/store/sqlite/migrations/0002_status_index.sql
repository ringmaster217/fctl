-- runs list filters by status (such as awaiting_gate) and sorts by id.
CREATE INDEX runs_status_id ON runs (status, id);
