# 0048. The Code panel: a session's conversation in the browser

Status: accepted (owner, in chat, 2026-11-29: a chat view of a session's conversation, and typing sends straight in, like Claude Code). Amends 0045's "no transcript text on the web" for this one screen.

## Decision

- **Screen.** `/code` (nav order 18) opens the most recent live session; `/code/{id}` shows any session. It reads the last 200 entries of the session's transcript (`?before=<byte offset>` loads earlier ones): the owner's prompts, Claude's text, each tool call as one line (name and a short argument), an error marker for a failed tool call, and the answer to an AskUserQuestion. Tool results are otherwise not shown. Text goes through `internal/sanitize`, is bounded per entry, escaped, and fenced code is shown as `<pre>`; no markdown engine.
- **Typing.** `POST /code/send` delivers at once through the one typing path (`deliver.Message`), as a message from the owner, with no hold and no second confirmation. It needs `serve.web_write`, the same Origin, CSRF, device-session and rate-limit checks as every web write, and a live session.
- **Off switch.** `serve.web_code` (default true). When false the screen leaves the nav and `/code`, its panels and `/code/send` answer 404.

## Risks

- A transcript can hold a secret an agent printed or read. The page is loopback by default and needs a device token otherwise; `serve.web_code = false` removes the only route that shows transcript text.
- A sent message cannot be taken back. That is the owner's choice: the box types like Claude Code's own prompt. Held confirmation remains for Talk and the session page.

## Consequences

`webScreen.Off` lets any screen hide itself behind a switch. `transcript.Chat` is the reader.
