package main

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
)

// The New session screen (MIT-582): pick a folder, describe a task, start an app session there
// (D-45) with the text as its first prompt, then open it on the Code page. No hold: it is the
// owner typing, like Code's send box.

const codeNewMaxFolders = 8

type webCodeNew struct {
	Folders         []webFolder // recent folders, most recent session first
	Models, Efforts []string
}

// webFolder is one recent-folder row: Name in bold, Parent dimmed and shortened, Age since last use.
type webFolder struct{ Path, Name, Parent, Age string }

// codeNewSkip are scratch folders that are never offered as a place to work.
var codeNewSkip = []string{"/tmp", "/private/tmp", "/var/folders", "/private/var/folders"}

// codeNewFolders picks up to codeNewMaxFolders distinct, existing, non-temporary folders from
// sessions (most recently updated first); home is shortened to "~".
func codeNewFolders(ss []model.Session, home string, now time.Time) []webFolder {
	slices.SortStableFunc(ss, func(a, b model.Session) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	under := func(p, d string) bool { return p == d || strings.HasPrefix(p, d+"/") }
	// A home inside a scratch root (a test's temp home) must not hide itself.
	skip := slices.DeleteFunc(slices.Clone(codeNewSkip), func(d string) bool { return under(home, d) })
	if home != "" {
		skip = append(skip, home+"/Library/Application Support/Claude")
	}
	var out []webFolder
	seen := map[string]bool{}
	for _, s := range ss {
		// A scratch root itself is never listed, even when the home's root kept it off skip (Linux: /tmp).
		hidden := slices.Contains(codeNewSkip, s.Cwd) || slices.ContainsFunc(skip, func(d string) bool { return under(s.Cwd, d) })
		if len(out) >= codeNewMaxFolders || seen[s.Cwd] || hidden || codeFolderOK(s.Cwd) != nil {
			continue
		}
		seen[s.Cwd] = true
		parent := path.Dir(s.Cwd)
		if home != "" && (parent == home || strings.HasPrefix(parent, home+"/")) {
			parent = "~" + strings.TrimPrefix(parent, home)
		}
		out = append(out, webFolder{Path: s.Cwd, Name: path.Base(s.Cwd), Parent: parent, Age: ui.Age(s.UpdatedAt, now)})
	}
	return out
}

func webCodeNewPage(w *serveWeb, c *webCtx) (any, error) {
	ss, err := w.Store.ListSessions(c.Ctx, store.ListFilter{})
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	return webCodeNew{Models: codeModels, Efforts: codeEfforts, Folders: codeNewFolders(ss, home, c.Now)}, nil
}

// codeBlankView is a Code page with no session yet; New session is offered when app sessions can start.
func (w *serveWeb) codeBlankView() webCodeView {
	return webCodeView{Context: -1, CanNew: w.Write && w.Apps != nil}
}

// codeRoute runs a Code write: New session needs no session, every other route acts on one.
func (w *serveWeb) codeRoute(ctx context.Context, route, device string, f url.Values, now time.Time) (result, back string) {
	if route == "/code/start" {
		return w.codeNew(ctx, device, f, now)
	}
	if route == "/code/continue" {
		return w.codeContinue(ctx, device, f, now)
	}
	result, back = w.codeAction(ctx, route, device, f, now)
	if f.Get("back") == "/inbox" { // the Inbox answers permissions and messages in place
		back = "/inbox"
	}
	return result, back
}

var errCodeFolder = errors.New("the folder must be an absolute path of an existing directory")

// codeFolderOK is nil when dir is an absolute, clean path of an existing directory.
func codeFolderOK(dir string) error {
	if gitops.CheckPath(dir) != nil {
		return errCodeFolder
	}
	root, err := os.OpenRoot("/") // a Root cannot be left through ".." or a symlink out of it
	if err != nil {
		return errCodeFolder
	}
	defer func() { _ = root.Close() }()
	if fi, err := root.Stat(strings.TrimPrefix(dir, "/")); err != nil || !fi.IsDir() {
		return errCodeFolder
	}
	return nil
}

// codeNew starts the app session for POST /code/start. back is the new session's page, or this
// screen again with the reason in result.
func (w *serveWeb) codeNew(ctx context.Context, device string, f url.Values, now time.Time) (result, back string) {
	back = "/code/new"
	text, folder := strings.TrimSpace(f.Get("text")), strings.TrimSpace(f.Get("folder"))
	mdl, effort := f.Get("model"), f.Get("effort")
	switch {
	case !w.Code || w.Apps == nil:
		return "not started: " + errNoApps.Error(), back
	case text == "" || utf8.RuneCountInString(text) > codeMaxText:
		return "not started: describe a task (at most 2000 characters)", back
	case codeFolderOK(folder) != nil:
		return "not started: " + errCodeFolder.Error(), back
	case mdl != "" && !slices.Contains(codeModels, mdl), effort != "" && !slices.Contains(codeEfforts, effort):
		return "not started: unknown model or effort", back
	}
	m, err := planRelease(ctx, w.Store, "", folder, text, "", now)
	if err != nil {
		return "not started: " + sanitize.Line(err.Error(), 200), back
	}
	line := w.startApp(ctx, m, mdl, effort, now)
	got, _, _ := w.Store.GetMessage(ctx, m.ID)
	if got.ResultRef == "" {
		return "not started: " + line, back
	}
	w.record(ctx, device, "", "started an app session from New session", now)
	return line, "/code/" + url.PathEscape(got.ResultRef)
}
