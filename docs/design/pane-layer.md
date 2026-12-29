# Pane layer: bay over Rex or tmux

Written 2026-12-15 and revised 2026-12-28. No code has been written.
This is a proposal for approval, from the docket item `borrow-from-rex`.

The revision follows `one-coherent-design.md` (commonfabric/bay#484,
2026-12-20). That design replaces docks and bays with items, tabs and
panes, and makes bay and docket one program. This document uses those
terms. Where it describes today's code, it says "dock" and "bay".

## The problem

Bay and the docket view run on tmux. tmux holds every agent's pane,
draws the status line, runs bay's key bindings and popups, and shows
the chosen item beside the docket list.

Rex is a terminal app with a separate server that holds sessions,
windows and panes. Its app is built on the same core as Ghostty. Mike
wants to use the Rex app as his usual front end and drop Ghostty, for
three main reasons:

- **The terminal's own features work in every pane.** Under tmux, tmux
  owns the scrollback, so the terminal cannot scroll, search or select
  in it directly. The docket view needs workarounds for this and for
  its second tmux client. It starts tmux's copy mode on a drag over a
  status page. It copies the root key table's mouse bindings into the
  right side's own key table. It checks every two seconds that the
  right side's client still shows the right session. In Rex, scrollback,
  find, mouse selection and copy are the terminal's own, and the view
  needs no second client.
- **Layouts survive a restart.** The Rex server restores sessions,
  windows and panes after a restart, with the same ids and the same
  placement. The programs in them do not survive: each pane starts
  again as a login shell (see "Results of stage 1").
- **Bay gets a cleaner interface.** Rex has a JSON API and a stream of
  events, where tmux has command strings and polling.

Rex is closed and young, and its license can be withdrawn at any time
(see "The license" below). Mike does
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
   into it, reading it, showing a tab beside the list, and opening a
   popup. Bay performs them only through the pane layer described
   below. The layer contains only operations that tmux can also
   perform, even if less well. For each operation, this document says
   in one line how tmux does it. The tmux version exists today for the
   operations bay has now. A new operation gets its tmux code only when
   that code is cheap or when it is needed.
3. **State.** Rex may hold a copy of bay's state, never the only copy.
   The item's record, git worktrees, the list of what runs in each pane,
   and the agents' own conversation files stay the source. If Rex goes
   away, bay rebuilds every tab under tmux from its own records, as it
   does today after a tmux restart.

A change that breaks one of these rules needs Mike's approval before it
merges.

## The shape

Each computer uses one implementation of the layer at a time, chosen by
a setting, `pane_backend`, with the values `tmux` (the default) and
`rex`. Every tab on a computer uses that implementation.

On a computer that uses Rex:

```
Rex app             the screen; replaces Ghostty
Rex server          holds the panes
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

Work across computers stays in bay and docket. Each item has one home
computer (`one-coherent-design.md`). Bay on one computer reaches bay on
another over SSH, and docket syncs its records between computers, as
the proposal for running items on another computer describes
(commonfabric/bay#451). Rex plays no part in this. Rex is used only to
view panes on another computer: the Rex app connects to each
computer's Rex server over SSH. A computer that uses tmux can still be
viewed from the Rex app through a Rex pane that runs
`ssh <computer> -t tmux attach`.

## What bay uses tmux for today

Counted on main at 7ed8e74, 2026-12-28.

| Where | What | Size |
|---|---|---|
| `internal/tmux` | The `Interface` used by the engine, the monitor, navigation and the CLI: sessions, windows, panes, typing, reading, options, popups, messages | 59 operations |
| `internal/docket/view.go` | The docket view's own commands, run directly: linking windows into `_docket-item`, the second tmux client in the right pane, key tables, mouse bindings | 62 calls |
| `internal/cli/setup.go`, `internal/tmux/keybind.go` | The block bay writes into `~/.tmux.conf`: key bindings, the status line (`status-right` runs `bay status-line`), hooks, and checks of the tmux version | about 45 bindings and settings, and 6 direct calls |
| `internal/cli/docket.go`, `internal/cli/quota_plan.go`, `internal/palette/hotkeys.go`, `internal/engine/dock.go` | Small direct uses: attaching to the view, listing panes, listing keys, opening a terminal that attaches to a dock | 5 calls |
| tmux options | Markers stored on tmux objects: `@bay-waiting`, `@bay-placeholder`, `@bay-session-id`, `@bay-bell`, `@bay-dock-editor`, `@bay-surface`, `@bay-start-pending` | 7 markers |

Bay's record keeps tmux's session, window and pane ids in
`record/docks/<dock>/state.json`, apart from the lasting record.
`one-coherent-design.md` keeps that split: facts true of one computer
only, such as pane ids, stay in a file that is not shared. Rex's ids
(`block:…`, `window:…`) go in the same place. Bay treats all these ids
as opaque strings.

Every five minutes, the monitor saves a list of what runs in each pane,
in `running/`: the pane's place, its folder, its item, and the agent's
program, login and conversation. `bay recover` resumes each pane's
conversation from that list. This list is the main reason that leaving
Rex loses no work.

## What Rex offers that matters here

Checked against Rex 1.0.1 and its documentation from 2026-12-14 to
2026-12-28. 1.0.1 is still the installed version.

- **Structure.** A server holds sessions. A session holds windows,
  which the app shows as tabs. A window holds panes, called blocks.
  Panes can also float in a layer above the window.
- **Moving panes.** A block can be detached, which means it is taken
  out of every window (`session.detach_block`). A detached block keeps
  running, takes no space in the app, and still accepts typing and
  reading. It can then be placed beside any block in the same session
  (`session.move_block`). Moving and swapping work only within one
  session. A window whose last block is moved away closes. These were
  tried by hand.
- **Typing and reading.** `rex send`, `rex send-key` and `rex capture`
  work like `send-keys` and `capture-pane`. This was tried by hand.
- **Events.** `rex events --json` streams a session's events: a program
  exited or changed, a title changed, a bell rang. Programs can report
  "working", "done", "blocked" or "error" with an escape sequence
  (OSC 7501), and the app shows these on tabs and in its sidebar.
- **Configuration.** The server reads `~/.config/rex/init.lua`, which
  can `require` other files. It binds keys, including `alt+` and
  multi-key sequences such as `g>g`. It has key modes, which work like
  tmux key tables. It defines custom actions that run commands
  (`rex.exec`).
- **Popups.** A floating layer runs a command, and the layer closes
  when its only block closes. The command palette, `rex.ui.input` and
  `rex.ui.pick` give prompts and pick lists.
- **No equivalents.** Rex has no status line. It has no key-value
  options on sessions, windows or panes, only labels. It cannot show
  one window in two sessions. It cannot hide a window: every window is
  a tab in the app.
- **No checks.** Rex's documentation says it has no accounts and no
  license checks.
- **Limits.** By default a server refuses a 65th window in a session,
  a 65th pane in a window, and a 1,025th block across all sessions
  (`rex server run --max-windows`, `--max-panes`, `--max-blocks`).
  Detached blocks count toward the block limit.

### The license

Rex's End User License Agreement (superlogical.com/terms, last updated
2026-12-18) says, in summary. This is a reading of the text, not legal
advice.

- Rex is free to use, personally or commercially, on any number of
  one's own devices, servers included. Paid plug-ins may be offered
  later.
- The source is not open. The license covers the executable only.
- The license is revocable. Superlogical may end it at any time by
  written notice, and the user must then destroy every copy. It also
  ends on any breach.
- Superlogical may change the terms by posting them; using Rex after
  that accepts them. Superlogical may change or discontinue any part of
  Rex without notice.
- The user may not use Rex to develop a product that could compete with
  Rex, directly or indirectly. Bay manages tmux sessions and windows,
  which overlaps with what Rex does. Mike ruled on 2026-12-28
  (`borrow-from-rex` q5) that bay is internal tooling that augments
  Rex and does not replace it or compete with it, so stage 5 may go
  ahead.

## The layer

The layer is `internal/panes` (name to be settled in review). It speaks
in the terms of `one-coherent-design.md`: an item has tabs, and a tab
has panes stacked top to bottom. The tmux implementation wraps the
present `internal/tmux` code. The Rex implementation calls the `rex`
command, as the tmux implementation calls `tmux`. Talking to Rex's
socket directly is left for later, if running a command per call
proves too slow.

### How the model maps

| Term | tmux | Rex |
|---|---|---|
| Host | one tmux server | one Rex server, with one session named `bay` |
| Item | the item's record; no tmux object | the item's record; no Rex object |
| Tab | a tmux window | the tab's blocks. They are detached, except while the tab is shown |
| Pane | a tmux pane | a block |
| Docket view | session `_docket`: the list on the left, and a second tmux client on the right that shows `_docket-item` | one window in the `bay` session: the list's block on the left, and the shown tab's blocks on the right |
| Status page, desk | windows in `_docket-item` and `_docket-desk` | blocks in the `bay` session, detached while not shown |

All of a computer's tabs share one Rex session, because Rex moves
panes only within a session.

This document uses the docket view's session names that Mike chose on
2026-12-28. The docket view's two sides are the list, on the left,
and the item side, on the right, which shows the item chosen in the
list. `_docket-item` holds the one window shown on the item side;
today it is called `_docket-aux`. Its `status` window shows a
status page; today it is called `record`. `_docket-computers` is new
and holds one viewer per computer (see "Other computers"). The rename
is done in `one-coherent-design.md` step 3.

### Which tabs are shown

Under tmux, the tmux server holds every tab's window whether or not
docket shows it. The docket list chooses which items to list, and hides
the others, such as items in closed areas and items that are back or
shelved. Their panes still run.

Rex windows cannot be hidden, but Rex blocks can. The Rex
implementation therefore keeps every tab's blocks detached, and the app
shows only a few windows:

- the docket view: the list on the left, and the shown tab on the
  right;
- any window that Mike opens for a tab on purpose, such as a tab kept
  in a window of its own.

Showing a tab takes three steps. First, detach the blocks of the tab
shown before. Then place the new tab's blocks to the right of the
list's block, top to bottom. Then focus the tab's first pane. This
replaces tmux's window linking and the second tmux client. The docket
list keeps full control of what is listed and what is hidden, as under
tmux.

A detached block has no position, so bay keeps each tab's arrangement.
`one-coherent-design.md` stacks a tab's panes top to bottom. The
arrangement is therefore the order of the panes and their heights. Bay
reads the heights from Rex before it detaches the blocks, and keeps
them with the tab's ids.

### Operations

Each operation has its tmux and its Rex form. Every row has a tmux
form, which keeps rule 2.

| Operation | tmux | Rex |
|---|---|---|
| Open a tab, shown or hidden | `new-window` (with `-d` for hidden) | `session.new_block` for each pane (hidden), then place them to show the tab |
| Close a tab | `kill-window` | close each of its blocks |
| Rename or reorder tabs | `rename-window`, `move-window` | the item's record only; the docket view's header of tabs shows the order |
| Show a tab beside the list | link the window into `_docket-item` and select it in the right pane's client | hide the tab shown before, then `session.move_block` for each of the tab's panes, top to bottom |
| Hide a shown tab | link another window in its place | read the heights, then `session.detach_block` for each pane |
| Add a pane to a tab | `split-window -v` | `rex split -b <block> --split=below` |
| Close a pane | `kill-pane` | `rex block close` |
| Start a program again in a pane | `respawn-pane` | close the block and open a new one in its place; record the new id |
| Type into a pane | `send-keys` | `rex send`, `rex send-key` |
| Read a pane | `capture-pane` | `rex capture --trim` |
| Find a pane's process | `#{pane_pid}` | `block call process` |
| Focus a pane | `select-pane` | `session.focus_block` |
| Show a status page or the desk | `respawn-window` in the `status` window | place the status page's or the desk's block on the right, as for a tab |
| List every pane at once | `list-panes -a` (`PaneSnapshot`) | `session.list_blocks` |
| Save the list of what runs in each pane | `list-panes -a`, then the agents' own files | `session.list_blocks` and `block call process`, then the agents' own files |
| Learn that something changed | poll (`PaneSnapshot`, `capture-pane`) | `rex events --json -s bay`, with polling as the fallback |
| Open a popup | `display-popup -E` | a floating layer running the command; it closes when the command ends |
| Show a short message | `display-message` | the app's notice, if one can be raised from Lua; otherwise a short popup |
| Ask the client's width | `#{client_width}` | not needed once the status line is gone; the list asks its own pane's width |
| Which pane am I in | `TMUX_PANE`, `display-message -p` | `REX_BLOCK`, `rex whoami` |

Stage 2 gave the layer these further operations. A group is the set of
tabs that tmux keeps in one session, such as a dock's session. The Rex
forms marked "to check" were not tried.

| Operation | tmux | Rex |
|---|---|---|
| Make, close, rename, list or find a group, and the current group | `new-session`, `kill-session`, `rename-session`, `list-sessions`, `has-session`, `display-message -p '#{session_name}'` | bay's record only; all tabs share the `bay` session |
| Is the host running, and when did it start | `list-sessions` succeeds; `#{start_time}` | `rex` reaches the server; the server's start time, to check |
| Open a tab without leaving the current one | `new-window -d` | as for a hidden tab: `session.new_block` for each pane |
| Move a tab after another, shown or not | `move-window -a`, with `-d` when not shown | the item's record only |
| Find the editor's tab | the window that holds `@bay-dock-editor` | the marker in bay's file, as for other markers |
| Draw a tab as needing attention | `window-status-style` | the docket list's mark, and the view window's label |
| Read the cursor's row in a pane | `#{cursor_y}` | to check |
| Find a pane's program | `#{pane_current_command}` | `block call process` |
| List the panes on screen now | `list-panes -a` with `#{session_attached}` and `#{window_active}` | the blocks of the shown tab, which bay placed |
| List bay's keys | `list-keys -T root` | bay's own key table, from which it writes `bay.lua` |
| Show a group in a terminal | `tmux attach -t <session>` | the Rex app on the `bay` session, to check |
| Ask the width the status line keeps | the widths of `status-left` and `status-right` | not needed once the status line is gone |

### Markers

tmux options such as `@bay-waiting` and `@bay-placeholder` hold state
on tmux objects. Rex has no such options. Under rule 3, the Rex
implementation keeps these markers in bay's file of facts true of one
computer, keyed by pane id. The layer offers two operations for this:
set a marker, and read the markers of all panes.

The tmux implementation keeps using tmux options, because tmux's status
line and key bindings read them in place. `@bay-session-id` tells bay
that the tmux server has restarted, and it has no Rex form. Rex
restores its own sessions, and bay compares block ids with its record
instead.

### Keys

Bay's keys are defined in two places today: the bindings that setup
writes into `~/.tmux.conf`, and the docket view's `BayKey` table. Both
become one table in bay. Each entry has a key, an optional mode, and a
bay command. From that table, bay writes one of two files:

- the block in `~/.tmux.conf`, as today; or
- `~/.config/rex/bay.lua`, which `init.lua` loads with one `require`
  line that `bay setup` offers to add. Each entry becomes a
  `rex.bind`. Each tmux key table becomes a key mode. Each bay command
  becomes a custom action that runs the command with `rex.exec`.

The keys are the ones `one-coherent-design.md` names: Option+h and
Option+l along the rows and tabs, Option+j and Option+k between panes,
and so on. Keys that move between the shown tab's panes map to Rex's
own actions, such as `pane.focus`. Keys that move between tabs or
items run a bay command, as they do under tmux, because tabs are not
Rex windows.

### The status line

tmux's `status-right` runs `bay status-line`. Rex has no status line.
In the Rex implementation, the docket list and its header of tabs are
the full picture, as in the docket view today. Bay sets the view
window's label to the shown item's name and mark. No code of bay's
depends on Rex's own tab marks.

### Mouse

- **Clicks.** The status page and the list read clicks themselves from
  the terminal, so clicks work in Rex panes unchanged.
- **Focus and the wheel.** Rex focuses the clicked pane and scrolls by
  itself. The copied mouse bindings that the docket view needs under
  tmux are not needed.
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
- To show an item whose home is another computer, the list asks the app
  to switch to that computer's session
  (`rex -S <host> -C <client> do session.select`). This needs Rex's
  Remote Control setting, which is off by default.

Which front end can show which computer:

| Front end | A computer on tmux | A computer on Rex |
|---|---|---|
| The Rex app | beside the list: a detached Rex block per computer runs `ssh -t <host> tmux attach -t _docket-item`, and is placed on the right when one of that computer's items is chosen | the computer's own `bay` session, by switching host; not beside this computer's list |
| A plain terminal, such as Ghostty | beside the list: a viewer pane per computer in `_docket-computers`, swapped into the right side | not possible: Rex has no text-based viewer. Bay can still read and type into the panes through `rex -S <host>` |

Showing another computer's item beside the list takes two choices: which
computer, then which of that computer's tabs. The second choice is made
by the other computer's own bay, in its own `_docket-item` session.
The first choice needs a viewer for each computer that is kept running
while it is not shown:

- under tmux, each viewer is a pane in a window of `_docket-computers`,
  and choosing a computer swaps its viewer into the right side;
- under Rex, which cannot hide a window, each viewer is a detached
  block, and choosing a computer places its viewer on the right with
  `session.move_block`, as for a tab.

A computer on Rex cannot be shown beside another computer's list. A
Rex block belongs to the server that runs it, and Rex has no viewer
that runs inside another terminal, so there is nothing to attach to.
The Rex app shows that computer by switching to its host, where that
computer's own list runs on the left.

The viewers over SSH belong to commonfabric/bay#451, which designs how
items on another computer are seen. This design only needs the layer to
hold a viewer as it holds a tab.

## Leaving Rex

Leaving Rex on a computer takes these steps:

1. Set `pane_backend = tmux` on that computer.
2. Run `bay recover`. It opens each tab under tmux from the record, and
   resumes each pane's conversation from the newest list of what ran in
   each pane: `claude --resume`, `codex resume`, or
   `agy --conversation`, under the login it ran under.
3. Open a terminal, such as Ghostty, and attach to tmux.

What is lost: the Rex app and its features. Nothing in the items'
records, the worktrees or the agents' conversations is lost.

To keep this path working:

- the tmux implementation's tests run in CI, as they do today;
- the list of what runs in each pane is saved under both
  implementations;
- every layer operation has a tmux form in the table above;
- any operation added later is added to that table in the same pull
  request.

Keeping the installed Rex version and turning off automatic updates
protects against a change in what Rex does, because Rex has no license
checks. It does not protect against a change in the terms: if
Superlogical ends the license, Rex must be removed. The way out above is
therefore the real protection, and it must stay quick.

## Stages

Each stage is one pull request. `one-coherent-design.md` step 3, "tabs
on screen", rewrites the docket view's use of tmux. The stages below
are arranged so that work is not done twice, and so that as many as
possible can run at the same time.

1. **Checks, no code.** Done on 2026-12-28, except three checks: the
   Mac server without a graphical login, which needs a second Mac, and
   mouse selection and redrawing, which need the Rex app and move to
   stage 5's trial. See "Results of stage 1".
2. **The layer under the engine and the monitor, tmux only.** Can start
   now. Add `internal/panes` with the operations above, over
   `internal/tmux`. Move the engine, the monitor, navigation, the CLI
   and the small direct uses behind it, and move the markers behind its
   two marker operations. The behavior does not change. The existing
   tests and the tmux integration tests prove it.
3. **The docket view through the layer.** Done as part of
   `one-coherent-design.md` step 3. That step builds tabs on screen
   against the layer, rather than against tmux, so the view is not
   rewritten twice.
4. **One key table.** Done with stage 3, since step 3 sets the keys.
   One table writes the tmux block. The behavior does not change.
5. **Rex implementation, one computer.** After stages 1 to 4. Behind
   `pane_backend = rex`: tabs as detached blocks in the `bay` session,
   their arrangement in bay's file, panes, typing, reading, popups,
   markers, the list of what runs in each pane, the docket list beside
   the shown tab, and keys written to `bay.lua`. This needs a trial by
   Mike.
6. **Events.** The Rex implementation follows `rex events` in place of
   polling. Polling remains the fallback.
7. **Other computers.** The list switches the app to another computer's
   session. This depends on running items on another computer
   (commonfabric/bay#451).

## Results of stage 1

Checked on 2026-12-28 with Rex 1.0.1, on a private Rex server with its
own socket and state folder, so that Mike's own Rex sessions were not
touched.

- **Detached blocks survive a restart.** After the server stopped and
  started again, a detached block came back detached, with the same id.
  A placed block came back in its place. This was true both when the
  server was killed and when it was stopped with `rex server stop`.
- **Programs do not survive a restart.** Each block came back running a
  new login shell. Rex's log says it does not replay the command a
  block was created with. The screen and scrollback from before were
  gone. After `rex server stop`, the shell started in the folder the
  block had been in. After the server was killed, it started in the
  home folder.
- **What follows for bay.** A Rex restart is like a tmux restart for the
  programs, and unlike it for the layout. Bay resumes each pane's agent
  from the list of what runs in each pane, as `bay recover` does under
  tmux. Because the ids and placement survive, bay types the resume
  command into the same block instead of making new ones. Rex's own way
  to restart programs (resume rules, OSC 7577) is not needed, which
  keeps rule 3: the list of what runs in each pane stays the source.
- **The license.** See "The license" above.

## Open questions

- **The Mac server without a graphical login.** Not checked: no
  second Mac was reachable on 2026-12-28. `rex server install` supports
  only Linux and Windows, and Rex's documentation describes no way to
  start the Mac server at boot. Over SSH, Rex starts the user's
  personal server when none is running, which may be enough. This
  matters only for a second Mac.
- **Mouse selection on a status page.** Not checked; it needs the Rex
  app. It can be checked in stage 5's trial.
- **Redrawing at a new size.** Partly checked. Without an app
  connected, a block keeps its size when it is detached and placed
  again (80 by 24), and the program receives no resize. With the app,
  the app sets the size of the panes it shows; Rex reports a change of
  size as an event (`size_changed`), and programs receive the usual
  resize signal. How agents redraw is checked in stage 5's trial.
- **Messages.** It is not checked whether a Lua action can raise the
  app's notice. If it cannot, short messages become short popups.
- **Speed of the rex command.** Running the `rex` command once per call
  may be slower than bay needs on frequent paths, such as the snapshot
  of every pane that `bay sync` takes. Stage 5 measures it.
