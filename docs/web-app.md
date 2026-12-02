# The web app: screens, routes, registration

Design in decision 0045. Code lives in `cmd/curia/serve_web*.go` (package main) and `cmd/curia/webtmpl/`. Inspiration: a lanes-and-bars timeline, an Alto-style Today list, a ciwatch-style CI view.

## Screens

| Screen | Path | Task | Shows | Writes (held, then confirmed) |
| --- | --- | --- | --- | --- |
| Today | `/` | W2 | what needs you now: tickets to answer, sessions waiting, reviews ready, held messages; one line each, oldest first | answer a ticket |
| Sessions | `/sessions` | W2 | every session: state, repo, branch, sub-agents (expandable), recency, cost | none |
| Session zoom | `/session/{id}` | W3 | state and agent settings, tasks as a kanban (ready, running, done), its decisions, recent transcript, sub-agents | assign a task, send a message, answer a ticket |
| Review | `/review` (queue) and `/review/{id}` (one review) | W4 | the review queue; one review's pull request CI checks (ciwatch style), diff, comments | comment, approve, request changes |
| Charts | `/charts` | W5 | cost and time histograms as server-drawn SVG | none |
| Timeline | `/timeline` | W6 | lanes (one per task, and per session without a task) of working, waiting and idle bars from `curia time`, ticket and review markers, a now line, grouped by derived status (`?since=1h`, `6h`, `24h`, `7d`); a text table and the event table below | none |
| Board | `/board` | existing | backlog, ready, dropped (100 cards a column) | move a task, spawn a ready task |
| Decisions | `/decisions` | existing | decision log and open tickets | answer a ticket |
| Settings | `/settings` | existing | values, `(set)` for paths and commands | change an allowed key |

`/usage` stays as a redirect to `/charts`.

Until W2 lands, the scaffold keeps Board at `/` (Order 30) and Usage at `/usage` (Order 55); W2 moves Board to `/board` and takes `/`, W5 replaces the usage file with `/charts` (Order 50). The legacy `/task/move`, `/say/send` and `/say/confirm` routes remain (their tests pin them); new writes use `POST /w/<screen>/<action>` and `POST /w/confirm`. The event stream asks every panel to refetch each beat (5 s) until screens call `w.changed("<screen>/<panel>")`.

## Routes

- `GET <screen path>`: the full page.
- `GET /p/<screen>/<panel>`: an HTML fragment of one panel (what SSE tells the page to refetch).
- `POST /w/<screen>/<action>`: prepare a write (returns the held action). `POST /w/confirm`: run it.
- `GET /events`: the SSE stream; events are `panel: <screen>/<panel>` only.
- `GET /static/<file>`: embedded `app.js`, `web.css`, and a screen's own assets.
- `/login` as today.

All pass the checks in decision 0045 before a screen's code runs.

## Registration: one file per screen, no shared list

`cmd/curia/serve_web_screens.go` (the scaffold, written once before W2 to W6 start) holds the registry and is the only place that reads it; the server's `handles`, router and navigation are built from it. A screen is a file `cmd/curia/serve_web_<name>.go` that registers from its own `init`, like commands and dashboard views:

```go
func init() {
	registerWebScreen(webScreen{
		Name: "charts", Path: "/charts", Title: "Charts", Order: 50, // Order sets the nav position
		Page:    chartsPage,                                // func(*serveWeb, *webCtx) (template data)
		Panels:  map[string]webPanel{"cost": chartsCost},   // each is also an SSE panel name
		Writes:  nil,                                       // map[action]webWrite{Prepare, Run}
		Assets:  chartsAssets,                              // optional embed.FS, served at /static/
	})
}
```

- Duplicate names, paths or `Order` values panic at start-up (a test catches it), so two builders cannot collide silently.
- Orders: Today 10, Sessions 20, Board 30, Review 40, Charts 50, Timeline 60, Decisions 70, Settings 80. Zoom has no nav entry (`Order: 0`).
- A screen's template is its own `webtmpl/<name>.html`, embedded from its file; shared layout and `web.css` are edited only by the scaffold. Per-screen CSS goes in `webtmpl/<name>.css`, per-screen script in `webtmpl/<name>.js`.
- `Prepare` returns the exact text to show; `Run` calls the same package function the terminal command calls. A screen never writes the store itself and never builds its own guard.
- Data comes from `webCtx` (store, now, session, device); a screen needing a query the store lacks adds it in its own store file, not a shared one.
- Each screen file ships with a `_test.go` beside it, driven through the registry.

Order of work: the scaffold (registry, layout, CSP and header change, SSE hub, held-action store, nav) merges first and moves the existing five pages onto it; then W2 to W6 build in parallel, each adding only its own files.
