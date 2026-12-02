package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ZachFara/curia/internal/attention"
	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/mcp"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/notify"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
)

// Limits of `curia mcp`.
const (
	// Events older than mcpPruneAge are pruned at start, in at most
	// mcpPruneBatches batches of mcpPruneBatch.
	mcpPruneAge     = 7 * 24 * time.Hour
	mcpPruneBatch   = 1000
	mcpPruneBatches = 10
	// At most one blocking-ticket notification per mcpNotifyEvery, across
	// every process.
	mcpNotifyEvery = 30 * time.Second
	// mcpNotifyTimeout bounds the bell and the macOS notification, which
	// run inside a tool call: notify.Exec has no timeout of its own.
	mcpNotifyTimeout = 5 * time.Second
)

// Seams: mcpExit ends the process with a failure code, mcpRun runs
// osascript and mcpGOOS is the platform. Tests replace them.
var (
	mcpExit            = os.Exit
	mcpRun  notify.Run = notify.Exec
	mcpGOOS            = runtime.GOOS
)

func init() {
	rootCmd.AddCommand(&cobra.Command{
		Use:   "mcp",
		Short: "Serve the decision and message tools over stdio (run by Claude Code)",
		Long: "A stdio MCP server, one per agent session, with " + mcpToolSummary() + ". The first nine never answer a ticket, send a message or approve a\n" +
			"review; the last eight act only when you switched the action on ([agent] in the config). With [ntfy] configured it also sends the queued phone pushes. Stdout\n" +
			"carries protocol messages only; errors go to the log file.",
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			if code := mcpServe(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout()); code != 0 {
				mcpExit(code)
			}
		},
	})
}

// mcpServe runs the server on in and out until in ends, and returns the
// exit code. Nothing but protocol messages is written to out.
func mcpServe(ctx context.Context, in io.Reader, out io.Writer) int {
	cfg, cfgErr := loadConfig()
	if cfgErr != nil {
		cfg = config.Default() // still log to the default log file
	}
	logger := slog.New(slog.DiscardHandler)
	if l, closeLog, err := openLog(cfg.LogPath); err == nil {
		logger = l
		defer func() { _ = closeLog() }()
	}
	if cfgErr != nil {
		logger.Error("mcp: config", "err", cfgErr.Error())
		return 1
	}
	st, err := openStore(cfg)
	if err != nil {
		logger.Error("mcp: open store", "err", err.Error())
		return 1
	}
	defer func() { _ = st.Close() }()
	mcpPrune(ctx, st, clock(), cfg.Activity, logger)
	kick, stopPush := pushStart(ctx, st, cfg, logger)
	defer stopPush() // before the store closes
	tm := newTmuxClient()
	srv := &mcp.Server{
		Name: "curia", Version: version, Instructions: mcp.Instructions, Log: logger,
		Tools: mcp.Tools(mcp.Deps{
			Store: st, Cfg: cfg, Now: clock, Log: logger,
			Caller:        mcpCaller(st, cfg.LogPath, logger),
			CurrentBranch: gitops.CurrentBranch,
			Notify:        mcpNotify(st, cfg, tm, logger, kick),
			Reviewed:      mcpReviewed(st, cfg, tm, logger, kick),
			Agent:         mcpAgent(),
			Act:           mcpAct(st, cfg, tm, logger),
			SkillGate:     mcpSkillGate(st),
			Cairn:         mcpCairnTasks(cfg.Cairn.CLI),
			CairnDescribe: mcpCairnDescribe(cfg.Cairn.CLI),
			AppSession:    os.Getenv("CURIA_APP_SESSION") != "", // set by an app session's MCP config
		}),
	}
	if err := srv.Serve(ctx, in, out); err != nil {
		logger.Error("mcp: serve", "err", err.Error())
		return 1
	}
	return 0
}

// mcpPrune deletes events older than mcpPruneAge, a batch at a time, until
// a batch deletes fewer than a full batch or mcpPruneBatches have run. The
// days they hold are rolled up first (day_rollups); when that fails nothing
// is pruned, and the next start tries again.
func mcpPrune(ctx context.Context, st *store.Store, now time.Time, act config.Activity, logger *slog.Logger) {
	if err := rollupRun(ctx, st, now, act); err != nil {
		logger.Error("mcp: roll up days", "err", err.Error())
		return
	}
	for range mcpPruneBatches {
		n, err := st.PruneEvents(ctx, now.Add(-mcpPruneAge), mcpPruneBatch)
		if err != nil {
			logger.Error("mcp: prune events", "err", err.Error())
			return
		}
		if n < mcpPruneBatch {
			return
		}
	}
}

// mcpCaller resolves who is calling, on every tool call (decision 36):
// CURIA_SESSION_ID as is; else the live session bound to TMUX_PANE; else
// CLAUDE_CODE_SESSION_ID when its row is live; else unknown. Repo is the
// session's, else mcpRepo's directory. CLAUDE_CODE_SESSION_ID goes stale after
// /clear while this process keeps running, which is why the pane comes first.
//
// Team membership is refreshed first (section 4.12), so a teammate is known
// as one before any view has run; TaskID and TeamRole come from the
// session row. With no teams directory the refresh costs one stat: it runs
// only when the caller's row still names a team, to clear it.
func mcpCaller(st *store.Store, logPath string, logger *slog.Logger) func(context.Context) mcp.Caller {
	return func(ctx context.Context) mcp.Caller {
		absent := mcpNoTeams()
		if !absent {
			mcpRefreshTeams(ctx, st, logPath, logger)
		}
		sess, id := mcpSession(ctx, st, logger)
		if absent && (sess.TeamID != "" || sess.TeamRole != "") {
			mcpRefreshTeams(ctx, st, logPath, logger)
			sess, id = mcpSession(ctx, st, logger)
		}
		c := mcp.Caller{SessionID: id, TaskID: sess.TaskID, Repo: sess.Repo, Pane: sess.Pane, TeamRole: sess.TeamRole, Branch: sess.Branch, Cwd: sess.Cwd}
		if c.Repo == "" {
			c.Repo = mcpRepo()
		}
		return c
	}
}

// mcpNoTeams reports whether Claude Code's teams directory is known not to
// exist, with one stat. Any other answer, failures included, leaves the
// decision to refreshTeams.
func mcpNoTeams() bool {
	dir, err := teamsDir()
	if err != nil {
		return false
	}
	_, err = os.Lstat(dir)
	return errors.Is(err, fs.ErrNotExist)
}

// mcpRefreshTeams runs refreshTeams, logging its error: a failed refresh
// leaves the stored team columns as they are, and the call goes on.
func mcpRefreshTeams(ctx context.Context, st *store.Store, logPath string, logger *slog.Logger) {
	if err := refreshTeams(ctx, st, logPath); err != nil {
		logger.Warn("mcp: refresh teams", "err", err.Error())
	}
}

// mcpSession finds the caller's session id and its row (zero when there is
// none).
func mcpSession(ctx context.Context, st *store.Store, logger *slog.Logger) (model.Session, string) {
	if id := os.Getenv("CURIA_SESSION_ID"); id != "" {
		sess, _, err := st.GetSession(ctx, id)
		if err != nil {
			logger.Warn("mcp: caller lookup", "err", err.Error())
		}
		return sess, id
	}
	if pane := os.Getenv("TMUX_PANE"); pane != "" {
		if sess, ok := mcpPaneSession(ctx, st, pane, logger); ok {
			return sess, sess.ID
		}
	}
	if id := os.Getenv("CLAUDE_CODE_SESSION_ID"); id != "" {
		sess, found, err := st.GetSession(ctx, id)
		if err != nil {
			logger.Warn("mcp: caller lookup", "err", err.Error())
		}
		if found && sess.State != model.StateEnded {
			return sess, sess.ID
		}
	}
	return model.Session{}, ""
}

// mcpPaneSession is the most recently updated session in pane, on the
// caller's tmux server, that is not ended.
func mcpPaneSession(ctx context.Context, st *store.Store, pane string, logger *slog.Logger) (model.Session, bool) {
	live, err := st.ListSessions(ctx, store.ListFilter{})
	if err != nil {
		logger.Warn("mcp: caller lookup", "err", err.Error())
		return model.Session{}, false
	}
	var best model.Session
	found := false
	socket := seenSocket(os.Getenv("TMUX")) // "" when TMUX is unset: matches only a session with no recorded server
	// live is in id order and only a strictly later UpdatedAt replaces
	// best, so a tie resolves to the lowest id.
	for _, s := range live {
		if s.Pane == pane && (s.Socket == "" || s.Socket == socket) && (!found || s.UpdatedAt.After(best.UpdatedAt)) {
			best, found = s, true
		}
	}
	return best, found
}

// mcpRepo is the repo of a caller with no repo of its own (Ruling 70):
// CLAUDE_PROJECT_DIR when set, otherwise the working directory, cleaned,
// required to be absolute and resolved with filepath.EvalSymlinks, because
// session rows store git's resolved top level and only the string is
// compared. Any failure means no repo, "". The server never runs git. Known
// cost: an unidentified caller started in a subdirectory of a repository
// gets that subdirectory as its repo, so repo-scoped precedent does not
// cross between it and sessions whose repo is the top level.
func mcpRepo() string {
	dir := os.Getenv("CLAUDE_PROJECT_DIR")
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return ""
		}
		dir = wd
	}
	dir = filepath.Clean(dir)
	if !filepath.IsAbs(dir) {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return ""
	}
	return resolved
}

// mcpNotify alerts the user to a new blocking ticket. First, whatever the
// bell does, it queues the ticket's phone pushes (pushEnqueue, nothing
// without ntfy) and kicks the push loop. Then: nothing when nothing
// would be sent (bell off or no pane, and macOS off or not darwin);
// otherwise, when this process wins the shared rate
// limit slot, a bell in pane and a macOS notification, bounded by
// mcpNotifyTimeout. Errors are logged, never returned.
func mcpNotify(st *store.Store, cfg config.Config, tm tmux.Client, logger *slog.Logger, kick func()) func(context.Context, model.Decision, string) {
	return func(ctx context.Context, d model.Decision, pane string) {
		if err := pushEnqueue(ctx, st, cfg, model.PushDecision, d.ID, clock()); err != nil {
			logger.Warn("mcp: queue push", "decision", d.ID, "err", err.Error())
		} else {
			kick()
		}
		// Claim the shared slot only when something will be sent, so a
		// ticket that rings nothing cannot silence the next one.
		bell := cfg.NotifyBell && pane != ""
		macOS := cfg.NotifyMacOS && mcpGOOS == "darwin"
		if !bell && !macOS {
			return
		}
		won, err := st.ClaimNotifySlot(ctx, clock(), mcpNotifyEvery)
		if err != nil {
			logger.Warn("mcp: claim notify slot", "err", err.Error())
			return
		}
		if !won {
			return
		}
		nctx, cancel := context.WithTimeout(ctx, mcpNotifyTimeout)
		defer cancel()
		if err := notify.Blocking(nctx, tm, mcpRun, mcpGOOS, cfg, d, pane); err != nil {
			logger.Warn("mcp: notify", "decision", d.ID, "err", err.Error())
		}
	}
}

// mcpReviewed follows a new review: it re-applies the window marker of the
// session that opened it (whether or not ntfy is configured), then queues
// the review's phone pushes and kicks the push loop. Errors are logged,
// never returned to the tool.
func mcpReviewed(st *store.Store, cfg config.Config, tm tmux.Client, logger *slog.Logger, kick func()) func(context.Context, model.Review, string) {
	return func(ctx context.Context, r model.Review, _ string) {
		mcpMarkWindow(ctx, st, tm, logger, r.SessionID)
		if err := pushEnqueue(ctx, st, cfg, model.PushReview, r.ID, clock()); err != nil {
			logger.Warn("mcp: queue push", "review", r.ID, "err", err.Error())
			return
		}
		kick()
	}
}

// mcpMarkWindow re-applies the attention marker of session's window,
// bounded by subprocessTimeout; a session with no window is skipped.
func mcpMarkWindow(ctx context.Context, st *store.Store, tm tmux.Client, logger *slog.Logger, session string) {
	sess, found, err := st.GetSession(ctx, session)
	if err != nil {
		logger.Warn("mcp: marker", "err", err.Error())
		return
	}
	if !found || sess.TmuxWindow == "" {
		return
	}
	actx, cancel := context.WithTimeout(ctx, subprocessTimeout)
	defer cancel()
	if err := attention.Apply(actx, tm, st, sess.TmuxWindow, sess.Socket); err != nil && !errors.Is(err, tmux.ErrNoWindow) {
		logger.Warn("mcp: marker", "window", sess.TmuxWindow, "err", err.Error())
	}
}

// mcpToolSummary is "N tools: a, b and c", from the registered tools, so
// the help cannot go stale when one is added.
func mcpToolSummary() string {
	var names []string
	for _, t := range mcp.Tools(mcp.Deps{}) {
		names = append(names, t.Name)
	}
	words := []string{"no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"}
	n := len(names)
	count := strconv.Itoa(n)
	if n < len(words) {
		count = words[n]
	}
	return count + " tools: " + strings.Join(names[:n-1], ", ") + " and " + names[n-1]
}
