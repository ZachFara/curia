package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/mcp"
)

// planFake is a stand-in taskapp that appends one line of arguments per call to a log; it never touches a
// Cairn database.
func planFake(t *testing.T) (cli, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "calls")
	cli = filepath.Join(dir, "taskapp")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + log + "'\n"
	if err := os.WriteFile(cli, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("chmod", "+x", cli).CombinedOutput(); err != nil {
		t.Fatalf("chmod: %v %s", err, out)
	}
	return cli, log
}

func TestMcpCairnTasksCreatesEachIssueLabelled(t *testing.T) {
	cli, log := planFake(t)
	ts := []mcp.PlanTask{{Title: "-- first", Body: "do it", Priority: 1}, {Title: "second", Priority: 3}}
	if err := mcpCairnTasks(cli)(context.Background(), "my-proj", ts); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Clean(log))
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	want := "issue create --project my-proj --label By AI --label For AI --priority 2 --description do it -- -- first"
	if len(lines) != 2 || lines[0] != want || !strings.Contains(lines[1], "--priority 4") {
		t.Errorf("calls:\n%s", b)
	}
	if err := mcpCairnTasks(cli)(context.Background(), "bad;slug", ts); err == nil {
		t.Error("a bad project slug was passed to the CLI")
	}
	if err := mcpCairnTasks("")(context.Background(), "p", ts); err == nil {
		t.Error("no CLI configured did not fail")
	}
}

func TestMcpCairnDescribeSetsProjectDescription(t *testing.T) {
	cli, log := planFake(t)
	if err := mcpCairnDescribe(cli)(context.Background(), "my-proj", "A tool."); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Clean(log)); strings.TrimSpace(string(b)) != "project set my-proj --description A tool." {
		t.Errorf("calls: %s", b)
	}
}
