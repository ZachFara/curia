package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
)

// Bounds of the untrusted text a sub-agent row keeps, in runes.
const (
	maxSubagentType = 64
	maxSubagentDesc = 120
	// maxSubagentRows is how many rows ListSubagents returns per session, newest first.
	maxSubagentRows = 20
)

// OpenSubagent records a sub-agent that started (PreToolUse of Agent or
// Task) as running. A key already stored is left alone.
func (t *Tx) OpenSubagent(ctx context.Context, sessionID, key, agentType, description string, now time.Time) error {
	_, err := t.tx.ExecContext(ctx, `
INSERT OR IGNORE INTO subagents (session_id, key, agent_type, description, state, started_at)
VALUES (?, ?, ?, ?, 'running', ?)`,
		sessionID, key, sanitize.Line(agentType, maxSubagentType), sanitize.Line(description, maxSubagentDesc), formatTime(now))
	return failIf("open sub-agent of", sessionID, err)
}

// CloseSubagent finishes the sub-agent a SubagentStop names: the running
// row with key agentID, else the oldest running one of agentType (any type
// when agentType is empty), recording st. It does nothing when none matches.
func (t *Tx) CloseSubagent(ctx context.Context, sessionID, agentID, agentType string, st model.SubagentStats, now time.Time) error {
	outcome := "done"
	if st.Failed {
		outcome = "failed"
	}
	_, err := t.tx.ExecContext(ctx, `
UPDATE subagents SET state = 'finished', ended_at = ?, outcome = ?, model = ?, tokens_in = ?, tokens_out = ?, tool_calls = ?, last_tool = ?, chat = ?, agent_id = CASE WHEN ? = '' THEN agent_id ELSE ? END
WHERE rowid = (SELECT rowid FROM subagents
  WHERE session_id = ? AND state = 'running' AND (key = ? OR agent_type = ? OR ? = '')
  ORDER BY key = ? DESC, started_at, rowid LIMIT 1)`,
		formatTime(now), outcome, sanitize.Line(st.Model, maxSubagentType), st.TokensIn, st.TokensOut, st.ToolCalls, sanitize.Line(st.LastTool, maxSubagentType), st.Chat, agentID, agentID,
		sessionID, agentID, agentType, agentType, agentID)
	return failIf("close sub-agent of", sessionID, err)
}

// ReconcileSubagents makes the running rows of a session match live, the
// running subagents a Stop's background_tasks lists (Key is their agent_id):
// a listed one is the row with that key, else it takes over (re-keys) the
// oldest running row of its type, else it is new; every other running row
// is finished.
func (t *Tx) ReconcileSubagents(ctx context.Context, sessionID string, live []model.Subagent, now time.Time) error {
	keep := make([]string, 0, len(live))
	for _, l := range live {
		keep = append(keep, l.Key)
	}
	for _, l := range live {
		typ := sanitize.Line(l.AgentType, maxSubagentType)
		var n int
		if err := t.tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM subagents WHERE session_id = ? AND key = ?`, sessionID, l.Key).Scan(&n); err != nil {
			return failIf("reconcile sub-agents of", sessionID, err)
		}
		var err error
		if n == 0 {
			var res sql.Result
			res, err = t.tx.ExecContext(ctx, `
UPDATE subagents SET key = ?, agent_id = ? WHERE rowid = (SELECT rowid FROM subagents
  WHERE session_id = ? AND state = 'running' AND agent_type = ? AND key NOT IN (SELECT value FROM json_each(?))
  ORDER BY started_at, rowid LIMIT 1)`, l.Key, l.Key, sessionID, typ, jsonList(keep))
			if err == nil {
				if adopted, _ := res.RowsAffected(); adopted == 0 {
					err = t.OpenSubagent(ctx, sessionID, l.Key, l.AgentType, l.Description, now)
				}
			}
		}
		if err != nil {
			return failIf("reconcile sub-agents of", sessionID, err)
		}
	}
	_, err := t.tx.ExecContext(ctx, `
UPDATE subagents SET state = 'finished', ended_at = ?, outcome = 'ended'
WHERE session_id = ? AND state = 'running' AND key NOT IN (SELECT value FROM json_each(?))`,
		formatTime(now), sessionID, jsonList(keep))
	return failIf("reconcile sub-agents of", sessionID, err)
}

// jsonList is keys as a JSON array, for json_each.
func jsonList(keys []string) string {
	b, _ := json.Marshal(keys) // a []string always marshals
	return string(b)
}

// ListSubagents returns each session's sub-agent rows, the newest
// maxSubagentRows first, by session id; a session with none is absent.
func (s *Store) ListSubagents(ctx context.Context) (map[string][]model.Subagent, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT session_id, key, agent_id, agent_type, description, state = 'running', started_at, ended_at, model, tokens_in, tokens_out, tool_calls, last_tool, outcome, chat != ''
FROM subagents ORDER BY started_at DESC, rowid DESC`)
	if err != nil {
		return nil, fail("list sub-agents", "", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]model.Subagent{}
	for rows.Next() {
		var id, started string
		var ended sql.NullString
		var sub model.Subagent
		if err = rows.Scan(&id, &sub.Key, &sub.AgentID, &sub.AgentType, &sub.Description, &sub.Running, &started, &ended,
			&sub.Model, &sub.TokensIn, &sub.TokensOut, &sub.ToolCalls, &sub.LastTool, &sub.Outcome, &sub.HasChat); err != nil {
			return nil, fail("list sub-agents", "", err)
		}
		sub.Failed = sub.Outcome == "failed"
		if len(out[id]) >= maxSubagentRows {
			continue
		}
		if sub.StartedAt, err = parseTime(sql.NullString{String: started, Valid: true}); err == nil {
			sub.EndedAt, err = parseTime(ended)
		}
		if err != nil {
			return nil, fail("list sub-agents", "", err)
		}
		out[id] = append(out[id], sub)
	}
	for _, subs := range out {
		slices.Reverse(subs) // oldest first, as they ran
	}
	return out, failIf("list sub-agents", "", rows.Err())
}

// ReopenSubagent makes a finished row with agentID running again: a resumed
// sub-agent makes tool calls after its SubagentStop, and nothing else reopens it.
// It reports whether a row was reopened, so the caller can count it as active again.
func (t *Tx) ReopenSubagent(ctx context.Context, sessionID, agentID string) (bool, error) {
	res, err := t.tx.ExecContext(ctx, `UPDATE subagents SET state = 'running', ended_at = NULL, outcome = '' WHERE session_id = ? AND agent_id = ? AND state = 'finished'`, sessionID, agentID)
	if err != nil {
		return false, failIf("reopen sub-agent of", sessionID, err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// LinkSubagent records agentID on the row keyed by the Agent call's tool_use
// id, when that row has none yet: the id its SubagentStop and the timeline use.
func (t *Tx) LinkSubagent(ctx context.Context, sessionID, key, agentID string) error {
	_, err := t.tx.ExecContext(ctx, `UPDATE subagents SET agent_id = ? WHERE session_id = ? AND key = ? AND agent_id = ''`, agentID, sessionID, key)
	return failIf("link sub-agent of", sessionID, err)
}

// UnlinkedSubagents are the keys of a session's rows that have no agent_id.
func (s *Store) UnlinkedSubagents(ctx context.Context, sessionID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key FROM subagents WHERE session_id = ? AND agent_id = ''`, sessionID)
	if err != nil {
		return nil, fail("list unlinked sub-agents of", sessionID, err)
	}
	defer func() { _ = rows.Close() }()
	var keys []string
	for rows.Next() {
		var k string
		if err = rows.Scan(&k); err != nil {
			return nil, fail("list unlinked sub-agents of", sessionID, err)
		}
		keys = append(keys, k)
	}
	return keys, failIf("list unlinked sub-agents of", sessionID, rows.Err())
}

// FinishSubagent marks a running sub-agent ended (no SubagentStop seen) and
// takes it off the session's active count. A row already finished is left alone.
func (s *Store) FinishSubagent(ctx context.Context, sessionID, key string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail("finish sub-agent of", sessionID, err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE subagents SET state = 'finished', ended_at = ?, outcome = 'ended' WHERE session_id = ? AND key = ? AND state = 'running'`, formatTime(now), sessionID, key)
	if err != nil {
		return fail("finish sub-agent of", sessionID, err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		if _, err = tx.ExecContext(ctx, `UPDATE sessions SET subagents_active = MAX(subagents_active - 1, 0) WHERE id = ?`, sessionID); err != nil {
			return fail("finish sub-agent of", sessionID, err)
		}
	}
	return failIf("finish sub-agent of", sessionID, tx.Commit())
}

// SubagentChat is the transcript kept for a finished sub-agent ("" when none).
func (s *Store) SubagentChat(ctx context.Context, sessionID, key string) (string, error) {
	var chat string
	err := s.db.QueryRowContext(ctx, `SELECT chat FROM subagents WHERE session_id = ? AND key = ?`, sessionID, key).Scan(&chat)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return chat, failIf("read sub-agent chat of", sessionID, err)
}
