package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/store"
)

// UpdateStoresEnv makes engine tests rewrite the run stores the CLI's view
// goldens are built from (cmd/fctl/testdata/stores). It is separate from
// FCTL_UPDATE_GOLDEN because a rewrite changes those goldens' input: run
// `FCTL_UPDATE_STORES=1 go test ./pkg/engine/` first, then update the
// goldens.
const UpdateStoresEnv = "FCTL_UPDATE_STORES"

// storeDump is a run as the CLI tests load it.
type storeDump struct {
	Run    *store.Run     `json:"run"`
	Events []events.Event `json:"events"`
}

// dumpStore writes run id's record and events, normalized (run ID, times,
// durations, the factory directory), as cmd/fctl/testdata/stores/<name>.json
// when FCTL_UPDATE_STORES=1.
func (e *env) dumpStore(name, runID, as string) {
	e.t.Helper()
	if os.Getenv(UpdateStoresEnv) != "1" {
		return
	}
	ctx := context.Background()
	rec, err := e.store.GetRun(ctx, runID)
	if err != nil {
		e.t.Fatal(err)
	}
	evs, err := e.store.Events(ctx, runID, 0)
	if err != nil {
		e.t.Fatal(err)
	}
	start := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	at := func(i int) time.Time { return start.Add(time.Duration(i) * 2 * time.Second) }
	r := *rec
	r.StartedAt = start
	if !r.EndedAt.IsZero() {
		r.EndedAt = at(len(evs))
	}
	for i := range evs {
		evs[i].Time = at(i)
		switch d := evs[i].Data.(type) {
		case events.StageFinishedData:
			d.Duration = 60_000
			evs[i].Data = d
		case events.ScriptData:
			d.Duration = 2_000
			evs[i].Data = d
		}
	}
	b, err := json.MarshalIndent(storeDump{Run: &r, Events: evs}, "", "  ")
	if err != nil {
		e.t.Fatal(err)
	}
	b = bytes.ReplaceAll(b, []byte(runID), []byte(as))
	b = bytes.ReplaceAll(b, []byte(events.NameID(runID)), []byte(events.NameID(as)))
	b = bytes.ReplaceAll(b, []byte(events.ShortID(runID)), []byte(events.ShortID(as)))
	b = bytes.ReplaceAll(b, []byte(e.dir), []byte("/src/widget-factory"))
	path := filepath.Join("..", "..", "cmd", "fctl", "testdata", "stores", name+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		e.t.Fatal(err)
	}
}
