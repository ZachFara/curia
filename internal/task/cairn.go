package task

import (
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
)

// What Cairn's CLI (`taskapp --json`) says is untrusted: bounded here, cleaned on entry, never executed.
const (
	// CairnMaxOutput is the most bytes read from one CLI call.
	CairnMaxOutput = 4 << 20
	// CairnMaxIssues is the most issues one import reads.
	CairnMaxIssues = 200
	// CairnLabel marks the issues Curia imports.
	CairnLabel = "For AI"
)

var (
	// CairnKeyRe is the form of a Cairn issue key.
	CairnKeyRe  = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}-[0-9]{1,7}$`)
	cairnTagRun = regexp.MustCompile(`[^a-z0-9_-]+`)
	cairnTagRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	// cairnPriorities maps Cairn's 0 none, 1 urgent, 2 high, 3 medium, 4 low to P1 to P3.
	cairnPriorities = map[int]int{0: 2, 1: 1, 2: 1, 3: 2, 4: 3}
)

var errCairn = errors.New("cairn: output not understood or too large")

// CairnIssue is one issue from `issue get`, before cleaning.
type CairnIssue struct {
	ID                      int64
	Key, Title, Description string
	Priority                int
	Labels                  []string
	Points                  *float64 // nil when Cairn has none
	Status                  string   // Cairn's status name, "" when the CLI gave none
	Archived                bool
	UpdatedAt               time.Time // Cairn's updated_at, zero when the CLI gave none
}

// Closed reports whether Cairn has closed the issue: Done, Canceled, Duplicate or archived. Cairn closing wins over Curia.
func (c CairnIssue) Closed() bool {
	return c.Archived || c.Status == "Done" || c.Status == "Canceled" || c.Status == "Duplicate"
}

// Stored is the Curia status Cairn's status maps to (MIT-459), "" for one Curia does not know: leave the task alone.
// Started and Next work is ready, never running: running needs a live agent, and Derive shows it when there is one.
func (c CairnIssue) Stored() model.TaskStatus {
	switch {
	case c.Archived || c.Status == "Canceled" || c.Status == "Duplicate":
		return model.TaskDropped
	case c.Status == "Done":
		return model.TaskDone
	case slices.Contains([]string{"Next", "Todo", "Reminder", "In Progress", "Delegated", "In Review"}, c.Status):
		return model.TaskReady
	case slices.Contains([]string{"Backlog", "Inbox", "Someday", "Consideration"}, c.Status):
		return model.TaskBacklog
	}
	return ""
}

// ParseCairnList returns the keys of the For AI issues in `issue list` output: valid keys, once each.
func ParseCairnList(data []byte) ([]string, error) {
	var rows []struct {
		Key    string   `json:"key"`
		Labels []string `json:"labels"`
	}
	if len(data) > CairnMaxOutput || json.Unmarshal(data, &rows) != nil || len(rows) > CairnMaxIssues {
		return nil, errCairn
	}
	var keys []string
	for _, r := range rows {
		if CairnKeyRe.MatchString(r.Key) && contains(r.Labels, CairnLabel) && !contains(keys, r.Key) {
			keys = append(keys, r.Key)
		}
	}
	return keys, nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// ParseCairnIssue reads `issue get` output.
func ParseCairnIssue(data []byte) (CairnIssue, error) {
	var w struct {
		ID          int64     `json:"id"`
		Key         string    `json:"key"`
		Title       string    `json:"title"`
		Description string    `json:"description"`
		Priority    int       `json:"priority"`
		Labels      []string  `json:"labels"`
		Points      *float64  `json:"points"`
		Status      string    `json:"status"`
		ArchivedAt  *string   `json:"archived_at"`
		UpdatedAt   time.Time `json:"updated_at"`
	}
	if len(data) > CairnMaxOutput || json.Unmarshal(data, &w) != nil {
		return CairnIssue{}, errCairn
	}
	return CairnIssue{ID: w.ID, Key: w.Key, Title: w.Title, Description: w.Description, Priority: w.Priority, Labels: w.Labels, Points: w.Points, Status: w.Status, Archived: w.ArchivedAt != nil, UpdatedAt: w.UpdatedAt}, nil
}

// ParseCairnBlocks returns the [from, to] issue ids of the "blocks" relations in `api call relations_for_issue` output.
func ParseCairnBlocks(data []byte) ([][2]int64, error) {
	var rels []struct {
		From int64  `json:"from"`
		To   int64  `json:"to"`
		Kind string `json:"kind"`
	}
	if len(data) > CairnMaxOutput || json.Unmarshal(data, &rels) != nil || len(rels) > 1000 {
		return nil, errCairn
	}
	var out [][2]int64
	for _, r := range rels {
		if r.Kind == "blocks" {
			out = append(out, [2]int64{r.From, r.To})
		}
	}
	return out, nil
}

// CairnFields is what one issue gives a task; the caller adds repo and base branch.
type CairnFields struct {
	SourceRef, Title, Body string
	Tags                   []string
	Priority               int
	Points                 *float64
}

// CairnMap cleans one issue into task fields, or says why it cannot be one. Pure.
func CairnMap(is CairnIssue) (CairnFields, string) {
	if !CairnKeyRe.MatchString(is.Key) {
		return CairnFields{}, "key missing or not of the form ABC-123"
	}
	title := sanitize.Line(is.Title, MaxTitle)
	if title == "" {
		return CairnFields{}, "title is empty"
	}
	p, ok := cairnPriorities[is.Priority]
	if !ok {
		p = 2
	}
	var tags []string
	for _, l := range is.Labels {
		t := strings.Trim(cairnTagRun.ReplaceAllString(strings.ToLower(sanitize.Line(l, 64)), "-"), "-")
		if cairnTagRe.MatchString(t) && !contains(tags, t) && len(tags) < MaxTags {
			tags = append(tags, t)
		}
	}
	return CairnFields{
		SourceRef: is.Key, Title: title, Tags: tags, Priority: p, Points: cairnPoints(is.Points),
		Body: sanitize.Block("Cairn "+is.Key+"\n\n"+is.Description, MaxBody),
	}, ""
}

// cairnPoints keeps a sane estimate to one decimal; anything else is no estimate.
func cairnPoints(p *float64) *float64 {
	if p == nil || math.IsNaN(*p) || *p < 0 || *p > model.MaxPoints {
		return nil
	}
	r := math.Round(*p*10) / 10
	return &r
}

// CairnNeeds turns blocks edges into keys: for each issue of the set, the keys of the issues of the set that block it.
func CairnNeeds(issues []CairnIssue, blocks [][2]int64) map[string][]string {
	key := map[int64]string{}
	for _, is := range issues {
		key[is.ID] = is.Key
	}
	out := map[string][]string{}
	for _, b := range blocks {
		from, to := key[b[0]], key[b[1]]
		if from != "" && to != "" && !contains(out[to], from) {
			out[to] = append(out[to], from)
		}
	}
	return out
}
