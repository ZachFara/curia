package hook

import (
	"context"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// trackPrompt keeps the session's permission prompts (MIT-627) in step with ev, on the transaction of its session
// update. A PermissionRequest opens one; Curia never answers it (Run prints nothing), so Claude Code asks as it
// would have. The hook cannot see the owner's answer, so it is inferred: the call's own PostToolUse or
// PostToolUseFailure (same tool and summary) means the prompt was allowed; a Stop, a UserPromptSubmit or a
// SessionEnd with the prompt still open means it was denied (a refusal lets the turn go on, so a call that never
// ran has no PostToolUse). Another call finishing says nothing: calls run side by side. An open prompt of a
// session that just stops (a crash) stays unknown.
func trackPrompt(ctx context.Context, tx *store.Tx, ev model.Event) error {
	switch ev.Kind {
	case model.PermissionRequest:
		return tx.AddPermissionPrompt(ctx, ev.SessionID, ev.ToolName, ev.ToolSummary, ev.At)
	case model.PostToolUse, model.PostToolUseFailure:
		return tx.AllowPermissionPrompt(ctx, ev.SessionID, ev.ToolName, ev.ToolSummary, ev.ToolUseID, ev.At)
	case model.Stop, model.UserPromptSubmit, model.SessionEnd:
		return tx.DenyOpenPermissionPrompts(ctx, ev.SessionID, ev.At)
	}
	return nil
}
