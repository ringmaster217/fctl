package events

// DeliveryBlocked (M4): the secret check before delivery found a secret's
// value in the changes to push, so nothing was pushed
// (docs/run.md#secrets-in-a-diff). Additive: walk.Apply ignores it.
const DeliveryBlocked Type = "delivery.blocked"

// SecretFinding is where a secret's value was found. It names the secret,
// never its value.
type SecretFinding struct {
	Secret string `json:"secret"`
	Repo   string `json:"repo"`
	File   string `json:"file"`
	Line   int    `json:"line,omitempty"`
}

// DeliveryBlockedData is the payload of DeliveryBlocked.
type DeliveryBlockedData struct {
	StageRef
	Mode     string          `json:"mode"`
	Findings []SecretFinding `json:"findings"`
}

func (d DeliveryBlockedData) mapStrings(f func(string) string) Data {
	fs := make([]SecretFinding, len(d.Findings))
	for i, x := range d.Findings {
		x.File = f(x.File)
		fs[i] = x
	}
	d.Findings = fs
	return d
}
