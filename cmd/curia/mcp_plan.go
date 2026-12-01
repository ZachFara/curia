package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/ZachFara/curia/internal/mcp"
	"github.com/ZachFara/curia/internal/task"
)

// The plan tools' Cairn side (MIT-507, D-25): a plan's tasks are created in the Cairn project through the
// Cairn CLI, labeled For AI so the import brings them back, and By AI. Never the database.

var errNoCairnCLI = errors.New("cairn.cli is not set")

// cairnPriority maps P1 to P3 onto Cairn's 2 high, 3 medium, 4 low (the inverse of the import's map).
var cairnPriority = map[int]string{1: "2", 2: "3", 3: "4"}

func cairnCheck(cli, project string) error {
	if cli == "" {
		return errNoCairnCLI
	}
	if !cairnProjectRe.MatchString(project) {
		return fmt.Errorf("cairn project %q is not a slug or name", project)
	}
	return nil
}

// mcpCairnTasks is mcp.Deps.Cairn. shortcut: needs between a plan's tasks are not written to Cairn (the CLI
// has no relation command); upgrade when it has one.
func mcpCairnTasks(cli string) func(context.Context, string, []mcp.PlanTask) error {
	return func(ctx context.Context, project string, ts []mcp.PlanTask) error {
		if err := cairnCheck(cli, project); err != nil {
			return err
		}
		for _, t := range ts {
			args := []string{
				"issue", "create", "--project", project, "--label", "By AI", "--label", task.CairnLabel,
				"--priority", cairnPriority[t.Priority], "--description", t.Body, "--", t.Title,
			}
			if _, err := cairnRun(ctx, cli, args...); err != nil {
				return err
			}
		}
		return nil
	}
}

// mcpCairnDescribe is mcp.Deps.CairnDescribe: `taskapp project set <slug> --description`.
func mcpCairnDescribe(cli string) func(context.Context, string, string) error {
	return func(ctx context.Context, project, text string) error {
		if err := cairnCheck(cli, project); err != nil {
			return err
		}
		_, err := cairnRun(ctx, cli, "project", "set", project, "--description", text)
		return err
	}
}
