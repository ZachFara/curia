package mcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

func permFixture(t *testing.T, app bool, timeout time.Duration) (*store.Store, []Tool) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "curia.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, Tools(Deps{
		Store: st, Cfg: config.Default(), Now: time.Now, AppSession: app,
		Caller:            func(context.Context) Caller { return Caller{SessionID: "A1"} },
		PermissionTimeout: timeout, PermissionPoll: 5 * time.Millisecond,
	})
}

func permCall(t *testing.T, tl []Tool, id string) map[string]any {
	t.Helper()
	i := slices.IndexFunc(tl, func(x Tool) bool { return x.Name == "permission_prompt" })
	args := `{"tool_name":"Bash","input":{"command":"touch ` + id + `"},"tool_use_id":"` + id + `"}`
	res, terr := tl[i].Call(context.Background(), json.RawMessage(args))
	if terr != nil {
		t.Errorf("%s: %v", id, terr)
		return nil
	}
	b, _ := marshal(res)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func waitPending(t *testing.T, st *store.Store, n int) []store.AppPermission {
	t.Helper()
	for range 400 {
		ps, err := st.PendingAppPermissions(context.Background(), "A1")
		if err != nil {
			t.Fatal(err)
		}
		if len(ps) == n {
			return ps
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("never saw %d pending prompts", n)
	return nil
}

func TestPermissionModeAutoAllows(t *testing.T) {
	ctx := context.Background()
	st, tl := permFixture(t, true, 30*time.Millisecond)
	if err := st.UpsertSession(ctx, model.Session{ID: "A1", Cwd: "/x"}); err != nil {
		t.Fatal(err)
	}
	call := func(tool string) string {
		i := slices.IndexFunc(tl, func(x Tool) bool { return x.Name == "permission_prompt" })
		res, terr := tl[i].Call(ctx, json.RawMessage(`{"tool_name":"`+tool+`","input":{"file_path":"/x"}}`))
		if terr != nil {
			t.Fatal(terr)
		}
		d, _ := res.(permissionDecision)
		return d.Behavior
	}
	if err := st.SetSessionPermMode(ctx, "A1", "edits"); err != nil {
		t.Fatal(err)
	}
	if got := call("Edit"); got != "allow" {
		t.Errorf("Edit in edits mode = %s", got)
	}
	if got := call("Bash"); got != "deny" { // asked, nobody answered: timeout
		t.Errorf("Bash in edits mode = %s, want asked (timeout deny)", got)
	}
	_ = st.SetSessionPermMode(ctx, "A1", "all")
	if got := call("Bash"); got != "allow" {
		t.Errorf("Bash in all mode = %s", got)
	}
	if ps, _ := st.PendingAppPermissions(ctx, "A1"); len(ps) != 0 {
		t.Errorf("%d pending cards", len(ps))
	}
}

func TestPermissionToolOnlyForAppSessions(t *testing.T) {
	_, tl := permFixture(t, false, 0)
	if slices.ContainsFunc(tl, func(x Tool) bool { return x.Name == "permission_prompt" }) {
		t.Fatal("a terminal session sees permission_prompt")
	}
}

func TestPermissionAllowDenyAndConcurrent(t *testing.T) {
	st, tl := permFixture(t, true, time.Minute)
	type result struct {
		id string
		m  map[string]any
	}
	results := make(chan result, 3)
	for _, id := range []string{"u1", "u2", "u3"} {
		go func() { results <- result{id, permCall(t, tl, id)} }()
	}
	ps := waitPending(t, st, 3)
	now := time.Now()
	for _, p := range ps {
		var ok bool
		var err error
		if p.ToolUseID == "u2" {
			ok, err = AnswerPermission(context.Background(), st, p.ID, false, "no touching", "", now)
		} else {
			ok, err = AnswerPermission(context.Background(), st, p.ID, true, "", "", now)
		}
		if err != nil || !ok {
			t.Fatalf("answer %s: %v %v", p.ToolUseID, ok, err)
		}
	}
	for range 3 {
		r := <-results
		if r.id == "u2" {
			if r.m["behavior"] != "deny" || r.m["message"] != "no touching" {
				t.Errorf("u2: %v", r.m)
			}
			continue
		}
		in, _ := json.Marshal(r.m["updatedInput"])
		if r.m["behavior"] != "allow" || !strings.Contains(string(in), r.id) {
			t.Errorf("%s: %v", r.id, r.m)
		}
	}
	if ok, _ := AnswerPermission(context.Background(), st, ps[0].ID, false, "late", "", now); ok {
		t.Error("a second answer was accepted")
	}
}

func TestPermissionTimeoutDenies(t *testing.T) {
	st, tl := permFixture(t, true, 30*time.Millisecond)
	m := permCall(t, tl, "u1")
	if msg, _ := m["message"].(string); m["behavior"] != "deny" || !strings.Contains(msg, "did not answer") {
		t.Fatalf("got %v", m)
	}
	if ps, _ := st.PendingAppPermissions(context.Background(), ""); len(ps) != 0 {
		t.Errorf("still pending: %v", ps)
	}
}
