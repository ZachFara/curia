# 0049. A real terminal on the Code page: new dependencies

Status: accepted (owner decision D-42 (A), MIT-549)

## Context

The owner wants the Code page's terminal to be a real terminal, like VS Code's: typing, colours, cursor, resize, scrollback, vim and htop.

## Decision

- Each terminal tab is xterm.js in the page, joined by a WebSocket (`/code/pty`) to a PTY in `curia serve`. The PTY runs `tmux attach` to a grouped session (`curia-web-<id>`), so the browser has its own current window and the owner's tmux view never moves. Closing the socket kills only that grouped session; the window and the owner's session stay. Serve stops, every terminal closes.
- New Go modules (pure Go, MIT/BSD): `github.com/creack/pty` v1.1.24 (MIT) and `github.com/coder/websocket` v1.8.15 (ISC). Both are allowed for `cmd/curia` only in `.golangci.yml`.
- Vendored, minified, embedded in the binary and served from serve's own origin as `/static/vendor/*`: `@xterm/xterm` 5.5.0 and `@xterm/addon-fit` 0.10.0 (both MIT; licence texts beside them in `cmd/curia/webtmpl/vendor/`). The CSP stays `script-src 'self'`; D-20's one-script limit is lifted for this. xterm injects `<style>` elements, which `style-src 'self'` blocks, so app.js adopts their rules as constructed stylesheets; the CSP is not loosened.
- Switch: `serve.web_terminal` = `auto` (default: on only when serve listens on loopback), `on` or `off`. It also needs `serve.web_write` and `serve.web_code`: a terminal is typing. A repository file can never turn it on. The text mirror (MIT-545) is the fallback when it is off or the socket fails.
- Limits: four terminals per device, closed after 30 minutes with no traffic either way, an Origin equal to serve's own origin, only `curia-term-*` windows of a live session.
