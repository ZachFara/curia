---
name: curia-tmux
description: Use when you run inside Curia's tmux setup (your session is a tmux pane the user can watch), before you run a long or interactive command, start a server, open another tmux window, or touch tmux settings, bindings or windows named curia-term-*.
---
<!-- curia:managed -->

# Working inside Curia's tmux

You run in a tmux pane. Curia mirrors that pane live on the Code page of its web app, and the owner may type a line or press Enter, Esc, Tab or the arrow keys there. Treat your pane as shared and visible.

- **Messages from the owner can arrive typed into your pane** as if they were your next prompt. Read them as the owner's words; a line ending `Wording simplified: call check_messages.` means call `check_messages`.
- **Keep the pane readable.** Run long commands (builds, servers, watchers) in the background with output sent to a file, then read the file. Do not leave an interactive program waiting for keys.
- **`curia-term-*` windows belong to the owner.** They are extra terminals opened from the Code page. Never type into them, close them or rename them.
- **Do not change tmux.** Leave its settings, key bindings, status line and hooks as they are: Curia's snippet (a block in the owner's tmux config) binds the dashboard, decision queue, next-session and message keys, and the window markers it sets are Curia's.
- **Do not open tmux windows or panes of your own** for work; use background processes in your pane.
