# Pi with MyGo

A native desktop interface for the [pi coding agent](https://github.com/earendil-works/pi), built with [MyGo](https://mygo.run). It uses MyGo's native UI rather than a webview.

## Requirements

- Go 1.27 or later.
- `pi` installed for the current user.
- macOS 13 or later, Windows, or Linux with GTK 3.

The app searches `PATH`, npm, nvm, fnm, bun, pnpm, mise, and Homebrew locations for `pi`. It runs `pi --mode rpc` and uses your existing pi configuration.

## Develop

```sh
go tool mygo dev
```

MyGo rebuilds and restarts the app when Go code changes.

## Verify

```sh
go tool mygo vet .
CGO_ENABLED=0 go test ./...
```

## Build

```sh
go tool mygo build
open "build/darwin-arm64/Pi.app"
```

The build path depends on your platform. Run `go tool mygo build -h` for cross-compilation and packaging options.

## What it does

- Discovers new projects from `~/.pi/agent/sessions` on every launch.
- Adds and removes project folders without changing pi's session files.
- Shows recent chats, reveals older chats, and archives chats in app-owned state.
- Loads existing history directly from session files.
- Streams assistant Markdown, thinking, tool calls, and tool output.
- Attaches images from the picker, clipboard, or drag and drop, with a horizontally scrolling thumbnail strip and hover-to-remove controls.
- Keeps background turns running when you switch chats.
- Steers a running turn with an immediate user bubble marked Queued until pi delivers it, or queues a follow-up for after it finishes. The follow-up queue shows above the composer, one row per message with a Steer that sends it ahead of the queue and its own edit and delete, and scrolls to the newest when it outgrows its box. Nothing queued is lost to a stop, a quit or pi exiting: it survives a restart and goes with the chat's next turn.
- Pages older transcript entries into view.
- Selects models and thinking levels from your pi configuration.
- Copies and edits sent messages. Editing branches and resends the revised message.
- Forks a conversation from an assistant response.
- Shows the session branch tree and switches branches while pi is idle.
- Shows the current project's Git branch.
- Embeds a shell in a resizable pane. Each chat keeps its own terminal tabs and whether its terminal pane is open, which starts closed. Toggle the pane with `Cmd+J` on macOS or `Ctrl+J` elsewhere, or Ctrl+&#96; anywhere. Use the `+` beside the tabs to open one, and the close button on hover or right-click to close a tab.
- Saves projects, archive state, sidebar size, and window geometry across launches.

The app writes its state to MyGo's per-user data directory. Its branch commands are installed at `~/.pi/pi-mygo/branch-extension.mjs`. Pi session files remain under `~/.pi/agent/sessions`.

## Keyboard shortcuts

- `Cmd+B` on macOS or `Ctrl+B` elsewhere toggles the sidebar.
- `Cmd+J` on macOS or `Ctrl+J` elsewhere toggles the terminal, as does Ctrl+&#96;.
- `Cmd+N` on macOS or `Ctrl+N` elsewhere creates a chat in the current project.
- `Enter` sends a message. While pi is working, it steers the current turn instead. `Shift+Enter` inserts a new line.
- `Alt+Enter` queues a follow-up for after the current turn finishes, and while pi is idle it inserts a new line as `Shift+Enter` does. `Cmd+Enter` on macOS or `Ctrl+Enter` elsewhere does the same.
- `Escape` cancels message editing. While pi is working it stops the turn instead: the queue waits in the queue for the next turn, then pi aborts. The send button becomes the stop button while pi works; steering and queueing are keyboard-only.

Right-click a project, chat, or message for its context menu.

## Layout

- `main.go` creates the native window and application lifecycle.
- `internal/app` owns the interface, chat state, and background jobs.
- `internal/pi` implements the RPC client, session reader, and executable lookup.
