package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/config"
)

type acted struct {
	action string
	args   ActArgs
}

// actFixture is the tools with the real per-repository resolution: a user
// file in a temp dir and a repository (a directory holding .git) the caller
// works in.
type actFixture struct {
	*fixture
	user, repo string
	acts       []acted
}

func newActFixture(t *testing.T, userToml string) *actFixture {
	t.Helper()
	f := &actFixture{fixture: newFixture(t)}
	f.repo = t.TempDir()
	if err := os.Mkdir(filepath.Join(f.repo, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	f.user = filepath.Join(t.TempDir(), "config.toml")
	f.caller.Repo = f.repo
	f.setUser(strings.ReplaceAll(userToml, "REPO", f.repo))
	return f
}

func (f *actFixture) setUser(toml string) {
	f.t.Helper()
	if err := os.WriteFile(f.user, []byte(toml), 0o600); err != nil {
		f.t.Fatal(err)
	}
	f.tools = Tools(Deps{
		Store: f.st, Cfg: config.Default(), Now: func() time.Time { return f.now }, Log: slog.New(slog.DiscardHandler),
		Caller: func(context.Context) Caller { return f.caller },
		Agent:  func(repo string) config.Agent { return config.AgentFor(f.user, repo) },
		Act: func(_ context.Context, _ Caller, action string, a ActArgs) (string, error) {
			f.acts = append(f.acts, acted{action, a})
			return "done " + action, nil
		},
	})
}

var actCalls = map[string]struct {
	action string
	args   map[string]any
}{
	"mark_ready":      {"mark_ready", map[string]any{"id": "T-1"}},
	"spawn_task":      {"spawn", map[string]any{"id": "T-1"}},
	"pause_task":      {"pause", map[string]any{"id": "T-1"}},
	"resume_task":     {"resume", map[string]any{"id": "T-1"}},
	"clean_task":      {"clean", map[string]any{"id": "T-1"}},
	"approve_review":  {"approve_merge", map[string]any{"id": "R-1", "head": "abc123"}},
	"push_branch":     {"push", map[string]any{"id": "T-1"}},
	"answer_decision": {"answer_ticket", map[string]any{"id": "D-1", "option": "A"}},
}

// raiseOther stores D-1 raised by another session, for answer_decision.
func (f *actFixture) raiseOther() {
	f.t.Helper()
	f.as(otherInRepoA, func() { f.mustCall("request_decision", ticket(webhookQ)) })
}

func TestActionToolsRefuseWhenOffNamingTheSwitch(t *testing.T) {
	for tool, c := range actCalls {
		f := newActFixture(t, "")
		f.raiseOther()
		terr := f.wantError(tool, c.args, "switch_off")
		if !strings.Contains(terr.Message, "agent."+c.action+" ") || len(f.acts) != 0 {
			t.Errorf("%s: message %q, acts %v", tool, terr.Message, f.acts)
		}
	}
}

func TestActionToolsRunWhenOn(t *testing.T) {
	for tool, c := range actCalls {
		f := newActFixture(t, fmt.Sprintf("[agent]\n%s = true\n", c.action))
		f.raiseOther()
		m := f.mustCall(tool, c.args)
		if m["result"] != "done "+c.action || len(f.acts) != 1 || f.acts[0].action != c.action || f.acts[0].args.ID != c.args["id"] {
			t.Errorf("%s: result %v, acts %v", tool, m, f.acts)
		}
	}
}

func TestRepositoryOverrideBeatsTheGlobalSwitch(t *testing.T) {
	for tool, c := range actCalls {
		on := newActFixture(t, fmt.Sprintf("[agent.repos.\"REPO\"]\n%s = true\n", c.action)) // global off, repository on
		on.raiseOther()
		on.mustCall(tool, c.args)
		off := newActFixture(t, fmt.Sprintf("[agent]\n%s = true\n[agent.repos.\"REPO\"]\n%s = false\n", c.action, c.action)) // global on, repository off
		off.raiseOther()
		off.wantError(tool, c.args, "switch_off")
		if len(on.acts) != 1 || len(off.acts) != 0 {
			t.Errorf("%s: acts on=%v off=%v", tool, on.acts, off.acts)
		}
	}
}

func TestAnswerRefusesYourOwnTicket(t *testing.T) {
	f := newActFixture(t, "[agent]\nanswer_ticket = true\n")
	f.mustCall("request_decision", ticket(webhookQ)) // raised by the caller, S1
	f.wantError("answer_decision", map[string]any{"id": "D-1", "option": "A"}, "own_ticket")
	if len(f.acts) != 0 {
		t.Errorf("acted: %v", f.acts)
	}
}

func TestActionToolsCheckIDs(t *testing.T) {
	f := newActFixture(t, "[agent]\nspawn = true\napprove_merge = true\n")
	f.wantError("spawn_task", map[string]any{"id": "R-1"}, "invalid_arguments")
	f.wantError("approve_review", map[string]any{"id": "R-1"}, "invalid_arguments") // no head
}

func TestFileTaskOffWhateverTheLevelSays(t *testing.T) {
	f := newActFixture(t, "[agent]\ncreate_task = false\n")
	f.setUser("[agent]\ncreate_task = false\n[tasks.agent_filed]\nlevel = \"ready\"\n")
	if terr := f.wantError("file_task", fileArgs("x"), "switch_off"); !strings.Contains(terr.Message, "agent.create_task") {
		t.Errorf("message %q", terr.Message)
	}
	f.setUser(fmt.Sprintf("[agent]\ncreate_task = false\n[agent.repos.\"%s\"]\ncreate_task = true\n", f.repo))
	f.mustCall("file_task", fileArgs("x"))
}
