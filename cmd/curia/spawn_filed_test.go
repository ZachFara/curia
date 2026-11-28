package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/mcp"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/testkit"
)

// spawnFiled stores a task filed by session by, at status.
func (f *spawnFixture) spawnFiled(by string, status model.TaskStatus) string {
	f.T.Helper()
	tk, err := f.St.FileTask(context.Background(), model.Task{
		Title: "Filed", Repo: f.Repo, BaseBranch: "main", Status: status, CreatedAt: f.Now,
		FiledBy: by, FiledReason: "noticed",
	}, 5)
	if err != nil {
		f.T.Fatal(err)
	}
	return tk.ID
}

// An agent never spawns an agent-filed task, whatever its status, whoever
// filed it (F5 amendment, Ruling 141); the user does.
func TestAgentSpawnRefusesFiledTasks(t *testing.T) {
	f := spawnNewFixture(t)
	own := f.spawnFiled("S1", model.TaskBacklog)
	other := f.spawnFiled("S2", model.TaskBacklog)
	createdReady := f.spawnFiled("S2", model.TaskReady)
	marked := f.spawnFiled("S2", model.TaskBacklog)
	f.Update(marked, func(tk *model.Task) { tk.Status = model.TaskReady }) // the owner marked it ready
	userTerminalAs(t, false)
	for _, id := range []string{own, other, createdReady, marked} {
		out, err := spawnRun(t, id)
		if err == nil || !strings.Contains(err.Error(), "filed by an agent: only the user spawns it") {
			t.Fatalf("agent spawn of %s = %v (%q), want the refusal", id, err, out)
		}
		f.WantNothingStarted(id)
	}
	userTerminalAs(t, true)
	if out, err := spawnRun(t, marked); err != nil {
		t.Fatalf("the user's spawn of a filed task: %v\n%s", err, out)
	}
}

// writeAgentConfig puts toml in the user's config file under the test home.
func writeAgentConfig(t *testing.T, toml string) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	p := configFile(home)
	if err = os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(p, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
}

// With agent.spawn on, an agent may spawn a ready task an agent filed
// (decision 0046 replaces Ruling 141); off, the refusal stands.
func TestAgentSpawnOfFiledTaskFollowsTheSwitch(t *testing.T) {
	f := spawnNewFixture(t)
	id := f.spawnFiled("S1", model.TaskReady)
	userTerminalAs(t, false)
	if _, err := spawnRun(t, id); err == nil || !strings.Contains(err.Error(), "filed by an agent: only the user spawns it") {
		t.Fatalf("switch off: %v, want the refusal", err)
	}
	writeAgentConfig(t, "[agent]\nspawn = true\n")
	if out, err := spawnRun(t, id); err != nil {
		t.Fatalf("switch on: %v\n%s", err, out)
	}
}

// userOrSwitch lets an agent through only for an action the user switched
// on, and keeps the user guard's message otherwise.
func TestUserOrSwitch(t *testing.T) {
	testkit.HookHome(t)
	userTerminalAs(t, false)
	if err := userOrSwitch("clean", "clean a task", "clean"); err == nil || !strings.Contains(err.Error(), "only the user may clean a task") {
		t.Errorf("off: %v", err)
	}
	writeAgentConfig(t, "[agent]\nclean = true\n")
	if err := userOrSwitch("clean", "clean a task", "clean"); err != nil {
		t.Errorf("on: %v", err)
	}
	if err := userOrSwitch("pause", "pause a task", "pause"); err == nil {
		t.Error("another action's switch let pause through")
	}
}

// mark_ready through the MCP actor changes only a task of the caller's repository.
func TestMCPActMarkReadyStaysInTheCallersRepository(t *testing.T) {
	f := spawnNewFixture(t)
	id := f.Task("Fix it", "Body.").ID
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	act := mcpAct(f.St, cfg, f.Fake, nil)
	if _, err = act(context.Background(), mcp.Caller{SessionID: "S1", Repo: "/elsewhere"}, "mark_ready", mcp.ActArgs{ID: id}); err == nil ||
		!strings.Contains(err.Error(), "another repository") {
		t.Fatalf("other repository: %v", err)
	}
	if got, err := act(context.Background(), mcp.Caller{SessionID: "S1", Repo: f.Repo}, "mark_ready", mcp.ActArgs{ID: id}); err != nil || got != id+" ready" {
		t.Fatalf("own repository: %q, %v", got, err)
	}
	if tk, _, _ := f.St.GetTask(context.Background(), id); tk.Status != model.TaskReady {
		t.Errorf("status = %s", tk.Status)
	}
}
