# 0045. The web app: what replaces each 0036 limit

Status: proposed (roadmap task W1, MIT-377). Builds on 0044 (owner D-17, D-18) and revises 0036. Open tickets, all in assume mode: D-20 (script), D-21 (live updates), D-22 (which writes). If the owner overrides one, revert the screens built on it.

## Decision

Each 0036 limit, what replaces it, why:

| 0036 limit | Replaced by | Why |
| --- | --- | --- |
| No script | One embedded `app.js` plus small per-screen files, all served by the binary at `/static/`. CSP `script-src 'self'; connect-src 'self'`, no inline script, no `eval`, no external asset. The script builds text with `textContent`; it only swaps in HTML the server rendered with `html/template`. Every page still works as plain forms with the script off. (D-20) | Live panels, the held-action confirm and the timeline need it. Same-origin only means an injected tag cannot load code. |
| `<meta refresh>` | SSE stream `GET /events`: the server sends only "panel X changed", the page refetches that fragment. If the stream drops, the script polls every 10 s. At most 4 streams per session, a write deadline per event, closed when the session or device dies. (D-21) | `net/http` does SSE without a dependency; refetching keeps data out of the stream. |
| No answers | Answer a decision ticket from the Today list and the zoom screen. Held, then confirmed (below). | The most useful phone action. |
| No reviews | PR review screen (W4): read the diff, add a comment, approve or request changes. Merge is not on the web. | A review is reversible; a merge is not. |
| No spawn | Spawn from a ready task, and assign a task to a session, held then confirmed. Auto-spawn eligibility still never changes from the web. | D-17 asks for it. |
| No settings writes | Only keys whose `keyPolicy` allows a user-level change, and never a path or command key (`db_path`, `log_path`, `obsidian.dir`, `editor`, `costlens.analyzer`: they run code or point at files). Those stay `(set)` or `(default)`. `serve.web` and `serve.web_write` cannot change from the web. | A stolen cookie must not become code execution. |
| Flat routes | One screen per path prefix (`/sessions`, `/sessions/{id}`, `/review/{pr}`, `/charts`, `/timeline`, `/board`, `/decisions`); fragments under `/p/<screen>/<panel>`; writes under `/w/<screen>/<action>`; `/events`; `/static/`. Registered by each screen's own file (see `docs/web-app.md`). | W2 to W6 must build in parallel without editing one list. |
| No transcript, diff or ticket text | Shown, only on the zoom and review screens and the decision screen, never in lists, titles, SSE events or logs. Always passed through `sanitize` and escaped, bounded (last 50 turns, 2000 diff lines, 8 KiB per message), and never the raw tool input of a Bash call. | The owner wants to read what an agent is doing. Text from agents is untrusted: it is escaped and cannot run. |

Everything else in 0036 stands: off by default (`serve.web`, `serve.web_write`), the device token and cookie, in-memory sessions (max 64), the Host and Origin check, 5 wrong tokens a minute per address, 8 KiB bodies, the row caps, `nosniff`, `DENY`, `no-store`.

## How every write is confirmed and protected

1. A write never acts on the first request. `POST /w/<screen>/<action>` validates and stores a held action in memory (session id, action, exact text of what will happen, 10 minute expiry) and returns it for display: "Send to session ab12: ...", "Spawn task MIT-12 in repo X". `POST /w/confirm` with the held id executes it through the same package call the terminal command uses (`deliver`, `lifecycle`, store), never a second implementation. This is 0036's message hold, made general. (D-22)
2. Not on the web, ever: merge, clean, restore, install, uninstall, token and device management, `serve.*` keys. They need a person at a terminal.
3. Every POST needs: the exact `Origin` header (now required, not only checked when sent), `Sec-Fetch-Site: same-origin` when the browser sends it, `Content-Type` form or `application/json` only, a live session, the session's CSRF token (form field or `X-CSRF` header), and the rate limit. A confirm also needs the held action to belong to the same session.
4. Limits: 20 prepare or confirm requests a minute per device (shared), 5 wrong tokens a minute per address, 300 reads a minute per session, 4 streams per session, 8 KiB bodies, at most 20 held actions per session.
5. The `Referrer-Policy` is now `same-origin`, not `no-referrer`: browsers send `Origin: null` on a POST from a `no-referrer` page, which broke every form. The page still sends no referrer off the site.
6. Every confirmed write is logged with device, action and target (no body text) and appears in the audit trail (W6).

## Consequences

- A stolen cookie or an agent that reads a device token can answer tickets, spawn, comment on and approve a review, assign work, and change non-path settings, but not merge, delete or run a command. The README's "not a security boundary" section must say so.
- `servewebCSP` gains `script-src` and `connect-src`; the old tests asserting "no script" change with it.
- `AGENTS.md` ("Web routes") and the README "The web page" paragraph and known limit need an update when the scaffold lands (shared files).
- Unverified, as in 0036: behind `tailscale serve` the rate limiter sees one address; SSE through it is untried; the app has never been opened on a phone.

## Amendment (MIT-429, 2026-11-29): writes on by default

The owner, on the Talk page: "I can't type into the talk page. If this is off, it should be on by default." `serve.web_write` now defaults to `true`; an explicit `serve.web_write = false` in the user file still turns it off. Nothing else in this record changes: every write stays held until confirmed, and the device token or loopback, the Origin and Sec-Fetch-Site checks, the CSRF token and the rate limit still apply to every POST. `serve.web` stays off by default, so the page is still not reachable until the owner turns it on.
