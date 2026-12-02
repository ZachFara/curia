package store

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/sanitize"
)

// A permission prompt is one question Claude Code put to the owner in a terminal session (MIT-627), recorded by the
// PermissionRequest hook. The hook payload has no tool_use_id and the hook cannot see the answer, so the outcome is
// inferred: the call's PostToolUse (or PostToolUseFailure) with the same tool and summary in the same session means
// allowed; a turn, a prompt or the session ending first means denied; until then the outcome is "" (unknown).
const (
	PromptAllowed = "allowed"
	PromptDenied  = "denied"

	maxPromptTool    = 60
	maxPromptSummary = 150
	// maxOpenPrompts bounds the unanswered prompts of one session: a loop of refused calls cannot grow the table.
	maxOpenPrompts = 200
	// maxPromptRows bounds one PermissionPrompts read (the newest rows).
	maxPromptRows   = 20000
	maxPromptGroups = 200
)

// PermissionPrompt is one prompt. Outcome is "", PromptAllowed or PromptDenied; OutcomeAt is zero while it is "".
// ToolUseID is the call's, known once it ran.
type PermissionPrompt struct {
	ID                                  int64
	SessionID, Tool, Summary, ToolUseID string
	Outcome                             string
	At, OutcomeAt                       time.Time
}

// AddPermissionPrompt records a prompt at at. Tool and summary (a command or path, untrusted) are cleaned and cut.
// A session with maxOpenPrompts unanswered ones records no more.
func (t *Tx) AddPermissionPrompt(ctx context.Context, sessionID, tool, summary string, at time.Time) error {
	_, err := t.tx.ExecContext(ctx, `
INSERT INTO permission_prompts (session_id, at, tool, summary)
SELECT ?1, ?2, ?3, ?4 WHERE (SELECT COUNT(*) FROM permission_prompts WHERE session_id = ?1 AND outcome = '') < ?5`,
		sessionID, formatTime(at), sanitize.Line(tool, maxPromptTool), sanitize.Line(summary, maxPromptSummary), maxOpenPrompts)
	return failIf("add permission prompt of", sessionID, err)
}

// AllowPermissionPrompt settles the session's oldest unanswered prompt for the call tool and summary name as
// allowed: the call ran. It does nothing when there is none.
func (t *Tx) AllowPermissionPrompt(ctx context.Context, sessionID, tool, summary, toolUseID string, at time.Time) error {
	_, err := t.tx.ExecContext(ctx, `
UPDATE permission_prompts SET outcome = ?1, outcome_at = ?2, tool_use_id = ?3
WHERE id = (SELECT id FROM permission_prompts WHERE session_id = ?4 AND outcome = '' AND tool = ?5 AND summary = ?6 ORDER BY id LIMIT 1)`,
		PromptAllowed, formatTime(at), sanitize.Line(toolUseID, 100), sessionID,
		sanitize.Line(tool, maxPromptTool), sanitize.Line(summary, maxPromptSummary))
	return failIf("allow permission prompt of", sessionID, err)
}

// DenyOpenPermissionPrompts settles every unanswered prompt of the session as denied: its turn, its next prompt or
// the session ended with no call to match.
func (t *Tx) DenyOpenPermissionPrompts(ctx context.Context, sessionID string, at time.Time) error {
	_, err := t.tx.ExecContext(ctx, `UPDATE permission_prompts SET outcome = ?, outcome_at = ? WHERE session_id = ? AND outcome = ''`,
		PromptDenied, formatTime(at), sessionID)
	return failIf("deny permission prompts of", sessionID, err)
}

// PermissionPrompts returns the prompts at or after since (all when zero), newest first, at most maxPromptRows.
func (s *Store) PermissionPrompts(ctx context.Context, since time.Time) ([]PermissionPrompt, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, session_id, at, tool, summary, tool_use_id, outcome, outcome_at FROM permission_prompts
WHERE at >= ? ORDER BY at DESC, id DESC LIMIT ?`, sinceText(since), maxPromptRows)
	if err != nil {
		return nil, fmt.Errorf("store: permission prompts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []PermissionPrompt
	for rows.Next() {
		var p PermissionPrompt
		var at string
		var outAt sql.NullString
		if err = rows.Scan(&p.ID, &p.SessionID, &at, &p.Tool, &p.Summary, &p.ToolUseID, &p.Outcome, &outAt); err != nil {
			return nil, fmt.Errorf("store: permission prompts: %w", err)
		}
		if p.At, err = time.Parse(timeLayout, at); err == nil {
			p.OutcomeAt, err = parseTime(outAt)
		}
		if err != nil {
			return nil, fmt.Errorf("store: permission prompts: %w", err)
		}
		out = append(out, p)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: permission prompts: %w", err)
	}
	return out, nil
}

// sinceText is a time as the stored text compares: "" (before every row) for the zero time.
func sinceText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(timeLayout)
}

// PermissionPromptGroup is the prompts of one tool and pattern (see promptPattern). Example is the newest summary.
// Allowed and Denied count the settled ones; Count - Allowed - Denied are unknown.
type PermissionPromptGroup struct {
	Tool, Pattern, Example, LastSession string
	Count, Sessions, Allowed, Denied    int
	Last                                time.Time
}

// PermissionPromptGroups groups the prompts since since by tool and pattern, most frequent first (then newest), at
// most maxPromptGroups: what the owner is asked most, and so what to allow.
func (s *Store) PermissionPromptGroups(ctx context.Context, since time.Time) ([]PermissionPromptGroup, error) {
	ps, err := s.PermissionPrompts(ctx, since)
	if err != nil {
		return nil, err
	}
	return GroupPermissionPrompts(ps), nil
}

// GroupPermissionPrompts is PermissionPromptGroups over prompts the caller chose (newest first: the first of a
// group is its Last, Example and LastSession).
func GroupPermissionPrompts(ps []PermissionPrompt) []PermissionPromptGroup {
	index := map[[2]string]*PermissionPromptGroup{}
	sessions := map[*PermissionPromptGroup]map[string]bool{}
	var groups []*PermissionPromptGroup
	for _, p := range ps {
		key := [2]string{p.Tool, promptPattern(p.Tool, p.Summary)}
		g := index[key]
		if g == nil {
			g = &PermissionPromptGroup{Tool: key[0], Pattern: key[1], Example: p.Summary, Last: p.At, LastSession: p.SessionID}
			index[key], sessions[g] = g, map[string]bool{}
			groups = append(groups, g)
		}
		g.Count++
		sessions[g][p.SessionID] = true
		switch p.Outcome {
		case PromptAllowed:
			g.Allowed++
		case PromptDenied:
			g.Denied++
		}
	}
	slices.SortStableFunc(groups, func(a, b *PermissionPromptGroup) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), b.Last.Compare(a.Last))
	})
	groups = groups[:min(len(groups), maxPromptGroups)]
	out := make([]PermissionPromptGroup, len(groups))
	for i, g := range groups {
		g.Sessions = len(sessions[g])
		out[i] = *g
	}
	return out
}

// subcommand is a word that reads as a subcommand: "status" and "run", not "-la" or "main.go".
var subcommand = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

var (
	shellSep    = regexp.MustCompile(`\s*(?:&&|\|\||;|\n)\s*`)
	shellAssign = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=\S*\s*`)
)

// BashCommand is the first command of a shell line that is not setup: it skips cd, export and loop-header segments (for k in ...; do cmd is cmd) and leading
// VAR=value words. A line of setup only is returned whole.
// shortcut: a split on && ; || and newlines with no quote parsing, so a separator inside quotes ends a segment early.
func BashCommand(line string) string {
	for _, seg := range shellSep.Split(line, -1) {
		seg = strings.TrimSpace(seg)
		for next := shellAssign.ReplaceAllString(seg, ""); next != seg; next = shellAssign.ReplaceAllString(seg, "") {
			seg = next
		}
		seg = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(seg, "do "), "then ")) // the command inside a loop or an if
		f := strings.Fields(seg)
		if len(f) == 0 || slices.Contains([]string{"cd", "export", "for", "while", "until", "if", "done", "fi"}, f[0]) {
			continue
		}
		return seg
	}
	return line
}

// promptPattern is what a summary generalizes to, so repeats of one kind of ask group: a Bash command's first word
// and, when it reads as a subcommand, its second ("git status"), after any setup; a URL's host; a path's folder; else
// the summary (a tool with no command or path has its name).
func promptPattern(tool, summary string) string {
	switch {
	case tool == "Bash":
		f := strings.Fields(BashCommand(summary))
		if len(f) > 1 && subcommand.MatchString(f[1]) {
			return f[0] + " " + f[1]
		}
		if len(f) > 0 {
			return f[0]
		}
	case strings.HasPrefix(summary, "https://"), strings.HasPrefix(summary, "http://"):
		if u, err := url.Parse(summary); err == nil && u.Host != "" {
			return u.Host
		}
	case strings.HasPrefix(summary, "/"):
		return path.Dir(summary)
	}
	return summary
}
