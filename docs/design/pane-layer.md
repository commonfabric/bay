# Pane layer: bay over Rex or tmux

Written 2026-12-15. No code has been written. This is a proposal for
approval, from the docket item `borrow-from-rex`.

## The problem

Bay and the docket view run on tmux. tmux holds every agent's pane,
draws the status line, runs bay's key bindings and popups, and links a
bay's window beside the docket list.

Rex is a terminal app with a separate server that holds sessions,
windows and panes. Its app is built on the same core as Ghostty. Mike
wants to use the Rex app as his usual front end and drop Ghostty, for
three main reasons:

- The terminal's own scrollback, find, mouse selection and copy work in
  every pane. Under tmux, tmux owns the scrollback, and bay needs
  workarounds such as the binding that starts tmux's copy mode on a
  drag over a status page.
- The Rex server restores sessions, windows and panes after a restart.
- Rex has a JSON API and a stream of events, where tmux has command
  strings and polling.

Rex is closed and young, and its license is not published. Mike does
not want to be stranded if Rex becomes unavailable or its terms become
unfriendly. He also does not want to copy every Rex feature into a tmux
version in advance, because that would remove the reason to use Rex.

## The rule

Every use of Rex falls into one of three groups. Each group has its own
rule.

1. **Comfort.** This covers the Rex app, its rendering, scrollback,
   find, copy mode, mouse selection, notifications, sidebar and port
   forwarding. Bay uses these freely and copies none of them. If Rex
   goes away, Ghostty and tmux give back most of them.
2. **Operations bay performs.** This covers creating a pane, typing
   into it, reading it, showing it beside the list, and opening a
   popup. Bay performs them only through the pane layer described
   below. The layer contains only operations that tmux can also
   perform, even if less well. For each operation, this document says
   in one line how tmux does it. The tmux version exists today for the
   operations bay has now. A new operation gets its tmux code only when
   that code is cheap or when it is needed.
3. **State.** Rex may hold a copy of bay's state, never the only copy.
   Bay's records, git worktrees, docket's records and the agents' own
   transcripts stay the source. If Rex goes away, bay rebuilds every
   bay's panes under tmux from its own records, as it does today after
   a tmux restart.

A change that breaks one of these rules needs Mike's approval before it
merges.

## The shape

Each computer uses one implementation of the layer at a time, chosen by
a setting, `pane_backend`, with the values `tmux` (the default) and
`rex`. All bays on a computer use that implementation.

On a computer that uses Rex:

```
Rex app             the screen; replaces Ghostty
Rex server          holds the agents' panes
bay, pane layer     the Rex implementation
docket list         in a pane on the left, choosing what the right side shows
```

On any other computer, the stack is the same as today:

```
any terminal
tmux
bay, pane layer     the tmux implementation
docket list         on the left, as today
```

Work across computers stays in bay and docket. Bay on one computer
reaches bay on another over SSH, and docket syncs its records between
computers. See the proposal for running items on another computer
(commonfabric/bay#451). Rex plays no part in this. Rex is used only to
view panes on another computer: the Rex app connects to each
computer's Rex server over SSH. A computer that uses tmux can still be
viewed from the Rex app through a Rex pane that runs
`ssh <computer> -t tmux attach`.

## What bay uses tmux for today

| Where | What | Size |
|---|---|---|
| `internal/tmux` | The `Interface` used by the engine, the monitor, navigation and the CLI: sessions, windows, panes, typing, reading, options, popups, messages | 56 operations |
| `internal/docket/view.go` | The docket view's own commands, run directly: linking windows between sessions, key tables, a client inside the right pane, mouse bindings | 57 calls |
| `internal/cli/setup.go`, `internal/tmux/keybind.go` | The block bay writes into `~/.tmux.conf`: key bindings, the status line (`status-right` runs `bay status-line`), hooks | about 45 bindings and settings |
| `internal/palette/hotkeys.go`, `internal/engine/dock.go`, `internal/cli/docket.go` | Small direct uses: listing keys, opening a terminal that attaches to a dock, attaching to the view | 6 calls |
| tmux options | Markers stored on tmux objects: `@bay-waiting`, `@bay-placeholder`, `@bay-session-id`, `@bay-bell`, `@bay-address`, `@bay-dock-editor`, `@bay-launched`, `@bay-surface`, `@bay-recovery` | 9 markers |

`manifest.go` stores each surface's tmux pane and window ids. These ids
are opaque strings, so Rex's ids (`block:…`, `window:…`) fit them.

## What Rex offers that matters here

These were checked against Rex 1.0.1 and its documentation on
2026-12-14 and 2026-12-15.

- **Structure.** A server holds sessions. A session holds windows,
  which the app shows as tabs. A window holds panes, called blocks.
  Panes can also float in a layer above the window.
- **Moving panes.** A block can be taken out of its window and keep
  running (`session.detach_block`). It can then be placed beside any
  block in the same session (`session.move_block`). Moving and swapping
  work only within one session. A window whose last block is moved
  away closes.
- **Typing and reading.** `rex send`, `rex send-key` and `rex capture`
  work like `send-keys` and `capture-pane`. This was tried by hand.
- **Events.** `rex events --json` streams a session's events: a program
  exited or changed, a title changed, a bell rang. Programs can report
  "working", "done", "blocked" or "error" with an escape sequence
  (OSC 7501), and the app shows these on tabs and in its sidebar.
- **Configuration.** The server reads `~/.config/rex/init.lua`, which
  can `require` other files. It binds keys, including `alt+` and
  multi-key sequences such as `g>g`, and key modes, which work like
  tmux key tables. It defines custom actions that run commands
  (`rex.exec`).
- **Popups.** A floating layer runs a command, and the layer closes
  when its only block closes. The command palette, `rex.ui.input` and
  `rex.ui.pick` give prompts and pick lists.
- **No equivalents.** Rex has no status line and no key-value options
  on sessions, windows or panes. It has labels only. It has no way to
  show one window in two sessions.
- **No checks.** Rex's documentation says it has no accounts and no
  license checks.

## The layer

The layer is `internal/panes` (name to be settled in review). It speaks
in bay's terms, not tmux's. A dock is a group of bays, a bay has a
window, and a window has surfaces. The tmux implementation wraps the
present `internal/tmux` code. The Rex implementation calls the `rex`
command, as the tmux implementation calls `tmux`. Talking to Rex's
socket directly is left for later, if running a command per call
proves too slow.

### How docks and bays map

| Bay's term | tmux | Rex |
|---|---|---|
| Computer | one tmux server | one Rex server, with one session named `bay` |
| Dock | a session | a group that bay keeps in its records |
| Bay | a window in the dock's session | the bay's blocks. They are detached, which means in no window, except while the bay is shown |
| Surface | a pane | a block |
| Docket view | session `_docket`, with the list on the left and a tmux client on the right | one window in the `bay` session: the list's block on the left and the shown bay's blocks on the right |
| Record window, desk | windows in `_docket-aux` and `_docket-desk` | blocks in the `bay` session, detached while not shown |

All of a computer's bays share one Rex session because Rex moves panes
only within a session.

### Which bays are shown

Under tmux, the tmux server holds every bay's window whether or not
docket shows it. The docket list chooses which items to list, and hides
the others, such as items in closed areas and items that are back or
shelved. Bays that the list hides still run.

Rex windows cannot be hidden: each window is a tab in the app. Rex
blocks can be. A detached block is in no window, keeps running, and
still accepts typing and reading. This was tried by hand on Rex 1.0.1.
The Rex implementation therefore keeps every bay's blocks detached,
and the app shows only a few windows:

- the docket view: the list on the left, and the chosen bay on the
  right;
- any window that Mike opens for a bay on purpose, such as a bay kept
  in its own tab.

Showing bay X beside the list means three steps. First, detach the
blocks of the bay shown before. Then place X's blocks to the right of
the list's block, in X's arrangement. Then focus X's first surface.
That replaces tmux's window linking and the second tmux client in the
right pane. The docket list keeps full control of what is listed and
what is hidden, as under tmux.

A detached block has no position, so the bay's arrangement must be
kept somewhere. Bay stores each bay's arrangement in its records: the
order of the surfaces, which way each one splits, and their sizes.
Bay reads the sizes from Rex before it detaches the blocks.

### Operations

Each operation has its tmux and its Rex form. Every row has a tmux
form, which keeps rule 2.

| Operation | tmux | Rex |
|---|---|---|
| Open a dock | `new-session` | nothing to create; the dock is in bay's records |
| Close a dock | `kill-session` | close every block of the dock's bays |
| List docks and bays | `list-sessions`, `list-windows` | bay's records, checked against `session.list_blocks` |
| Open a bay, shown or hidden | `new-window` (with `-d` for hidden) | `session.new_block` for each surface (hidden), then place them to show the bay |
| Close a bay | `kill-window` | close each of its blocks |
| Rename or reorder a bay | `rename-window`, `move-window` | change bay's records only; the docket list shows the order |
| Hide a shown bay | link another window in its place | read the bay's arrangement, then `session.detach_block` for each surface |
| Add a surface beside another | `split-window` | `rex split -b <block> --split=<direction>` |
| Close a surface | `kill-pane` | `rex block close` |
| Start a program again in a surface | `respawn-pane` | close the block and open a new one in its place; record the new id |
| Type into a surface | `send-keys` | `rex send`, `rex send-key` |
| Read a surface | `capture-pane` | `rex capture --trim` |
| Find a surface's process | `#{pane_pid}` | `block call process` |
| Focus a surface or window | `select-pane`, `select-window` | `session.focus_block`, `session.focus_window` |
| Show a bay beside the list | link the window into `_docket-aux` and select it in the right pane's client | hide the bay shown before, then `session.move_block` for each of the bay's surfaces, in its arrangement |
| Show a status page or the desk | `respawn-window` in the record window | place the record block or the desk's block on the right, as for a bay |
| List every surface at once | `list-panes -a` (`PaneSnapshot`) | `session.list_blocks` |
| Learn that something changed | poll (`PaneSnapshot`, `capture-pane`) | `rex events --json -s bay`, with polling as the fallback |
| Open a popup | `display-popup -E` | a floating layer running the command; it closes when the command ends |
| Show a short message | `display-message` | the app's notice, if one can be raised from Lua; otherwise a short popup |
| Ask the client's width | `#{client_width}` | not needed once the status line is gone; the list asks its own pane's width |
| Which surface am I in | `TMUX_PANE`, `display-message -p` | `REX_BLOCK`, `rex whoami` |

### Markers

tmux options such as `@bay-waiting` and `@bay-placeholder` hold state
on tmux objects. Rex has no such options. Under rule 3, the Rex
implementation keeps these markers in a file of bay's own, keyed by
surface id, next to the manifest. The layer offers two operations for
this: set a marker, and read the markers of all surfaces.

The tmux implementation keeps using tmux options, because tmux's status
line and key bindings read them in place. `@bay-session-id`, which
detects a tmux server restart, has no Rex form. Rex restores its own
sessions, and bay compares block ids with the manifest instead.

### Keys

Bay's keys are defined in two places today: the bindings that setup
writes into `~/.tmux.conf`, and the docket view's `BayKey` table. Both
become one table in bay. Each entry has a key, an optional mode, and a
bay command. From that table bay writes either:

- the block in `~/.tmux.conf`, as today; or
- `~/.config/rex/bay.lua`, which `init.lua` loads with one `require`
  line that `bay setup` offers to add. Each entry becomes a
  `rex.bind`, a key mode for each tmux key table, and a custom action
  that runs the bay command with `rex.exec`.

Keys that move between surfaces of the shown bay map to Rex's own
actions, such as `pane.focus`. Keys that move between bays run a bay
command, as they do under tmux, because the bays are not Rex tabs.

### The status line

tmux's `status-right` runs `bay status-line`. Rex has no status line.
In the Rex implementation, the docket list is the full picture, as it
is in the docket view today. Bay sets the view window's label to the
shown bay's name and mark. No code of bay's depends on Rex's own tab
marks.

### Mouse

- **Clicks.** The status page and the list read clicks themselves from
  the terminal, so clicks work in Rex panes unchanged.
- **Focus.** Rex focuses the clicked pane by itself.
- **Resizing the list.** Dragging the border between panes resizes in
  Rex by itself.
- **Selecting text.** Rex selects text with the mouse in every pane.
  Where a program has asked for mouse clicks, as the status page does,
  it is not yet checked whether a plain drag or a Shift-drag still
  selects in Rex. If neither does, the status page asks for drag
  reports, draws its own selection and copies with OSC 52. That works
  under both implementations.

### Other computers

- Bay on each computer uses its own `pane_backend`.
- The Rex app connects to each Rex computer's server over SSH. Each of
  those servers runs its own `bay` session with the docket list on the
  left. Docket's sync keeps the records the same on every computer.
- To show an item on another computer, the list asks the app to switch
  to that computer's session (`rex -S <host> -C <client> do
  session.select`). This needs Rex's Remote Control setting, which is
  off by default.

## Leaving Rex

Leaving Rex on a computer takes these steps:

1. Set `pane_backend = tmux` on that computer.
2. Run `bay recover`. It opens each bay's window and surfaces under tmux
   from the manifest.
3. Agents start again, resuming their sessions where the agent supports
   it, such as `claude --resume`.
4. Open a terminal, such as Ghostty, and attach to tmux.

What is lost: the Rex app and its features. Nothing in bay's records,
docket's records or the worktrees is lost.

To keep this path working:

- the tmux implementation's tests run in CI, as they do today;
- every layer operation has a tmux form in the table above;
- any operation added later is added to that table in the same pull
  request.

To keep the risk small in time, keep the installed Rex version and turn
off the app's automatic updates. A newer version or license would then
not affect what is installed.

## Stages

Each stage is one pull request.

1. **Checks, no code.** Confirm Rex's license terms. Confirm the Mac
   server runs without a graphical login, which matters for a second
   Mac. Confirm in the Rex app how a plain drag and a Shift-drag behave
   on a status page. Confirm that detached blocks come back after the
   Rex server restarts; Rex's documentation says it restores sessions,
   tabs and panes, and does not mention detached blocks. Confirm how an
   agent redraws when its block is placed at a new size.
2. **Draw the layer, tmux only.** Add `internal/panes` with the
   operations above, implemented over `internal/tmux`. Move the docket
   view's direct tmux calls, the palette's and the dock opener's behind
   it. The behavior does not change. The existing tests and the tmux
   integration tests prove it.
3. **One key table.** Replace the two definitions of bay's keys with one
   table that writes the tmux block. The behavior does not change.
4. **Rex implementation, one computer.** Behind `pane_backend = rex`:
   bays as detached blocks in the `bay` session, each bay's arrangement
   in bay's records, surfaces, typing, reading, popups, markers in
   bay's file, the docket list beside the chosen bay, and keys written
   to `bay.lua`. This needs a trial by Mike.
5. **Events.** The Rex implementation follows `rex events` in place of
   polling. Polling remains the fallback.
6. **Other computers.** The list switches the app to another computer's
   session. This depends on running items on another computer
   (commonfabric/bay#451).

## Open questions

- **Detached blocks after a restart.** If the Rex server does not
  restore detached blocks, bay must keep every bay in a window that the
  app shows as a tab, which is more than 90 tabs on this computer
  today. The alternative is to rebuild hidden bays' blocks after each
  Rex restart, as bay rebuilds tmux windows today. Stage 1 checks this.
- **Messages.** It is not checked whether a Lua action can raise the
  app's notice. If it cannot, short messages become short popups.
- **Speed of the rex command.** Running the `rex` command once per call may be
  slower than bay needs on hot paths, such as `bay sync`'s snapshot of
  every pane. Stage 4 measures it.
