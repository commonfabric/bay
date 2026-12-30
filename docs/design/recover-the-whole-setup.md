# Recover the whole setup from one record

Written 2026-12-15 for the docket item recover-the-whole-docket-setup.
No code has been written. Every decision below comes from the owner's
answers to the item's questions q1 to q12, or from the decisions d10
and d11 recorded on the item.

## Problem

On 2026-12-11 the tmux server stopped. `bay recover` rebuilt the windows
and started about 50 agents, but it did not bring back the setup as it
was:

- Bay's record of which conversation runs in which pane is made by
  Claude's session-start hook. A conversation gets a record only when
  it starts, resumes, clears or compacts. Before the crash, 29 of 61
  agent panes had no record, from both logins.
- `bay recover` does not read that record. It types `claude --continue`
  under the pane's account, which resumes the newest conversation in the
  folder, under the first login when the pane has no account.
- `bay recover` deletes a pane's record when it re-creates the pane.
- 13 of the 19 second-login conversations ran in shell panes, where
  `bay recover` starts nothing.
- The docket view, the desk and the area sessions were restarted by
  hand.

## What recovery brings back (q1)

Every pane, and in each pane the conversation that ran there, under its
own login. Also the programs that bay and docket start themselves: the
docket view, the desk, the area sessions and bay's monitor.

A running turn, a subagent and a background command cannot be resumed.
Recovery lists the conversations that were working, so that their
sessions can be told.

Programs started for a trial, or by an agent's background command, are
not brought back. They belong to their items.

## The list of what is running (q2, q4)

Bay's monitor writes `running/<time>.json` in bay's data folder every
5 minutes, and keeps the last 12. It uses the same check that decides
whether a backup is due (`internal/monitor/monitor.go`, `backupDue`),
with its own interval.

Each entry is one tmux pane:

- the tmux session, window and pane ids, and the window's layout string;
- the pane's folder;
- the dock, the bay and the pane's name in bay, when the pane is bay's;
- the program, and its process id;
- the conversation id and the login folder;
- whether the conversation was working;
- the docket item of the bay.

The list finds each conversation from the program's own files, not
from a hook:

| Program | How the list finds the conversation | How recovery resumes it |
|---|---|---|
| Claude | its per-process file, `~/.claude*/sessions/<pid>.json`, which names the conversation id, folder and tmux pane | `claude --resume <id>`, with the login's `CLAUDE_CONFIG_DIR` |
| Codex | the conversation file under `~/.codex/sessions` that the process holds open, newest first; else the newest conversation for the pane's folder | `codex resume <id>` |
| Antigravity | the conversation file under `~/.gemini/antigravity-cli/conversations` that the process holds open; else the newest conversation, changed since the process started, whose workspace is the pane's folder | `agy --conversation <id>` |

The open-file check is one `lsof` run for all Codex and agy processes,
every 5 minutes. On 2026-12-16 a running agy 1.1.2 was seen to hold
`conversations/<id>.db` open while it worked, and to close it while it
waited at a prompt. The workspace is stored in the file as
`file://<folder>`. A Claude with
no per-process file gets its login from its process's
`CLAUDE_CONFIG_DIR`, and no conversation.

tmux lists a window linked into several sessions once for each session;
the docket view links bays' windows into its own sessions. The list
names each pane once, under its dock's session, and records the other
sessions in `also_in`.

The list has a `version` field and a schema file beside it, as the new
record has (see below). `bay doctor` checks that Claude's per-process
files still parse, because their format belongs to Claude and can
change.

## One mechanism for a crash and for a new machine (q3, q8)

`bay recover` reads the newest list made before the tmux server
stopped. On a new machine, `bay backup restore` puts the lists back
with the rest of the copy, and `bay recover` then reads them.

The list names a pane by dock, bay and pane name, so new tmux ids do
not matter. Restore already requires the same home folder path.

`bay backup restore` already makes each bay's worktree again (commits
not on the origin's default branch, and every file git does not
ignore), and puts back bay's and docket's state and each bay's Claude
conversations.

The hourly copy adds the Codex and Antigravity conversation files that
the lists name. It adds nothing else (q8): a new machine gets fresh
login settings and agent instructions, and someone signs each login in
by hand.

## How recovery starts things (q6, q7, d10, d11)

1. Rebuild every dock's tmux session, windows and panes from the bay
   record, as today.
2. Read the newest list made before the tmux server stopped.
3. Start, in this order (d11):
   1. the docket view and the desk;
   2. the docket area's session and the other area sessions;
   3. the sessions of items on the docket view's hotlist, in hotlist
      order;
   4. conversations that were working at the last list;
   5. other front-level items, in tree order;
   6. paused, back and idea items, in tree order;
   7. panes with no item.
4. Start conversations in batches. Each batch waits for `load-gate`.
5. A conversation that ran in a shell pane is resumed in that shell
   pane, by typing its resume command with its login (q6). The pane
   returns to a shell when the conversation ends, as before.
6. Print the conversations that were working, and the panes it could
   not resume, with the reason for each.

`bay doctor` lists conversations that run in shell panes, so that they
can be moved to agent panes with `--account` (d10). Bay's own commands
that start sessions already take `--account`.

## The record that replaces manifest.json (q5, q9, q12)

The new record holds durable facts only. tmux ids and the state of
running conversations go to the list of what is running. Caches go to
a cache file that can be deleted without loss.

Layout:

    ~/.local/share/bay/record/
      schema.json
      docks/<dock>/dock.json
      docks/<dock>/bays/<bay>.json
      docks/<dock>/.lock
    ~/.local/share/bay/cache.json
    ~/.local/share/bay/running/<time>.json

- `dock.json`: the dock's name, path, worktree folder, default agent,
  terminal, editor panes and the queue of closed panes.
- `<bay>.json`: the bay's id, name, type, path, branch, PR, item and
  role, description, close block, and its panes. Each pane has a name,
  a type, a program and an account. Each window's layout is a nested
  tree of splits, in place of today's `layout_group`, `split_from` and
  `split_dir` on each pane.
- `cache.json`: description hashes and streaks, PR check times,
  `last_active`.
- `schema.json` states each field's meaning. `docs/human-guide.md` has
  a section on the record. `bay doctor` checks the record against the
  schema.

Each file is written by writing a temporary file and renaming it over
the old one, so each file is always whole.

### Locking (q12)

There is one lock per dock, `docks/<dock>/.lock`. It covers the dock's
file and all its bays' files. The rules that span bays are all within
one dock: unique bay names (`BayNew`, `BayRename`) and the queue of
closed panes. The one rule that spans docks is one primary bay per
item (`BaySetItem`). It takes a separate lock, `record/.items.lock`,
before the dock's lock.

Locks are always taken in one order: the items lock, then dock locks
in order of dock name. A change to every dock (`syncAll`,
`MarkAllPRChecksStale`, `DockNew`, `DockRename`, `DockCloseState`)
takes the dock locks in that order. This prevents two changes from
each waiting for a lock that the other holds.

The update functions in the engine take a dock in place of the whole
record. Most callers already name one. There are 44 update calls in 12
files of `internal/engine`.

### Risks this shape adds, and what handles each

- A change to several files is not atomic. Closing a dock, removing a
  home bay's records, recovery's merge of a dock and the monitor's sync
  write several files. A crash in the middle leaves some written and
  some not. The monitor's sync repairs its own part on its next pass.
  A dock close writes a mark in `dock.json` first and clears it last,
  so that `bay doctor` and the next close can find a half-done close
  and finish it.
- A reader of every bay can see a mix. The docket view and `bay tree`
  can read one bay before a change and another after it. The view is
  then out of date until its next refresh. No command acts on such a
  read without taking the dock's lock and reading again.

### Migration

1. The migration refuses to run while any older bay program runs,
   including the monitor. It names them.
2. It reads `manifest.json` and builds the new record in a temporary
   folder.
3. It converts the new record back to the old form and compares the
   result with the original. It stops on any difference.
4. It moves the temporary folder into place, renames `manifest.json` to
   `manifest.json.migrated`, and writes a new `manifest.json` that is
   not valid JSON and says where the record moved.

An older bay program treats a missing `manifest.json` as an empty
record and writes a new one. A newer version number does not stop it,
because the loader does not refuse newer versions. A file that is not
valid JSON stops every older program with a parse error.

`archive.json` moves into the same layout as closed bays, under
`docks/<dock>/closed/`.

A later move of each bay's file into its docket item's folder (docket's
answers q30 and q31) stays possible. It is not part of this work.

## What is removed

- The session-start and session-end hooks, `bay agent-session`, and the
  code in `bay setup` that writes the hooks.
- The per-pane conversation record (`manifest.AgentSession`) and the
  code that writes it: `internal/cli/agent_session.go`,
  `internal/engine/session.go`, `internal/engine/pane_address.go`.
- `claude --continue` and `codex resume --last` on recovery.
- `manifest.json`, after the migration.

The users of the per-pane record read the list of what is running, or
Claude's per-process file, instead: the docket view's pane list
(`internal/cli/docket_panes.go`), archived bays
(`internal/engine/bay.go`, `archive`) and the backup's choice of
conversation files (`internal/backup/backup.go`, `Conversations`).

## Pull requests, in order

1. The list of what is running: the monitor writes it, `bay doctor`
   checks the per-process file formats, and the backup copies the
   Codex and Antigravity files it names. Starts with the `agy` check
   in a trial bay. Nothing reads the list yet.
2. Recovery from the list: resume by id under each login, shell panes
   included, in the priority order, in batches behind `load-gate`; the
   docket view, the desk and the area sessions. Keep the old record's
   reads as a fallback for a list that is missing.
3. Remove the hook, `bay agent-session` and the per-pane record; move
   their readers to the list.
4. The new record and its migration, with per-dock locks.

Each lands after review and CI. Steps 1 to 3 do not depend on the new
record, so recovery improves before the larger change.

## Tests

- The list: a fake process table, fake per-process files for two
  logins, a Codex and an Antigravity process with open files, and a
  shell pane running Claude. Each pane's entry names the right
  conversation and login.
- Recovery: a private tmux server; a list with agent panes and shell
  panes under two logins; the order of starts follows d11; a held
  `load-gate` delays a batch.
- The record: the migration's round trip on copies of real manifests
  from the backups, kept outside the repository; two changes to one dock at
  once; changes to two docks at once; a crash between two files of a
  dock close, then `bay doctor`.
- An older bay program against the migrated folder stops with a parse
  error and writes nothing.
