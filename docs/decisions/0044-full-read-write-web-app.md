# 0044. The web page becomes a full read-write web app

Status: accepted as direction (owner, tickets D-17 and D-18, 2026-11-28). Not designed or built yet; roadmap task W1 writes the design and revisits each limit below.

## Context

Decision 0036 (owner decision D-9) kept the F26 web page small on purpose: no script, reads plus three task moves and confirmed messages, and no answers, reviews, spawn or settings changes. It says that reversing D-9 means revisiting that record first. On 2026-11-28 the owner asked for almost all of Curia to be visible and usable from the browser.

## Decision

- D-17 = A: a read-write web UI inside `curia serve`, in the one binary. This reverses D-9.
- D-18 = A: authentication stays as 0036 has it, a per-device token on a loopback or Tailscale-only listener, because the owner wants setup to be as easy as possible for other users. A credential agents cannot read was considered and not chosen.
- `serve.web` and `serve.web_write` stay off by default and owner-only.

## Consequences

- Each 0036 limit (no script, no answers, reviews, spawn or settings writes, flat routes) is reopened by roadmap task W1, which must say for each one what replaces it and how a write is confirmed.
- An agent that can read a device token, or a stolen cookie, can do whatever the page allows. With a full app that is close to everything the owner can do, so the README's "not a security boundary" section must cover the web app.
- The roadmap (`docs/roadmap.md`) lists the web screens as tasks W2 to W6.
