package events

// Network policy events (M4, docs/network.md). They are additive: walk.Apply
// ignores them, so logs written before M4 replay unchanged.

// The egress event types.
const (
	// EgressStarted: a container under a network policy started.
	EgressStarted Type = "egress.started"
	// EgressDenied: the egress proxy refused requests from a container, one
	// event per host and port with a count.
	EgressDenied Type = "egress.denied"
)

// Containers an egress event can name.
const (
	EgressAgent  = "agent"  // a stage's agent container, which also runs setup
	EgressScript = "script" // a script stage's or script gate's container
	EgressJudge  = "judge"  // a sandboxed judge
)

// EgressStartedData is the payload of EgressStarted.
type EgressStartedData struct {
	StageRef
	Gate      string   `json:"gate,omitempty"`     // a script gate's name
	Container string   `json:"container"`          // EgressAgent, EgressScript or EgressJudge
	Tag       string   `json:"tag"`                // ties the container's decisions to this event
	Policy    string   `json:"policy"`             // the policy's hash, as in the network name
	Allowed   []string `json:"allowed"`            // every host the container may reach
	Denied    []string `json:"denied,omitempty"`   // deniedHosts
	Source    string   `json:"source,omitempty"`   // where the policy was written
	Platform  []string `json:"platform,omitempty"` // the platform hosts among Allowed
}

func (d EgressStartedData) mapStrings(func(string) string) Data { return d }

// EgressDeniedData is the payload of EgressDenied.
type EgressDeniedData struct {
	StageRef
	Gate      string `json:"gate,omitempty"`
	Container string `json:"container"`
	Tag       string `json:"tag"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Rule      string `json:"rule"` // why: not-listed, deniedHosts, private, unresolved, invalid
	Count     int    `json:"count"`
}

// mapStrings masks Host: a mistyped URL can put a secret where a host
// belongs, and the proxy logs whatever the client asked for.
func (d EgressDeniedData) mapStrings(f func(string) string) Data {
	d.Host = f(d.Host)
	return d
}
