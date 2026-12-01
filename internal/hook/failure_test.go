package hook_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/hook"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

// A failure event keeps its tool and a short sanitized reason, and the store
// reads it as an interrupted call for the timeline (MIT-437).
func TestFailureEventStoresToolAndShortReason(t *testing.T) {
	st, db := openWithRaw(t)
	env := (&fakeEnv{}).env("%3")
	run(t, st, env, model.SessionStart, payload("A", "", ""))
	body := payload("A", "", `,"tool_name":"Bash","tool_use_id":"toolu_f1","error":"Interrupted\n\u001b[31m`+strings.Repeat("x", 300)+`"`)
	run(t, st, env, model.PostToolUseFailure, body)

	var raw string
	if err := db.QueryRow(`SELECT payload FROM events WHERE kind = 'PostToolUseFailure'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var kept map[string]string
	if err := json.Unmarshal([]byte(raw), &kept); err != nil {
		t.Fatalf("stored payload %q: %v", raw, err)
	}
	if kept["tool"] != "Bash" || kept["tool_use_id"] != "toolu_f1" || strings.ContainsAny(kept["reason"], "\x1b\n") || len([]rune(kept["reason"])) > 100 {
		t.Errorf("stored payload = %q, want the tool and a sanitized reason of at most 100 runes", raw)
	}
	evs := activityOf(t, st, "A")
	if n := len(evs); n == 0 || evs[n-1].Kind != model.PostToolUseFailure || !evs[n-1].Interrupted {
		t.Errorf("activity events = %+v, want a failed PostToolUseFailure last", evs)
	}
}

// A StopFailure is read the same way, and its error text is the reason.
func TestStopFailureParsesErrorAsReason(t *testing.T) {
	ev, err := hook.Parse(model.StopFailure, []byte(`{"session_id":"s","error":"rate_limit"}`), "", t0)
	if err != nil || ev.Message != "rate_limit" {
		t.Errorf("Parse(StopFailure) = %q, %v, want reason rate_limit", ev.Message, err)
	}
	ev, err = hook.Parse(model.StopFailure, []byte(`{"session_id":"s"}`), "", t0)
	if err != nil || ev.Message != "" {
		t.Errorf("Parse(StopFailure) without error = %q, %v, want empty", ev.Message, err)
	}
}

func activityOf(t *testing.T, st *store.Store, id string) []usage.ActivityEvent {
	t.Helper()
	m, err := st.ActivityEvents(context.Background(), t0.Add(-time.Hour), "")
	if err != nil {
		t.Fatal(err)
	}
	return m[id]
}
