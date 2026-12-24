package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/events"
)

// What a caller of Run sees is masked: the events on the bus (which fctl
// run prints as they come), the returned record and the returned error
// (redaction audit regressions).
func TestRunOutputsMasked(t *testing.T) {
	const secret = "sup3r-s3cret-value"
	runner := strings.Replace(runnerYAML, "echo installing", `echo "bad key $API_KEY" >&2; exit 7`, 1)
	e := newEnv(t, map[string]string{"factory.yaml": strings.Replace(factoryYAML, "  runner: linux\n", "  runner: linux\n  secrets:\n    - API_KEY\n", 1),
		"runners/linux.yaml": runner})
	if err := e.secrets.Set("API_KEY", secret); err != nil {
		t.Fatal(err)
	}
	e.harness.Script = fix()
	sub := e.bus.Subscribe(events.SubscribeOptions{Buffer: 1024})
	rec, _, err := e.run(TaskRequest{Task: "the key is " + secret})
	if err == nil || rec == nil || rec.Reason != ReasonSetup {
		t.Fatalf("%v %+v", err, rec)
	}
	var se *stepError
	if !errors.As(err, &se) {
		t.Errorf("the masked error lost its step error: %T", err)
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(rec.Error, secret) || strings.Contains(rec.Task, secret) {
		t.Errorf("error %q, record error %q, task %q", err, rec.Error, rec.Task)
	}
	e.bus.Close()
	n := 0
	for ev := range sub.C() {
		n++
		if s := ev.MapStrings(func(s string) string {
			if strings.Contains(s, secret) {
				t.Errorf("bus event %s holds the secret: %q", ev.Type, s)
			}
			return s
		}); s.Type == "" {
			t.Fatal("no type")
		}
	}
	if n == 0 {
		t.Fatal("no events on the bus")
	}
}
