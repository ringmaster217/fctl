package events

// IssueUpdated means fctl wrote a run's state back to the GitHub issue it works
// (docs/backlog.md). Additive: walk.Apply ignores it.
const IssueUpdated Type = "issue.updated"

// IssueData is the payload of IssueUpdated.
type IssueData struct {
	Issue  string `json:"issue"`  // owner/name#n
	Status string `json:"status"` // running, waiting, done or failed
	Error  string `json:"error,omitempty"`
}

func (d IssueData) mapStrings(f func(string) string) Data {
	d.Issue, d.Error = f(d.Issue), f(d.Error)
	return d
}
