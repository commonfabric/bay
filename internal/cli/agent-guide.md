# Bay — Agent Guide

Bay manages concurrent bays with surfaces in tmux. This guide is for AI agents (Claude Code, Codex, etc.)
that create, monitor, and manage bays — either from an
orchestrating session or from within a bay.

## Key concepts

A **bay** is a managed working directory with metadata (branch,
PR, dirty/merged flags). Each bay has three identity concepts:

- An **ID** — the stable CLI handle. New bays use `^b[1-9]\d*$`
  (lowercase `b` + positive integer); older persisted bays may still
  use legacy `w<N>` IDs. Set at creation, never changes for the bay's
  lifetime. A new bay's ID is a number from `b1001` up, unique over all
  docks and never given out again. An older ID, below `b1001`, is unique
  only within its dock and may have had an earlier bay. The
  human guide lists the four cases in which a number can still repeat.
  The ID is what every command takes: `bay close b1`, `bay sf show b1:agent`, `bay show b1`.
- A **Name** — a mutable, optional display tag. Sticks once set. May
  be empty. Filled automatically when a branch is detected for the
  first time, or explicitly via `bay rename`. Names are not CLI keys —
  passing a Name where bay expects an ID errors with `did you mean
  "b1"?`.
- A **Label** — the canonical display string the CLI uses for human
  output. Derived from the ID and (optional) Name as:
  - `home` for the home pseudo-bay
  - `<id>` when no Name is set (e.g. `b2`)
  - `<id>.<name>` when both are set (e.g. `b1.auth-fix`)

  The same Label appears in the bay picker (M-g), tmux tabs, the
  status line (`name` and `full` fields), `bay ls`/`tree`/`show`, and
  `bay pwd`. It is never blank for a real bay, so unnamed bays render
  as `b2` rather than empty. JSON output keeps `id` and `name` as
  separate fields (Name may be empty); consumers that want the label
  can derive it from those. An external bay's label has the name of its
  folder in place of the ID.
- An optional **description** — commit-message-style text for context
  recall. The first line is a short label (cap 80) shown in the picker,
  `bay ls`/`bay tree`, and the `M-/` flash. Optional trailing lines
  (separated from the first line by a blank line) are a richer body —
  shown only in the `M-?` popup and JSON output. Does not affect tmux
  tab names.

  When auto-descriptions are on (they are off by default), bay fills an
  empty description in the background by summarizing the bay's
  conversation. A description set with `bay describe` is owned, and the
  background summary does not change it. `bay describe` below says what
  an agent should keep current.

A bay can record the docket item it works on (`bay item`) and a
**lifecycle state**: one mark, such as 🦚 for looking after an open PR,
that says where its work is. Each agent sets it with `bay state` at each
change of state. Run in an agent's pane, `bay state` sets that pane's
state, and the bay's state is worked out from its panes.

A **full reference** is `dock:id` (e.g., `labs:b1`). A bare ID
(`b1`) resolves to the current dock first; if absent there, falls
through to a cross-dock search (which errors on ambiguity).

An **item address** names a bay by the docket item it records: `item`
is the item's primary bay, `item:role` its bay with that role, and
`item/surface` or `item:role/surface` one surface of that bay (e.g.,
`collection-naming:review/agent`). Commands that take a bay accept
`item` and `item:role`, as does `--bay`; commands that take a surface,
and `bay who`, accept the `/surface` forms. A form with `/` is always an
item address; otherwise an ID or `dock:id` that names a bay wins, and
`--dock` turns item addresses off.

Commands that remove a bay, a surface or a bay's work (`bay close`,
`bay sf close`, `bay tidy`, `bay clean-review`) are stricter. They refuse
an item address with `--force`; name the bay as `dock:id` instead.
Without `--force`, they print on stderr the bay or surface the address
resolved to, before their own checks. They refuse an argument that names
one bay by its ID and is also an item address; give `--dock` with the ID.

A bay also has a **path** — the on-disk working directory. For
worktree bays it is a subdir under the dock's worktree dir. It is named after
the docket item that the bay was made for (`search`, then `search-2`), or by
the bay's ID (`b1001`) when there was none. Do not work a bay's ID out from
its path: `bay pwd` prints it. The folder keeps its name when the item is
renamed. The name is not given to another worktree after the bay closes. Only
an old folder named by an ID below `b1001` can have had an earlier bay.

A **dock** is a named tmux session grouping related bays. Each
dock owns one local git checkout and can have a default agent type
and host terminal.

A **surface** is the unit of navigation — anything you can focus and
jump to. Surfaces replace the old window/pane hierarchy. Each surface
has:
- An **ID** — integer, unique within its bay. A new surface's ID is the time
  it was made, in milliseconds, times 2048 plus a random number below 2048
  (16 digits). bay gives out at most one surface ID per millisecond, so a
  closed surface's ID is not given to a later one unless the clock is set
  back to its millisecond and the draw lands on that number, or on a taken
  one just before it.
  Surfaces made by an older bay have small IDs.
- A **name** — unique within its bay (e.g., `agent`, `shell`,
  `editor`).
- A **type** — semantic role: `agent`, `editor`, `shell`, or `cmd`.
- A **backend** — interaction model: `tmux-pane`.

### Bay types

| Type | CWD | Bay manages the directory |
|------|-----|--------------------------|
| **Worktree** | git worktree | yes — creates and deletes it, safety checks on close |
| **External** | any user path | no — bay remembers it for recovery |
| **Home** | dock checkout (`dock.path`) | no — bay never deletes the canonical checkout |

`home` is a reserved per-dock pseudo-bay. It materializes when it has
surfaces and is hidden from normal `bay ls`, `bay tree`, `bay go`, and
cycling while empty. Use `bay home`, `bay shell --bay home`,
`bay agent --bay home`, `bay edit --bay home`, or
`bay surface new cmd ... --bay home` to work in the dock checkout.
The human command palette exposes dock-scoped home entries ("Go to
home", "Home shell", "Home editor", "Home agent", and "Home agent..."),
and `Option+o h` opens a home keybinding submenu. Agents should invoke
the underlying commands directly.
Normal bays cannot use `home` as an ID or display name. Bay never
deletes the canonical checkout.

### Dirty and merged

- `dirty` — computed from git (uncommitted changes); shown in `bay ls`, `bay tree`, statusline
- `merged` — persisted; auto-detected when branch is merged into default
- `pending` — computed; the bay has a branch that is not merged. Shown as `st=pending` in `bay ls` and `bay tree`, and as `pending` in JSON

### Surface types and backends

| Type | Backend | Description |
|------|---------|-------------|
| `agent` | `tmux-pane` | AI agent (Claude Code, Codex, etc.) |
| `shell` | `tmux-pane` | Interactive shell |
| `cmd` | `tmux-pane` | One-off command |
| `editor` | `tmux-pane` | Terminal editor (nvim, vim) |

### Headless rounds

A headless round runs outside tmux and can finish after the
conversation that started it has exited. Bay assigns a number such as
`r12`, unique within one Bay state directory selected by `XDG_DATA_HOME`.
Bay records the owner session ID when `CLAUDE_CODE_SESSION_ID` is set.
The round's program does not get that variable, the parent session's
messaging variables, or `TMUX`.

Headless rounds run Codex unless another program is named, or the agent
that starts one has a helper for the role (see Headless round commands). Name `claude`
to run a review with Claude Code instead:
`bay agent claude --headless --brief review.txt`. Bay runs Claude Code in
print mode with only its Read, Grep and Glob tools, confined to the bay's
folder, in safe mode (no CLAUDE.md, memory, skills, plugins or hooks),
with no MCP servers and no user or project settings, and without saving
the conversation, so a Claude review cannot be resumed. Claude gets only
the environment variables that locate its login and reach the API:
`HOME`, `PATH`, the user and locale variables, `TMPDIR`,
`CLAUDE_CONFIG_DIR`, `CLAUDE_CODE_OAUTH_TOKEN`, `ANTHROPIC_*`, the
Bedrock and Vertex login variables, proxy and certificate settings, and
`CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`. A `--model` value that
starts with `-` is refused. Claude uses its default
login. Bay keeps Claude's event stream and
writes the text of its final result as the round's result. Headless
Claude runs reviews only: Claude Code's sandbox lets shell commands
write Claude's own temporary folder, which other sessions share, so an
implement round could not be kept to its clone.

A round can also have a name, given after the program:
`bay agent codex reviewer --headless --brief review.txt`. The name uses
letters, digits, `-` and `_`, and must not look like a round number.
Bay refuses a name that a pane of the bay has, or that a round of the
bay has while it is waiting or running; a finished round's name can be
given again. The round commands take the name in place of the number:
`reviewer` in the current bay, or an item address with the name where a
pane's name would go, such as `my-item/reviewer` or
`my-item:review/reviewer`. A name means the bay's latest round with that
name.

A review reads the bay's worktree under a read-only sandbox. An implement
round starts at the bay's committed HEAD. Codex's repository writes are
limited to the round's private clone, including its `.git` folder. The
system's temporary folders are not writable; Codex's `TMPDIR` is a
folder of the round's own. Local changes in the bay stay in the bay.
Bay brings back a changed branch tip as a new branch named
`implement/<round>`, also after a failed or stopped round, and only if
no branch of that name exists in any letter case, no worktree is on an unborn branch of
that name, and the repository then holds all of the branch's history.
A round whose commits could not be
brought back ends as `failed`. You can close or tidy the bay
while the round runs.

In the clone, `origin/*` are the repository's remote-tracking branches
as of the round's start, and `source/*` are the repository's local
branches. Bay turns off the sandbox's network access: the round cannot
fetch or push over the network. Pushing
into the repository from the clone is refused only by Codex's sandbox.
The clone gets the repository's settings for author, line endings and
commit encoding, but not its hooks, signing or filters. Bay checks out
the starting commit with filters off, so Git LFS files appear as
pointers. `base_dirty` and `dirty_after` do not count changes inside
submodules.

Once Codex has started, Bay runs no Git command in the clone. It copies
the clone's objects, refs, reflogs and index as plain files into a
repository it creates, `snapshot.git` beside the clone, reads the round
there with its own configuration, and brings the branch back from it.
The copy takes regular files only, for at most 10 minutes, up to twice
the size of the repository's object folder (at least 64 MiB, at most
1 GiB), leaving 10 GiB or 5% of the disk free, whichever is larger. It
refuses a file of a megabyte or more that takes less than half its size
on disk. Rounds ending together each read the free space once, so
together they can leave less free. Bring-back checks the repository's
disk the same way before fetching. A later copy that lacks the round's commit does not
replace an earlier one.

Bay keeps the clone at `headless/reviews/<round>/clone` beside the manifest
until `bay agent remove-clone <round>` removes it. Treat it as the round's and inspect it before running Git there. Hooks
and configuration written during the round can run code on later Git
commands.

## Self resolution

Most commands accept `self` or default to it when no target is given.

**Bay resolution**: `self` matches CWD against known bay
paths. If CWD is inside a bay directory, that bay is
resolved.

**Surface resolution**: For surface-scoped commands (`bay surface
close`), `self` additionally matches the current tmux pane ID to
identify which surface within the bay.

Commands an agent inside a bay typically uses:
- `bay pwd` — confirm bay context (dock, bay, surface)
- `bay show self` — check own bay metadata
- `bay ls` — see what other bays are doing
- `bay close self` — shut down when work is complete

## Operational model

Bay is a coordination layer over:
- git worktree lifecycle
- tmux session/window/pane lifecycle
- editor launching (terminal editors as surfaces, GUI editors fire-and-forget)
- bay metadata (branch, PR, dirty/merged flags)
- recovery after tmux or host restart

Important invariants:
- A **bay** is the durable unit. Surfaces are views onto it.
- Branch, PR number, dirty, and merged are all auto-detected. Branch
  comes from the filesystem on every display. PR is looked up via `gh pr
  view` once and cached. Merged is set to true automatically when bay
  detects a merge.
- Bay's record of docks and bays is a folder of JSON files,
  `~/.local/share/bay/record/`: `docks/<dock>/dock.json`, one
  `docks/<dock>/bays/<id>.json` for each bay with no docket item,
  `docks/<dock>/state.json` for tmux ids and other running state, and
  `docks/<dock>/closed.json` for closed bays. A bay with an item has its file
  in the item's folder, `~/.local/share/docket/items/<item
  id>/tabs/<dock>-<bay id>.json`, and closed ones are in `closed.json` there.
  Do not write these files. `record/schema.json` says what each field means. Read it
  with `bay show --json` or `bay ls --json` rather than the files. The
  record replaced `manifest.json`, which now holds a notice that is not
  JSON. The first bay command that finds no older bay program running
  moves the record.
- Bay does not generate config files into worktrees. Bay awareness
  comes from a `CLAUDE.md` in the worktree directory (an ancestor of
  every bay); project instructions go in the repo's own files.
  Per-bay context is discoverable via `bay pwd --json`.

## Parsing and output

Prefer JSON output for automation:
- `bay pwd --json`
- `bay ls --json`
- `bay show [id] --json` (defaults to current; pass `self` explicitly for the same effect)

Human-formatted output is for display only and may change between
versions.

### JSON: `bay pwd --json`

Returns the current bay context:

```json
{
  "dock": "labs",
  "bay_id": "b1",
  "bay": "auth-fix",
  "surface": "agent",
  "surface_id": 3678569247576864,
  "path": "/Users/dev/projects/labs-worktrees/b1"
}
```

Fields:
- `dock` — dock name (tmux session).
- `bay_id` — bay ID (`b<N>`, the stable handle).
- `bay` — bay Name (optional display tag, may be empty). The human
  `bay pwd` output renders the canonical label (`<id>.<name>`, or
  `<id>` alone when Name is empty); the JSON keeps `bay_id` and `bay`
  as separate fields.
- `surface` — current surface name (resolved from tmux pane).
- `surface_id` — current surface ID.
- `path` — absolute working directory path.

Fields are omitted when empty.

### JSON: `bay ls --json`

Returns bays in the current dock:

```json
[
  {
    "id": "b1",
    "name": "auth-fix",
    "type": "worktree",
    "path": "~/projects/labs-worktrees/b1",
    "branch": "feature/auth-fix",
    "dirty": false,
    "pending": false,
    "sync_status": "ok",
    "surface_count": 2
  }
]
```

Use `bay tree --json` for the global hierarchy:

```json
{
  "focus": {
    "kind": "all"
  },
  "recursive": true,
  "docks": [
    {
      "name": "labs",
      "path": "~/projects/labs",
      "agent": "claude",
      "bays": [
        {
          "id": "b1",
          "name": "auth-fix",
          "state": "building",
          "type": "worktree",
          "path": "~/projects/labs-worktrees/b1",
          "branch": "feature/auth-fix",
          "dirty": false,
          "pending": true,
          "sync_status": "ok",
          "surface_count": 2,
          "surfaces": [
            {
              "id": 3678569247576864,
              "name": "agent",
              "type": "agent",
              "backend": "tmux-pane",
              "agent": "claude",
              "account": "second",
              "status": "ok",
              "running": {
                "program": "claude",
                "pid": 4242,
                "login": "/Users/dev/.claude2",
                "conversation": "f3a365cf-a1d2-4873-bef0-03325066d6a9",
                "file": "/Users/dev/.claude2/projects/-Users-dev-projects-labs-worktrees-b1/f3a365cf-a1d2-4873-bef0-03325066d6a9.jsonl",
                "folder": "/Users/dev/projects/labs-worktrees/b1",
                "status": "idle",
                "working": false,
                "found": "record"
              },
              "state": "building"
            },
            {
              "id": 3678569247579011,
              "name": "shell",
              "type": "shell",
              "backend": "tmux-pane",
              "status": "ok"
            }
          ]
        }
      ]
    }
  ]
}
```

Field semantics:
- `id` — bay ID (`b<N>`, the stable handle for this bay's lifetime).
- `name` — bay Name (optional, may be empty). To get the canonical
  display label the CLI shows (`<id>.<name>`, or `<id>` alone when
  Name is empty, or `home`), compose it from `id` + `name`, or use
  the human `bay ls`/`tree` output where the unified label appears
  in the `bay` column.
- `focus` — the scope of the listing. `bay tree` lists every dock, so
  its `kind` is `all`.
- `dirty` — true if the worktree has uncommitted changes or untracked
  files.
- `pending` — true if the bay has a branch that is not merged.
- `recursive` — whether surfaces are expanded in the output.
- `sync_status` — `ok`, `stale` (tmux window missing), or `missing`
  (worktree directory gone).
- `waiting` — true if any surface in the bay has an agent
  waiting for input.
- `account` — on an agent surface, the login it was started under with
  `--account` (absent for the default login).
- `running` — on a surface, the agent that runs in the pane now, in the
  form that `bay running show --json` gives (also in `bay show --json`).
  Absent when none runs.

Use `bay tree --json --rows` for denormalized rows across the hierarchy
(easier to filter):

```json
[
  {
    "dock": "labs",
    "bay_name": "auth-fix",
    "bay_branch": "feature/auth-fix",
    "bay_pending": true,
    "bay_sync_status": "ok",
    "surface_id": 3678569247576864,
    "surface_name": "agent",
    "surface_type": "agent",
    "surface_agent": "claude",
    "surface_status": "ok"
  }
]
```

A row leaves out a field that is empty or false, so `bay_dirty`,
`bay_pending` and `bay_waiting` appear only when true.

Use `bay tree` to show surfaces. `bay ls` is the bay list for the
current dock.

### JSON: `bay show [id] --json`

```json
{
  "name": "auth-fix",
  "description": "Login flow fixes",
  "item": "docket",
  "role": "review",
  "state": "pr",
  "dock": "labs",
  "type": "worktree",
  "path": "/Users/dev/projects/labs-worktrees/b1",
  "branch": "feature/auth-fix",
  "pr": "347",
  "dirty": false,
  "pending": true,
  "sync_status": "ok",
  "default_agent": "claude",
  "surfaces": [
    {
      "id": 3678569247576864,
      "name": "agent",
      "type": "agent",
      "backend": "tmux-pane",
      "agent": "claude",
      "status": "ok"
    },
    {
      "id": 3678569247579011,
      "name": "shell",
      "type": "shell",
      "backend": "tmux-pane",
      "status": "ok"
    }
  ]
}
```

Bay fields:
- `description` — commit-message-style text. First line (before the
  first `\n`) is the label shown in lists and flash; anything after
  a blank line is the optional body shown only in the popup.

Surface fields:
- `type` — `agent`, `editor`, `shell`, or `cmd`.
- `backend` — `tmux-pane`.
- `agent` — agent config key (present when type is `agent`).
- `account` — the login the agent was started under, a key of the
  config's `[accounts]` (absent for the program's default login).
- `command` — shell command (present when type is `cmd`).
- `status` — `ok` or `stale`.

The bay's own fields are always present: `name`, `description`, `item`,
`role`, `state`, `branch` and `pr` are empty strings when unset. The
output has no `id` field; the ID is the one the command was given, and
`bay pwd --json` gives the current bay's as `bay_id`. A surface leaves
out a field that is empty.

`left` is present when a conversation of the bay went on under another
login (`bay sf carry-on`). Each entry has the conversation's `id`, its
`login` folder, its `file`, `left_at` (unix seconds) and `resume`, the
shell command that resumes it. `since`, when present, is when the pane it
left had itself taken the conversation over. A surface has `left_open`
when its conversation was carried on, or its work moved (`bay sf move`),
and bay does not close its pane; it says why. `moved` is true on a surface
whose work was moved to another pane and that is still open.

## Default target rules

Across all create-verbs (`bay new`, `surface new`, `shell`, `agent`)
the positional names the **thing being created**.
The container (dock, bay) is selected via `--dock` / `--bay`
flags or, when omitted, inferred from context. In an interactive
shell the dock of the current checkout (the repo your CWD is in)
takes precedence, falling back to the current tmux session. Commands
run from a tmux keybinding (via `run-shell`) use the tmux session
instead — their working directory is the server's, not yours — so
Option+c always creates in the dock you're looking at.

Bay's command keys are bound only in the sessions bay manages (those
carrying the `@bay-session-id` tmux session option); elsewhere the
keystroke goes to the application in the pane. Navigation keys
(`Option+h/l/j/k`, `Option+Shift+H/J/K/L`) stay bound everywhere. A
dock whose session lost the marker runs no bay keys until
`bay recover` re-tags it — `bay doctor` reports that case.

Commands that target a bay take the **ID** as the positional
(e.g., `bay close b1`). The exception is `bay new [name]`, where
the positional names the new bay's display Name (or is left
empty for the auto-fill-from-branch behavior). Surfaces use a
qualified form: `id:surface-name` or `dock:id:surface-name`, or an item
address: `item/surface-name` or `item:role/surface-name`.

| Command | Default target when omitted |
|---------|-----------------------------|
| `bay new [name]` | current dock from CWD checkout, else tmux session, else auto-bootstrap from CWD |
| `bay ls` | bays in current dock (errors outside a dock) |
| `bay show [id]` | current bay |
| `bay close [id]` | required (no default; use `--done`/`--clean`/`--all` for batch) |
| `bay close --done` | bays not dirty or pending in current dock |
| `bay close --clean` | all non-dirty bays in current dock |
| `bay close --all` | all bays in current dock, then home after confirmation if final |
| `bay pwd` | current bay context |
| `bay surface new <kind> [name]` | current bay |
| `bay surface ls` | surfaces in current bay |
| `bay surface close <name>` | required (use `self` for current pane) |
| `bay surface show [name]` | current pane's surface |
| `bay surface tree` (none) | n/a — surfaces are leaves; use `bay surface show` |
| `bay dock ls [name]` | current dock from CWD checkout or tmux session, or all docks |
| `bay dock tree [name]` | current dock from CWD checkout or tmux session |
| `bay go [query]` | bays in current dock |
| `bay surface go [query]` | surfaces in current bay |
| `bay edit [id]` / `bay edit --bay home` | current bay; `home` targets dock checkout |
| `bay shell [name]` / `bay shell --bay home` | current bay; surface auto-named "shell" |
| `bay home` | current dock; creates/focuses home shell |

## Commands

The central bay commands live at the top level. Subordinate concepts
use explicit nouns: `surface`/`sf` and `dock`. Top-level
shorthands exist for frequent surface creation.

### Bay commands

#### `bay new [name] [--dock DOCK] [--dir PATH] [--branch NAME] [--agent [TYPE]] [--description TEXT]`

Create a bay with its first surface. The positional names the
new bay; `--dock` selects which dock to create it in. When `--dock`
is omitted, bay uses the dock of the current checkout (the repo your
CWD is in); if CWD isn't a known checkout it falls back to the current
tmux session, and otherwise auto-bootstraps a dock from CWD (creating
one automatically). Standing in a dock's checkout therefore wins over
the tmux session you're attached to. The exception is a tmux
keybinding (Option+c), which runs via `run-shell` where the CWD is the
server's, not yours — there the tmux session wins, so bays land in the
dock you're looking at.

Without `--branch` or `--dir`, the worktree starts at a detached HEAD at
`origin/<default>`. In a repository that has no such ref, such as one with
no remote, it starts at the local default branch.

Default behavior opens a shell. Use `--agent` for the dock's default
agent, or `--agent TYPE` for a specific one. Or create the bay
first and add an agent with `bay agent`. TYPE is a built-in agent
(`claude`, `codex`, `antigravity`), a built-in model profile
(`fable`, `opus`, `sonnet`, `haiku` — claude pinned to that model;
`opus` pins the 1M-context `opus[1m]`), or any agent/profile defined
in config (see `bay help config`).

`--description` is optional and can be set or changed later via
`bay describe`.

```
bay new                                  # auto-bootstrap from CWD
bay new auth-fix                         # named bay in current dock
bay new auth-fix --dock labs             # named bay in a specific dock
bay new auth-fix --dir ~/projects/foo    # external bay
bay new auth-fix --branch fix-auth       # checkout or create branch
bay new auth-fix --agent                 # with dock's default agent
bay new auth-fix --description "Login flow fixes"
bay new auth-fix --background            # stay on the current window
```

`home` is reserved. `bay new home` fails with guidance to use
`bay home`.

#### `bay home`

Focus the most recent home surface in the current dock. If home has no
surfaces, create a shell at the dock checkout path.

```
bay home
bay go home
```

#### `bay close [id] [--force] [--tap] [--done] [--clean] [--all] [--dry-run]`

Close a bay and all its surfaces. For worktree bays,
checks for uncommitted changes and unlanded commits. Refuses if dirty
unless `--force` is used, except when bay can verify the dirty tree
exactly matches a recoverable git ref. In that case the dirty files are
treated as review changes bay can recreate, and close proceeds. If the
branch has been pushed, its HEAD is included in a PR merged into the default branch, or its
patches are already on the default branch after a squash merge or
cherry-pick, bay deletes the local branch on close — no stale branches
left behind. Pass `self` to close the current bay. `bay close home`
closes home surfaces and leaves the dock checkout untouched when other
dock surfaces remain. Closing the last home surface in an otherwise
empty dock uses close confirmation; confirming dismisses the dock tmux
UI/session while keeping the dock registered and leaving `dock.path`
untouched.

The close also refuses when it would lose git-ignored files that cannot be
rebuilt, a commit that was in the worktree and is nowhere else (`old
commit`), or when git's log of the worktree is not whole, and names them. At
a terminal it asks instead. Do not answer a refusal with `--force`: save what
is worth keeping (commit and push, tag and push an old commit, copy a file),
or tell the owner what would be lost and ask. `--done`, `--clean` and `--all`
skip such a bay and say why; `bay dock close` refuses. `--force` prints what it
loses on stderr, or `NOT CHECKED`, and closes without asking. A line beginning
`Not removed:` names the folder when it could not be removed: the bay is closed,
and the folder is still there.

Before the worktree is removed, its changed and new files are saved for 30 days
as a commit in the dock's repository, under `refs/bay/closed/<bay ID>-<time>`;
the closed bay's record names it in `saved`. Files that git ignores and the
contents of nested repositories are not saved, so the refusals above still
apply. `bay restore --bay <id>` opens the bay again with its ID, folder, panes
and saved files, none of them staged except those that git ignores. Of several
closed bays that had the ID it opens the one that closed last. A bay whose files cannot be saved is kept, unless `--force` is given.

Uncommitted files are found by comparing the files with the commit. A file that
`git status` does not list (`skip-worktree`, `assume-unchanged`,
`status.showUntrackedFiles=no`) counts, and so does one with a conflict, or
anything in a folder named `.git` that is not a repository. Git's own variables
(`GIT_DIR` and the like) do not change which bay is looked at. A bay whose folder
is missing is refused: `git worktree list` in the dock's checkout shows whether
git still has a record of it, and `--force` closes it. If the folder was moved, run
`git worktree repair <new path>` there.

`--tap` holds the close until a second identical invocation within
4 s — it backs the Option+Shift+W keybinding for human users. A
worktree is closed that way only when it would lose nothing; otherwise the
first invocation opens a tmux popup that asks as `bay close` does at a
terminal. Agents should pass `--force` alone, never `--tap`.

A repository that removing the worktree deletes, such as a submodule's,
checked out or not and nested or not, keeps a bay, and is named first in what
a close would lose: `the submodule <name>: its own commits and files
were not checked`. Names in that text are printable ASCII; other characters
are written `\u{hex}`.

Batch flags (without an ID):
- `--done`: close bays that are not dirty and not pending (have
  no unmerged branch). The conservative default for cleanup.
- `--clean`: close all non-dirty bays regardless of merge status.
- `--all`: close all worktree/external bays, then close home surfaces;
  final home dismissal uses the same confirmation/`--force` behavior as
  `bay close home`.
- `--dry-run`: preview what would be closed without closing anything.

```
bay close b1
bay close self
bay close home
bay close self --force
bay close --done
bay close --done --dry-run
bay close --clean
bay close --all
```

`bay clean-review [id]` clears dirty review changes without closing the
bay, but only after the same recoverable-ref check succeeds. It is a
targeted hidden command for intentionally clearing review changes bay can
recreate, not a normal cleanup command.

**Orphan auto-close (with grace window).** When a bay's last
surface goes away — via sync-detected tmux kill or via
`bay sf close` (no `--force`) on the last surface — bay schedules
the bay for auto-close after a 60-second grace window
(`Bay.PendingCloseAt` in the manifest). The user (or an
agent) can cancel by re-adding a surface; `SurfaceAdd` clears
`PendingCloseAt` unconditionally. A pane that ends by itself does not
schedule the close of a bay whose area session bay has stopped
(`Bay.StoppedLead`); `bay close` closes that bay. If the grace expires with no
surfaces, sync runs `BayClose(force=false)` — clean + landed
finalizes the teardown; dirty or unlanded clears `PendingCloseAt`
to stop retries and leaves a permanent orphan for the user to
resolve manually. The reason is recorded as `Bay.CloseBlocked`.
Git-ignored files that cannot be rebuilt, such as `.env`, also keep the
bay, with the same exceptions as when an item closes: what the dock's
bayignore patterns match (in gitignore's syntax, from `bayignore = [...]` in
bay's config and from the dock checkout's `.bayignore`, which needs no trust
setting; built in: `.venv/`, `node_modules/`, `__pycache__/`,
`.pytest_cache/`, `.mypy_cache/`, `.ruff_cache/`), and files that
`.worktreeinclude` matches and that equal the dock checkout's. A matched
folder that holds a git repository is excepted only when that repository has
no other worktree, no operation begun, a whole log, no uncommitted file that a
pattern naming a path inside it does not match, no ignored file the patterns
do not let go, and no commit on its log or any ref but its remote branches
that its remote's branches or tags, as the remote reports them when asked,
do not hold; one with no remote keeps the bay. Its remote is asked over
https or ssh only, so a nested repository with a remote on this machine (a
path or `file://`) keeps the bay as `cannot be checked`. A `!` line cannot take back a
file in a folder an earlier line matched, as in git.

**Closing a docket item closes its bays.** `docket close` marks the item,
and the monitor then closes each of its bays, at least a minute after the
later of the close and the time the bay was given the item (10 seconds
after a close by the owner in the docket view's list, which passes
`docket close --in-list`; an agent's close always waits the minute),
when the bay has no rebase, merge, cherry-pick, revert or bisect begun and not ended, no uncommitted files and no git-ignored files that
cannot be rebuilt or copied again from the dock's checkout, no commit that was checked out in it before and is
nowhere else, one replaced by an amend, a rebase or a reset included
(`old commits`; push it first), its commits are on the default branch or in a PR
merged into it (for a dropped item, on the bay's branch on the remote is
enough), and nothing runs in its windows but idle shells and idle
agents. So a session may close its own item: finish the turn, and the bay
and the session go when the session is idle. Push and merge first, and
write the record before closing. Otherwise the bay is kept, the item
stays in the list as half-closed, and `close_blocked` in
`bay item --all --json` says why. `docket close` refuses an item with
open questions or trials, and `docket site` refuses a closed item: reopen
it before resuming its work. A bay of a marked item is not closed when it
loses its last window; it is left to the monitor. `docket close` also refuses `--ignore-questions` in an agent
session. That refusal goes by the environment and is not a guarantee: do
not work around it; ask the owner. `--keep-bays` keeps the bays.

Direct `bay close <id>`, `--done`, `--clean`, `--all`, and
`bay sf close --force` close immediately (no grace).

**Undo-close interaction.** `bay sf close` (and `Option+w`) and
sync-discovered tmux pane exits push a surface entry onto the dock's
undo-close queue regardless of whether the bay survives. When the
close is the last surface, the surface is queued and `PendingCloseAt`
is scheduled; restoring within the grace window recreates the surface
via `SurfaceAdd`, which clears `PendingCloseAt` as part of its normal
cancel path. Past the grace window, the bay is gone and a `bay sf
restore` call drops the stale entry silently and restores the one before it.

#### `bay tidy [id] [--dock <name>]`

Return a bay's worktree to a clean detached HEAD at `origin/<default>` and
delete its local branch, keeping the bay alive for reuse. This is the
post-merge reset: run it once the bay's PR has landed instead of checking
out the default branch. Because it detaches at the remote ref rather than
the local default branch — which the dock root already holds checked out —
it never hits git's "branch is already checked out" error. The bay returns
to the same detached base `bay new` creates a worktree in.

Refuses if the worktree is dirty or carries commits that are neither pushed
nor merged, so no work is lost. A worktree that is already detached is a
no-op. Defaults to the current bay; pass an ID (optionally `--dock`-qualified)
to tidy another.

```
bay tidy            # tidy the current bay after its PR merged
bay tidy b1
bay tidy b1 --dock labs
```

Use `bay tidy` when you want to keep the bay; use `bay close` when you're
done with it entirely.

#### `bay show [id] [--json|--short|--flash|--popup] [--plain]`

Show bay details: path, branch, PR, dirty and pending status, surfaces. Defaults
to the current bay; pass `self` explicitly for the same effect.

`--short` produces a one-line summary: `label — description — branch — PR#347`,
skipping empty fields. The label is the bay's canonical label
(`b1.auth-fix`). Only the first line of the description is included, and
the branch is left out when it equals the bay's Name.
Pair with `--plain` for ANSI-free output.

`--flash` sends the short summary to tmux `display-message` for 5 seconds.
Used by the `M-/` keybinding. Does not print to stdout. No-ops silently
when invoked outside a bay.

`--popup` opens a tmux popup showing the full description (including any
body). Used by the `M-?` keybinding. Dismiss with any key.

JSON output (`--json`) includes the full description, body and all.

```
bay show
bay show b1                     # by ID
bay show --short                # one-line bay summary
bay show --short --plain        # same, no ANSI colors
bay show --flash                # flash first line in tmux status bar (M-/)
bay show --popup                # full description in a tmux popup (M-?)
bay show self --json
```

#### `bay rename [id] <new-name>`

Rename a bay's display label. The new Name must match
`[a-zA-Z0-9_-]+`, cannot match the reserved generated ID patterns
`^b[1-9]\d*$` or legacy `^w[1-9]\d*$`, and cannot equal the
reserved `home` handle. With one arg, renames the current bay. After
rename, the ID is unchanged — it's still the CLI key. Renaming the
home pseudo-bay itself is rejected.

```
bay rename mem-refactor                 # rename current bay
bay rename b1 mem-refactor              # rename by ID
```

#### `bay describe [id] [<description>]`

Read or set a free-form description for a bay. The description
has two parts:

- **First line** — short label (cap 80) shown in the bay picker,
  `bay ls`, `bay tree`, and the `M-/` flash. Target around 40 characters.
  This is the bay's goal or scope; once set, it should rarely change.
- **Body** (optional) — trailing lines separated from the first line by
  a blank line (commit-message style). Shown in the `M-?` popup and
  JSON output only. Treat it as a standing brief — what this bay
  is for, where it stands now, and what the immediate next move is —
  written for someone (often the user) opening the bay cold.

With no args and no flags, prints the current description to stdout.
An empty string or `--clear` clears it. `--edit` opens `$EDITOR` for
interactive multi-line editing. Total length cap is 2000 chars.

Multi-line descriptions are set directly via the positional argument;
shells handle newlines in quoted strings natively — no escape
interpretation of literal `\n`.

**Agents should keep both parts current:** set the first line when
starting a task (from the prompt or PR title), and update the body
when the situation meaningfully changes (scope shift, new blocker,
approach pivot) — not on every pause. Don't narrate recent tool
calls; describe the standing context so the user can flash `M-?`
and immediately swap the bay's whole picture back in.

```
bay describe                              # print current description
bay describe "Login flow fixes"           # set first line only
bay describe "Login flow fixes

paused mid-rebase on origin/main
rename conflict on helper.ts
tests green except auth_test.go"             # set with body (actual newlines)
bay describe --edit                       # open $EDITOR
bay describe b1 "Login fixes"             # set by ID
bay describe --clear                      # clear current bay's description
```

#### `bay item [id] [<name>]`, `bay role [id] [<role>]`

A bay can record the docket item it works on (`item`) and its role in that
item (`role`). The bay with the item and no role is the primary bay; an item has at most
one primary bay across all docks, and bay refuses a second one. Names use
lower-case letters, digits and hyphens. Bay does not check that docket has
the item, but refuses one that docket has as closed: reopen it first.

`bay item` prints the item (nothing if unset). `bay item <name>` sets it;
changing an item the bay already has needs `--replace`, which also clears the
role. `bay item --clear` removes both. `bay role <role>` sets the role;
`bay role --clear` makes the bay primary. A role needs an item. A single
argument that looks like a bay ID (`b3`) is read as the bay; to set a name
that looks like one, name the bay too (`bay item self b3`).

`bay show --json` has `item` and `role` (empty when unset). `bay ls --json`
and `bay tree --json` include them only when set (`--rows` output uses
`bay_item` and `bay_role`).

```
bay item                                  # print current bay's item
bay item docket                           # set the item (this bay is primary)
bay item b3 docket --role review          # set by ID, with a role
bay item b3 other --replace               # change item
bay role helper                           # set current bay's role
bay new --item docket --role helper       # create a bay with item and role
bay item --all --json                     # every bay that names an item
```

`bay item --all --json` reads bay's state only (no git or tmux checks), so
it is fast enough to run on every docket command:

```json
[
  { "dock": "bay", "bay": "b20", "item": "bay-item-link" },
  { "dock": "loom", "bay": "b42", "item": "people-restart", "role": "helper", "state": "pr",
    "close_blocked": "3 files" }
]
```

`close_blocked` is why bay could not close the bay, and is omitted when
nothing is known to stop it.

#### `bay spinoff <name>`

Move a topic of this conversation to its own docket item and session, so
that this session can return to its own topic. Use it when the person asks
to spin a topic off.

```
bay spinoff view-search --title "Search the list" \
    --purpose "why the item exists and what done means" \
    --state "where the discussion stopped, in a few lines" \
    --brief brief.md --since "words from the message where the topic began"
bay spinoff ... --wait            # save it, without a bay or an agent
```

`--brief` (a file, or `-` for standard input) becomes the item's Handoff.
Put in it what was said, what was decided or rejected and why, and what is
open. `--since` takes words found in exactly one message of the person or
another session; the messages from there on are saved in a file, without
tool output, and the Handoff names it. It works in Claude sessions; in
others use `--no-messages`.

The new item goes under the current item when that is an area, and beside
it when that is a goal. `--under <item>` or `--top` overrides this.
`--dock <dock>` names the dock where the work belongs. Give it when that is
not the current one, also with `--wait`: it is recorded on the item as
recommended. `--from <item>` names the original when the bay has no item. The move is
logged on the original. The bay is created without leaving the current
window, at once, without a check of the machine's load. The agent is
started with an instruction to begin from the item's record; an agent
started in the bay any other way is given no instruction.

Afterwards, in the original session: say what moved, which item has it, and
what is still open here. Do not take the topic up again. If it is raised
here, pass the message on to the new item's session (`bay who <bay>` gives
its address). The new session sends one line when a decision affects the
original and when its item closes; longer conversations are fine.

#### `bay start <item>`

Start a session for a docket item: create its bay, without leaving the
current window, and start an agent that begins from the item's record.
The agent is told to say where the work stands and continue it: to make
ordinary decisions itself, record the questionable ones with `docket
decided`, and ask Mike only for a design decision the record does not
settle, a trial, or a problem that blocks the work.
On an area, the agent is told to follow `~/.config/agent-instructions/area-session.md`
when that file exists, and gets the item's instruction otherwise.

```
bay start view-search               # create the bay and start the agent
bay start view-search --dock labs   # in another dock
bay start --show view-search        # what an agent would be given; changes nothing
bay start view-search --role review # a second session, beside the primary bay
```

`--role` needs an item that has a primary bay. The new bay gets that role
and goes in the primary bay's dock unless `--dock` is given. `--prompt
<text>` or `--prompt-file <file>` replaces the default first instruction,
which says to read the record, leave State and Handoff to the primary
session, and wait. `--role` cannot be combined with `--branch`.
An instruction is refused when it is empty, begins with a dash, is one
word, holds a zero byte, or has more than 12,000 bytes once quoted for the
shell, where an apostrophe takes four; put a long one in a file and write
"Read <file> and follow it".

It works on any open item or area that has no primary bay, including one
whose last bay was closed. The bay begins at the default branch as last
fetched, or with `--branch <branch>` at a branch that a closed bay left. `--agent` names the agent,
and `--account` the login it runs under (see `bay surface new`).
An agent with `helpers` in the config directs other models: its first
instruction also names them and says how to give them rounds and to clean
up after them: `bay agent remove-clone <number>` and
`git branch -d implement/<number>` once a round's branch is merged.
Without `--dock`, the dock is that of the item's last closed bay, or the
first recommended for the item (`docket site <item> dock <dock>`; an item
can have several), or the usual one of the nearest area that names one, or
the one all bays of its area are in, or the current one. Without `--agent`,
the agent is the usual one of the nearest area that names one, or else the
dock's default. `docket set <area> --repo DOCK --agent AGENT` names both, and
the agent `default` is the dock's default.

#### `bay state [id] [<state>]`

Record where the bay's work is with one mark, its lifecycle state. Set it
at each change of state. Give the word or the mark:

```
🧱 building   building
💬 answering  answering a question
🐤 judging    waiting for the person to judge the result
✋ trying     waiting for the person to try something by hand
📚 stacked    stacked on unmerged work
🔎 review     built and waits for its area to review and merge it
🦚 pr         looking after an open PR
👀 ci         watching CI
🪻 merged     merged and doing follow-ups
🚨 main       fixing a broken main branch
🫖 done       nothing left to do; the bay can be closed
```

Set `review` once the PR is built, CI passes, and you have told the area
with `docket report`. The item's row then shows ‖ (waits on something
outside), and its area's row counts it after ↑, so the area's session sees
work to land. Move to `pr` or `ci` while you work on the PR again, and back
to `review` when it waits again.

Run in a bay's pane with no ID, `bay state <state>` sets the state of that
pane, and `bay state --clear` removes it. Either one removes any state set
on the bay itself. A bay with several agents
keeps one state per agent pane. The bay's state is then the strongest of
them: first a state that waits for the person (judging, trying), then one
where an agent works (building, answering, main), then stacked and review, then the
landing states (pr, ci, merged, done). Of two equally strong, the pane with
the lower surface number decides. An item address with a pane, such as
`collection-naming/agent`, names a pane's state. A bay ID or an item
address without a pane names the bay: setting the bay's own state is
refused while a pane has one, and `--clear` on the bay removes the bay's
state and every pane's.

`bay state` prints the bay's mark and word (nothing if unset), followed by
one line per pane when more than one pane has a state; `bay state --clear`
removes the state it would set; any other value is refused. The docket view works out the mark
on the item's row from it, and shows the mark and word on the item's status
page. The state stays when the session
ends, so set the state that remains true after you stop: `judging` while
the person is to look at the result, `done` when nothing is left. The bay's
worked-out state is `state` in `bay show --json`, `bay ls --json`,
`bay tree --json` and `bay item --all --json` (omitted when unset), and
`bay_state` in `--rows` output. A pane's own state is `state` on its
surface in the `--json` output of `bay show`, `bay ls` and `bay tree`, and
`st` in `bay show`.

```
bay state building                        # set current bay's state
bay state 🦚                              # same as: bay state pr
bay state b3 judging                      # set by ID
bay state collection-naming/agent ci      # set a pane's state
bay state                                 # print: 🦚 pr
```

### Navigation

#### `bay go [query]`

Navigate between bays within the current dock. This is
intra-dock navigation.

- No args: opens a picker showing all bays in the dock.
- With query: fuzzy-matches ID, Name, branch, or PR number — the
  picker is friendly here even though strict CLI args aren't.
- `--waiting`: filter to bays with waiting agents.
- `--next-waiting`: jump to next waiting bay, cycling.

```
bay go                       # pick from bays
bay go auth-fix              # fuzzy: matches Name "auth-fix"
bay go b1                    # fuzzy: matches ID "b1"
bay go 347                   # match by PR number
bay go --waiting             # filter to waiting
bay go --next-waiting        # cycle through waiting
```

#### `bay surface go [query]`

Navigate between surfaces within the current bay. This is
intra-bay navigation.

- No args: opens a picker showing all surfaces in the bay.
- With query: fuzzy-matches surface name or type. One match jumps
  directly; multiple opens the picker pre-filtered.
- `--next-waiting`: jump to next waiting surface in the bay.

```
bay surface go                      # pick from surfaces
bay surface go shell                # jump to the shell surface
bay surface go --next-waiting       # jump to next waiting surface
```

#### `bay surface next` / `bay surface prev`

Cycle to the next or previous surface within the current bay.

#### `bay palette` (hidden)

Backs the `Option+p` command palette popup. Not an agent-facing
command — it opens an interactive picker inside a tmux popup and is
intended for human use. Agents should invoke the underlying commands
(`bay go`, `bay shell`, `bay describe`, etc.) directly.

Human home palette entries map to:

```
bay home
bay shell --bay home
bay edit --bay home
bay agent --bay home
bay agent <type> --bay home
```

The human `Option+o h` submenu maps to `Enter` for `bay home`, `s` for
`bay shell --bay home`, `e` for `bay edit --bay home`, and
`c`/`x`/`g`/`f`/`o` for Claude, Codex, Antigravity, Fable and Opus
agents in home.

#### `bay next` / `bay prev`

Cycle to the next or previous bay within the current dock.

#### `bay who [address]`

Show the Claude Code session occupying a bay surface, whichever Claude
login it runs under, and the address to reach it with `SendMessage`.
Read-only.

The address is a bay address: `b100`, `loom:b100`, `b100:agent2`, or
`loom:b100:agent2`, or an item address: `collection-naming`,
`collection-naming:review`, or either with `/agent2`. With two parts, the
first is a dock if one has that name, otherwise a bay, and then an item
and role when no bay has that ID. With no surface:

- The surface named `agent` is used when Claude runs in it.
- Otherwise the one surface in the bay that runs Claude is used. The
  lookup goes by the pane's processes, not the surface type, so Claude
  started in a `shell` surface counts.
- Several surfaces run Claude and none is named `agent`: an error
  that lists them. Pick one and pass `bay:surface`.
- None runs Claude: an unoccupied result (`occupied: false`).

With no argument, reports your own surface. Use its `bay_address` to
sign messages.

```
bay who loom:b100            # human-readable
bay who b100:agent2 --json   # machine-readable
bay who collection-naming:review/agent   # by item, role and surface
bay who --json               # your own surface
```

JSON (`--json`):

```json
{
  "dock": "loom",
  "bay": "b100",
  "surface": "agent",
  "bay_address": "loom:b100:agent",
  "pane": "%358",
  "occupied": true,
  "pid": 88226,
  "login": "/Users/you/.claude2",
  "session_id": "ef997319-ab4a-429d-9e37-0eb257dec408",
  "session_name": "b100-fe",
  "status": "busy",
  "version": "2.1.329",
  "agent": "claude",
  "transport": "claude-uds",
  "address": "uds:/tmp/cc-socks/88226.sock"
}
```

An unoccupied surface has `"occupied": false`, a `reason`, and no
`address`. It has a `pid` (and the session fields) when a Claude
process is in the pane but no messaging socket of its own is open. It has a
`pid` and an `agent` of `agy` or `codex` when that program runs in the
surface: it cannot be reached with `SendMessage`. When bay has stopped the
session of an area there, `reason` gives the command that starts it.
`login` is the process's `CLAUDE_CONFIG_DIR` (`~/.claude` when unset).
`session_name`, `status` and `version` come from Claude Code's own
session record in that directory. Any of them may be missing. `status`
is whatever Claude Code records: `busy`, `idle`, `waiting` and `shell`
have been seen.

`agent` is the kind of agent found in the surface (`claude`, `agy` for
Antigravity, or `codex`), and `transport` says how to send to `address`:
`claude-uds` means Claude Code's `SendMessage` with `to` set to the
address. Read `transport` rather than assuming one, since other agents
and transports may be added.

`address` is always a socket `lsof` shows open in the Claude process:
the one the session record names, or, with no record, the one named
`<pid>.sock`. Bay never guesses among other sockets. The exit status is
0 for both occupied and unoccupied results. It is non-zero when the
address doesn't resolve or is ambiguous, or when the process's sockets
can't be inspected (`lsof` missing, or it reports an error). An error
is not "nobody is there".

A surface counts as occupied only when its recorded pane is still in the
dock's own tmux session, so a pane ID reused after a tmux restart can't
send you to another bay. `bay who` never changes bay's state.

#### `bay peers [--dock DOCK]`

List every bay surface that has a Claude session in it, under any Claude
login, one row per surface. This is the cross-login counterpart of
Claude Code's `ListAgents`, which shows only sessions under your own
login. Rows are keyed by bay address, which survives a session restart
or a move to another login. Only bay surfaces are listed: Claude
sessions outside bays are not. Read-only.

```
bay peers                 # table: bay address, status, login, session, version, address
bay peers --json          # machine-readable
bay peers --dock loom     # one dock
```

`--json` prints an array of `bay who --json` objects, one per surface,
plus `"self": true` on your own surface. A surface whose Claude has no
messaging socket, or whose sockets can't be inspected, is listed with
no `address` and a `reason`. A dock whose tmux session can't be read,
or a surface whose tmux window can't be read, is skipped with a warning on stderr,
so one failure doesn't hide the rest.

#### `bay docket view`

Open the tmux session named `_docket`: a list of the work items kept by the
separate `docket` tool on the left, and on the right the bay window of the
item chosen in the list. It is a view for the person at the terminal. An
agent has no reason to run it, and must not type into the windows it shows.
It reads docket's files and bay's manifest. It changes an item's level
when the person presses `>` or `<`, runs `docket promote`, `docket keep`
or `docket drop` when the person reviews an idea or paused item on an
area's status page, moves an item among its siblings
when the person presses `[` or `]`, closes an item when the
person presses `x`, reopens a closed item on `R`, makes a
follow-up item on `N`, and starts a session for an item, as `bay start`
does, when the person presses `S`. It keeps its marks and hotlist in
docket's root item folder (`items/_root/marks.json`, `hotlist.json`,
`hotlist-place.json`, and `reminders-dismissed.json` for the reminders
the person dismissed),
and the list's width in bay's data folder. The root of docket's tree is the
item `_root`; the list's first row, the desk, stands for it. An item that
`docket rename` renamed keeps its old names in `aliases` in its
`item.json`. A bay whose item is an old name is shown under the item, and
the view's marks, hotlist, folds and cursor move to the new name. Each
time docket's files change it runs `docket doctor --files --json`, which
changes nothing, and shows the number of problems it finds on the desk's
row; the status page of `_root` lists them.

Each item's row begins with one mark that says who has the next move:
`▶` needs the person, `●` an agent is working, `‖` waits on something
outside, `✓` done and landing, `○` idle, `▷` no bay (yours to start).
A closed item shows `■`, and a half-closed one `⊡` (or `▶` when its bay
needs the person). The view works the
mark out from docket's questions, trials, holds and work state, from each
pane's lifecycle state (`bay state`), from bay's waiting mark on each
pane, and from a Claude conversation that ends in a usage limit not yet
reset, which reads as out of quota. A Claude Code session in one of the
bay's windows that is in the middle of a turn, as the record Claude Code
keeps for each running process says, makes the row read `●` whatever the
lifecycle state. When a bay has several agent panes, the words after the
mark name the pane. Keeping `bay state` current is what makes a row read
`✓` once its PR is open and its agent has ended its turn.

An item with several bays has one row, which counts every question and
trial of the item. The header above the right side has a tab for each bay,
with `▶` on a tab whose bay needs the person.

An open goal in front shows an age (`▁` `▃` `▅` `▇`) once nobody has worked
on it for 2, 4, 8 or 16 weekdays. The count starts at the last of: a prompt
the person typed in one of the item's bays, an answer, a trial's verdict or
a decision dismissed or reversed, the item's creation or move to front, and
an agent's turn in one of its bays that lasted two minutes or more. While
the view runs, a prompt sent with tmux send-keys is not counted as the
person's. A hold pauses the age only when it names another open goal in
front (`docket hold --item`) or a date (`docket hold --until`); the count
starts again when it ends. The view reads the agents' transcripts for this
and keeps what it found in `docket-activity.json` in bay's data folder.

#### `bay docket new "<what the work is>" [--under ITEM] [--name NAME] [--start | --idea] [--ongoing] [--repo NAME] [--agent NAME] [--account NAME]`

Create a docket item. The text's first line becomes the title, the whole
text the Purpose, and the title's first words the name. A line of the text
that is a heading of the record, such as `## State`, is stored and shown with
a backslash before it. The first line of the output
is the item's name. Without a flag the item is front work with no session.

- `--under ITEM`: the place in the tree. An empty value is the top. The
  default is the nearest open area at or above your bay's item. When there is
  none, it is the area `inbox`, or for a new area the top. The place chosen
  is printed on standard error.
- `--idea`: an idea, which needs a place under an area. `--ongoing`: an area.
- `--start`: also make a bay in the background, and start an agent in it with
  the text as its first instruction. `--repo` names the dock whose checkout
  the worktree comes from. The default is the usual one of the nearest area
  that names one (`docket set <area> --repo DOCK --agent AGENT`), or the dock
  that the area's other bays use, or else the current one. The default agent
  is the area's usual one, or else the dock's. What can be checked, such as the dock and the
  agent, is checked before the item is made. When the agent then does not
  start, the item stays, and the error names the `bay start` command to run.

```bash
bay docket new "Search the item list" --under docket --start --repo bay
```

#### `bay docket round <number>`

Print the page of a headless round: its result and commits once it has ended,
its brief, and what its agent wrote and did, with the last lines of each
command's output. Use it to see how far a running round is. In a terminal the
page stays open and follows the round.

#### `bay docket status <item> [--closing]`

With `--closing`, print what closing the item would ignore: its open
questions and trials in full, and the decisions not yet dismissed.

Print the status page of a docket item or area. The page begins with the
item's mark beside its state in words, then "Where this stands" (the first
lines of the State section of its record), "Decide" (each open question,
whole and in its parts: what is asked, context, options, recommendation),
"Acknowledge" (each major decision made without the person, and a count of
the others) and "Try" (each open trial). Each bay with its lifecycle state,
what is left (`docket set <item> --remaining`) and what finished in the
last seven days follow. An area's page takes into those sections what each
child raises: the open questions and trials and the major decisions of the
child and of the items beneath it, at most five for a child. When the area
has a summary (`docket summary`), the page begins with it in place of "Where
this stands", and takes from beneath only the entries that the summary names
under Decisions; it counts the others. Under "From
below" it has one line for each child. A decision is major when it was
recorded with `docket decided --weight major`, or its text begins
"EXCEPTION TO A STATED RULE"; one recorded with `--weight minor` is never
shown on a page. Questions are ordered by weight (`docket ask --weight
major|normal|minor`, changed with `docket weigh`): after those that stop
all work, the major ones come first, then the normal ones, each the oldest
first, on an area's page across all its children. A minor question, one
whose answer would only override a recommendation the work already goes
on with, is shown further down under "Can wait". A question is laid out in parts when its text names them
("Context:", "Options:" with "(a)", "(b)", "Recommendation:"), so write
questions that way. A pointer to another item's entry, written as the
item's name, a space and the entry's id (`answer-once q5`), is shown with
that entry's state now in brackets after it, such as `answer-once q5
[answered 2026-12-14: (a) keep it]`; point to a question this way in
place of copying its words. The page of `_root` is the page for the whole tree,
which begins with the alerts (`docket alert`). In a terminal the page stays open and takes keys;
with its output piped it prints the page and exits. It reads docket's files
and bay's manifest. It changes docket only when the person presses a key on
the page: `d` runs `docket dismiss`, `r` runs `docket reverse` or
`docket answer`, `a` and `y` run `docket answer`, and `c` runs
`docket clear`. On a question asked with options
(`docket ask <item> "<question>" --option a "<words>" --option b "<words>"`),
the page shows the stored options. When the answer typed after `a`
begins with exactly one option's label (`(b) ...`, `b`, `b: ...`,
`b, ...`), or the recommendation `y` accepts begins with one
(`Recommended: (a)`), the page records that option at once. Otherwise
`a` and `y` first ask which option the answer chose. `docket answer`
records it with
`--option "<label>: <words>"`, giving the words the page showed, or
`--no-option`. The page does not look for options in a question's text
to answer it. Each
entry's line names its item and id, such as `restart q1`.

Run `docket follow <item>` as a background command to be told when the
person answers, dismisses or reverses an entry of your item or of one its
record points to, or when the item is closed or reopened; for an area, also
when that happens to an item directly beneath it. It waits, prints a line
for each change, and ends, which wakes you; act on the lines and run it
again. It begins where the last one ended, so nothing between is lost, and
it leaves out what your own session did.

When no session in the bay follows the item and the person answers or
reverses an entry on the page, the page types one line into the agent
session (Claude Code, Antigravity or Codex) of the bay the entry came from,
or of the item's bay when the entry records none and the item has exactly
one:

    docket: <item> <id> was answered on the status page. Run docket show <item> and act on it.

(`reversed` for a reversal.) The line is from the person's view, not from
the person. Run `docket show <item>`, read the entry's answer, and act on
it as on an answer given in the session. An answer that accepts a
recommendation reads `Accepted the recommendation: <its words>`. An entry
records the bay it came from when it is asked with `docket ask`; for an
older entry, `docket claim <item> <id>` run from the bay records it.

When the line was pasted but Enter was not pressed, the page says that the
line is still in the session's input box and that someone must send it or clear
it, or that what became of it is not known. bay never clears the box.

#### `bay docket tell [--from mike|docket|agent] [--id <id>] <area> <text>`

Give a line to the session of a docket area, or of the desk when the area
is `_root`. It exits 0 only when exactly one session holds the line, and
prints what was done. It never closes a session.

- When Claude runs in a pane of the area's primary bay's windows, the
  line is typed into it. Every pane of those windows counts, whether or
  not bay records a surface for it. When several run Claude, the one in
  the surface named `agent` gets it; otherwise it is an error naming the
  panes. Nothing is typed into a session showing a prompt, an input box
  holding typed text, a pane in tmux's copy mode, or input in any vim
  mode but insert mode. Enter is pressed only when the input box then
  shows the line and nothing else. When the line was pasted but Enter was
  not pressed, when the line stays in the box after Enter, or when the pane
  cannot be read after Enter, the outcome is `unsure`: the line may have
  arrived. The note says when the line is still in the input box, where
  someone must send it or clear it.
- When none runs, a session is started with the area's first instruction
  and the line: an agent surface in the bay, or a new bay with `bay
  start`. For the desk, `docket desk`. It then waits up to 90 seconds for
  the session to hold the line. When it does not, nothing is closed, and
  the outcome says the line may not have arrived.
- When bay cannot tell whether the area has a session (a recorded pane is
  not live, or an agent surface runs another program), it refuses and
  starts nothing.

A line that begins with `/` or `!`, or holds a control character or line
break, is refused. `--from` says who wrote the line; a new session's first
instruction says so, and only `mike` is presented as Mike's message.
Messages to one area are given one at a time. `--id` names a message: a
rerun of an id that was given, or may have arrived, gives nothing, and a
rerun of one that was not given gives it again. After an `unsure` outcome,
look at the session: when it does not have the line and its input box does
not hold it, give the line again with a new `--id`. Each change to a message
is a JSON line in `~/.local/share/bay/area-tell/<area>.log` (`id`, `area`,
`text`, `from`, `at`, `pid`, `done`, `ok`, `unsure`, `note`, and `attempt`
while it is being given); a message's state is its last line, and
messages leave the log after a day. When a run stopped part-way, the next
run for the area first checks, from the session as found afresh, whether
that message arrived, and gives it only when it can tell it did not. A
stopped message sent more than ten minutes ago is never given. The
status page reads that log. It refuses while
`~/.config/agent-instructions/area-session.md` is missing. Docket runs it
with `--from docket` for `docket report` when the area has
`--start-on-report on`.

An area's session follows that file. It reads the reports items send it
with `docket reports <area>`, and marks each one with
`docket handled <area> <item> <id> "<what was done>"`, such as
`docket handled docket restart r2 "merged"`. A report made before reports
were kept in the item that sends it, or docket's own report that a session
was not started, has a number of the area's alone and is marked with
`docket handled <area> <area> <id> "<what was done>"`; the number alone also
names it while no report an item sent to the area has the same number. An item's session tells its
area about something that needs it, such as being ready for review or
stalled, with `docket report <item> "<text>"`.

#### `bay docket priority <item> [--json]`

Print what says how important a docket item's work is. `docket priority`
runs it. Other programs use this and do not read docket's files. `<item>`
is the item's name, an old name of it, or its fixed id.

```json
{
  "item": "restart",
  "id": "k3v9",
  "status": "open",
  "level": "front",
  "place": 2,
  "siblings": 5,
  "share": 20,
  "share_from": "tooling",
  "parents": ["docket", "tooling"]
}
```

- `level`: `front`, `paused`, `idea`, `back` or `shelved`.
- `place`: the item's place among the open items with the same parent,
  from 1, and `siblings` is how many there are, the item included. A
  closed item has place 0.
- `share`: the item's share of the machine, a weight beside the other
  shares. An item with no share of its own has the share of the nearest
  item above that has one, and `share_from` names the item it comes from.
  Items with the same `share_from` use one share together. `share` is
  `null` and `share_from` is `""` when neither the item nor an item above
  it has a share.
- `parents`: the items above it, nearest first.

`docket set <area> --share <number>` sets a share. Only an area can be given
one.

#### `bay docket check [dock/bay...] [--show] [--force]`

Compare what each bay's agent session says with the docket entries for the
bay, and report the differences. It reads the session's transcript, as the
description worker does, and asks the configured describe command's model.
It never changes docket. The kinds of difference:

- `not in docket`: the session's latest reply asks the person for a decision,
  a review or a go-ahead that no open entry records. Record it with
  `docket ask`.
- `answered in the session`: a message from the person answers an entry that
  docket still holds open. Record it with `docket answer`.
- `no longer needs an answer`: the session shows an open entry needs no answer.
  Close it with `docket withdraw`.

Each finding quotes the session, and a model makes the comparison, so check
the quotation before acting. A bay is checked when it has entries, or works on
an open item. Reports are kept under bay's data directory in `docket-check/`,
and a bay whose session and entries are unchanged is not asked again.
`--show` prints the kept reports; `--force` checks again.

#### `bay docket running [--json]`

List every agent session in a tmux pane, and every headless round that runs
or waits for its turn. Each line gives the docket item, the tab, the program,
the login, the computer, the state, and the time in that state. The command
changes nothing.

`--json` prints an array of `{"item", "bay", "tab", "pane", "round",
"program", "login", "computer", "state", "since"}`. A field that is not known
or does not apply is left out: a session has a `pane`, and a headless round
has a `round`, such as `r12`. `bay` is `dock/bay`. `state` of a Claude session
is what Claude says: `busy`, `idle`, `waiting` (for a person) or `shell`
(idle, while a command it started runs). `state` of Codex and Antigravity is
`running`, without `since`. A headless round is `running` or `waiting` (for
its turn).

#### `bay docket unattended [--json]`

List the open goals at the front that nobody moves next, and how long
nothing has happened on each. An item is left out when one of these moves it:

- an agent that is in the middle of a turn in one of its bays, or a headless
  round that runs or waits there;
- the person, through an open question or trial;
- the area above, through a report the item sent that is not handled;
- something outside, through a hold. A hold counts until the item it names
  closes or its date comes. A hold that names neither counts for seven days.

A bay's lifecycle state does not count, and a decision made without the
person does not. Areas are left out. The time counts from the last change to
the item's record, prompt or agent's work in its bays, end of a hold, or
handling of a report it sent. The command changes nothing in docket.

`--json` prints an array of `{"item", "area", "since", "told"}`. `area` is
the area that hears the item's reports, or `_root` for the desk. `told` is true when
docket has already reported the item as unattended and nothing has happened
on it since.

The monitor reports an item that has been unattended for four hours to the
area above, once, with `docket report <item> --unattended`, and tells or
starts the area's session. To settle such a report, continue the item, hold
it, pause it or close it, and then mark the report handled.

The monitor also stops the session of an area 30 minutes after its last turn,
unless `docket set <area> --keep-running on` was given. It goes on while a
command it started, other than `docket follow`, or a headless round in its bay
runs, while an agent inside it works, and while a terminal shows its window. So
finish each turn with the area's
record complete. A message to the area starts the session again at once. The
monitor starts it, within about ten minutes, for a report to the area, unless
`--start-on-report off` was given, and for anything `docket follow` would have
told it. It starts with the same conversation within an hour of the last
turn, and from the record after that. When you start again, run
`docket follow` again. A timer inside the session,
such as a scheduled wake-up, does not keep it running and is lost.

#### `bay docket summary <area> [--json]`

Print what an area's summary is written from: the summary now and what
changed since, the summaries of the areas directly beneath, and where each of
the area's own items stands, with its open questions, trials and major
decisions. `--json` prints `{"text", "saw"}`; `saw` is the facts that docket
keeps with the summary, by which bay sees later that it is out of date.

Use `docket summary <area>`, which runs this command and adds the number of
the reading. Write from that text alone, then run one of:

```
docket summary <area> --reading <number> --write "<text>"   # - reads stdin
docket summary <area> --reading <number> --same             # it still holds
```

The text has the parts `For:`, `Now:`, `Next:` and `Decisions:`, each at the
start of a line, and at most 200 words. Name a question, trial or major
decision under Decisions as its item and id (`answer-once q5`) to show it in
full on the area's page. Use `--same` when the words still hold, because new
words make the summary of the area above out of date.

The monitor asks an area's session for a summary that is out of date, at most
every four hours, and starts the session when none runs. The person asks at
once with `u` on the area's page.

### Surface commands

#### `bay surface new <kind> [args] [--bay BAY] [--dock DOCK] [--window|--split h|v]`

Add a surface to a bay. `<kind>` is one of `shell`, `agent`,
`cmd`, or `edit`. `--bay` selects which bay (default: current).
Defaults to a vertical split in the current tmux window. Use
`--window` for a new tmux window.

Alias: `bay sf new`.

```
bay surface new shell                       # shell as split pane
bay surface new shell tests                 # surface named "tests"
bay surface new agent codex                 # agent as split pane
bay surface new cmd "npm test" tests        # named cmd surface
bay surface new shell --window              # shell in new tmux window
bay surface new shell --bay b1               # in a different bay
bay surface new cmd "git pull --ff-only" --bay home
bay sf new edit                             # editor surface
bay surface new agent claude --account second  # under a login from [accounts]
```

`--account NAME` (agent only, also on `bay agent`, `bay new`, `bay start`
and `bay spinoff`) starts the agent under a login named in the config's
`[accounts]` table, each with a `program` (claude or codex) and a
`config_dir` (absolute, or starting with `~/`). Bay sets
`CLAUDE_CONFIG_DIR` or `CODEX_HOME` for it, removes the variable when the
folder is the program's default, and records the account on the pane, so
recovery and `bay sf restore` start the pane under the same login. An
account that is not configured, is for another program, or whose folder
is not absolute or is missing is refused before anything is made.
`--account default` names the program's own login (`~/.claude` or
`~/.codex`) without an entry in `[accounts]`, unless the config has an
account of that name.
`bay spinoff --wait` refuses `--account`, since it starts no agent.
Without `--account`, an agent whose program has two or more logins (the
configured accounts for that program, plus its default folder when no
account names it) starts under the login bay chooses: of the logins
under 90% of their weekly quota used, the one whose quota resets
soonest; when all are at 90% or more, the one least used. Without `--agent` either, if every login of the default agent's program
is at 90% or more, bay falls back to the first agent in
`fallback_agents` (configured top-level or per-dock; off when unset)
that has a login under 90% used. A restored pane keeps
its agent and login. With one login and no fallback, or no usage reading
for the primary program, the agent keeps what the tmux server's
environment has: normally no such variable, so the program's default
login. `bay quota` shows the readings across Claude, Codex, and
Antigravity. A Claude agent under a login other
than `~/.claude` is started with `--settings` naming the memory folder
`~/.claude` keeps for the project (`autoMemoryDirectory`), so every login
shares the same memories. A surface's JSON
then carries `"account": "second"`; the login its agent actually runs
under is `running.login`.

#### `bay surface close <name> [--bay BAY] [--dock DOCK] [--force]`

Close a named surface. Pass `self` to close the current pane's
surface. Two protections may apply (both skipped by `--force`):

- **Last surface in bay, non-interactive invocation**: requires
  a second close attempt for the same bay while a tmux status
  message is still displayed (~4 seconds; the message duration *is*
  the deadline). The first attempt flashes the message and exits 0
  without closing. Designed to keep a stray `Option+w` from collapsing
  a bay's only pane. Interactive command-line closes proceed on
  the first command. Agents invoking close programmatically should pass
  `--force`.
- **Agent surface (non-last)**: TTY y/N prompt to protect conversation
  context. Auto-confirms when stdin is not a terminal.

```
bay sf close shell-2
bay sf close self
bay sf close agent --force
```

#### `bay surface restore [--list]`

Restore the most recently closed surface in the current dock
(undo-close). Bay keeps a per-dock LRU queue of the last 10
bay-initiated closes or sync-discovered pane exits, retained for 1
hour. Pops the top entry and recreates the surface in its parent bay.
If the parent bay is already gone (e.g. the 60s orphan-cleanup grace
window elapsed), the entry is silently discarded — call again to skip
past stale entries.

Agent surfaces relaunch with the agent's configured `resume_args`,
so the prior session continues rather than starting fresh. The
agent's `launch_args` (launch-only flags such as `--model`) are not
replayed — the resumed session keeps its own session state.

```
bay sf restore            # restore most recent
bay sf restore --list     # show the queue without restoring
bay restore               # alias
bay restore --bay b1001   # open a closed bay again, with the files saved when it closed
```

Bound to `Option+z` in tmux (mirror of `Option+w`, which closes a surface).

#### `bay surface show [name] [--bay BAY] [--dock DOCK]`

Print details for a surface. Defaults to the current pane's surface.

#### `bay surface move [surface] [--agent AGENT] [--account ACCOUNT] [--fresh] [--force] [--bay BAY] [--dock DOCK]`

Move the work of an agent pane to another login or agent program. For
cross-program moves (and same-program moves with `--fresh`), bay writes
a handoff markdown file (docket item pointer, git state, mechanical
extract of the prior conversation up to 40,000 characters, and the
original transcript path), starts the new agent in a new pane beside the
earlier one, confirms it runs, and then closes the earlier pane when
Claude runs in it. If the new agent does not start, the new pane is removed and the earlier pane
stays as it was. Without `--agent` or `--account`, bay prefers another
login of the same program under 90% used before falling back to
`fallback_agents`. The work never moves to the login that the pane
already runs under: an `--account` that names it is refused, and `--agent`
with the pane's own program needs another login under 90%. The handoff
has an extract and a transcript path only when bay knows which
conversation ran in the pane (not when it found only the newest one in
the folder), and an extract only for Claude and Codex; without an extract
it says why. Without `--force`, the pane must be stopped at a
usage limit, or idle on a login at 90% or more (refusing panes in an
active carry-on or move).

The earlier pane is named `<name>-moving` until it closes. Bay closes only
the pane of a Claude, and only while it runs the session that was moved,
in the same unchanged conversation, idle or at a usage limit. The pane of
Codex, Antigravity or another program always stays open, because bay
cannot tell whether it is idle. When the pane stays open, the command
prints a warning and exits with 0, and `left_open` on the surface in
`bay show --json` says why; close the pane that is not wanted. With
`--force`, a Claude in the middle of a turn is moved, and bay's monitor
closes its pane when the turn ends. The monitor also ends the move of a
Claude whose command stopped part way. While both panes are open, neither
can be moved again, unless no agent runs in the earlier one.

#### `bay surface rename [old] <new> [--bay BAY] [--dock DOCK]`

Rename a surface. With one arg, renames the current surface.

#### `bay surface carry-on [name] [--account NAME] [--force] [--bay BAY] [--dock DOCK]`

Carry on a Claude conversation that stopped at its login's usage limit:
bay copies it into another login's folder and resumes the copy there, in a
new pane beside the stopped one. Defaults to the current pane. The new
pane takes over the stopped pane's name, lifecycle state and so its
address. The stopped pane is named `<name>-stopped` and stays open until
Claude has answered in the new one; then bay's monitor closes it, because
its session would go on by itself when the limit resets. When the new
pane closes before that, the stopped one gets its name and state back.
The stopped conversation is unchanged, and `bay show` gives the command
that resumes it (`left` in its JSON). When Claude does not start in the
new pane, the stopped one is as it was, and the command exits with an
error. The command takes several seconds, because it waits for Claude to
start.

Claude waits in the new pane for the person to agree to go on with a
conversation that another account started, and then gives it a new
conversation ID. Do not answer that question for the person.

Bay's monitor also does this by itself, within about a minute of the
session stopping (off with `automatic = false` under `[carry_on]`), and
says so in the History of the docket item that the bay works on. It does
so once for each usage-limit notice, with at most 4 waiting for the
person at a time, and leaves alone work that is done, held, paused,
shelved or closed.

Without `--account`, bay chooses among the other Claude logins and leaves
out one that a pane, or a session that was carried on, shows to be at a
usage limit. It refuses when the best one left has used 90% of its quota
or more. A conversation that is not stopped at a limit still in force is
refused unless `--force` is given, which closes the earlier pane whatever
its session is doing. The monitor closes the stopped pane only while the
Claude process in it is the one that the list of what runs in each pane
named, and its conversation's file is what was copied. Otherwise the pane
stays open, and `left_open` on the surface in `bay show --json` says why.
Bay saves a new list after the hand-over. It refuses to copy
over a copy in the other login that has turns the stopped conversation
lacks.

```
bay sf carry-on                         # the current pane
bay sf carry-on b12:agent --account second
```

### Top-level shorthands

```
bay shell [name]       → shell as split pane (--window for new window)
bay agent [type]       → agent as split pane (--window for new window;
                         --with-item gives it the bay's docket item to read,
                         as the item's lead when no agent runs in the item's
                         own bay, and otherwise as a helper)
bay edit [bay]         → bay editor (--dock for all bays)
bay home               → focus/create dock checkout shell
bay restore            → bay surface restore (undo-close)
bay ls                 → list bays in current dock
bay tree               → list everything
bay pwd                → show current bay context
bay recover            → reconstruct state after reboot
bay backup             → copy bay's state to the [backup] repository
bay quota              → each login's quota usage across programs, and what bay would choose
bay running show       → what runs in each pane, from the newest saved list
```

#### `bay quota [--refresh] [--json]`

Show the latest quota reading of each login across Claude, Codex, and
Antigravity, and mark with `*` the login an agent started without
`--agent` or `--account` would run under. Readings come from `bay quota
statusline` (or a one-message `claude -p` request) for Claude, the
newest rollout log under `<codex_home>/sessions` for Codex, and `agy
usage --json` for Antigravity. `--refresh` updates stale or missing
readings now. JSON:

```json
{"chosen_agent": "opus", "logins": [
  {"program": "claude", "account": "", "login": "/Users/me/.claude", "chosen": false,
   "reading": {"program": "claude", "login": "/Users/me/.claude", "used_percent": 100,
               "resets_at": "2026-12-18T02:00:00-08:00", "read_at": "2026-12-16T13:40:00-08:00",
               "source": "request"}},
  {"program": "claude", "account": "claude2", "login": "/Users/me/.claude2", "chosen": true, "reading": {"...": "..."}},
  {"program": "codex", "account": "", "login": "/Users/me/.codex", "chosen": false, "reading": {"...": "..."}},
  {"program": "antigravity", "account": "", "login": "/Users/me/.gemini/antigravity-cli", "chosen": false, "reading": {"...": "..."}}
]}
```

`account` is `""` for the default login that no account names; `reading`
is absent for a login with no reading. When a 5-hour window of Codex or
Antigravity is full and the week is not, `used_percent` and `resets_at`
are those of the 5-hour window, and `reading.weekly` holds the weekly
`used_percent` and `resets_at`, which apply after that reset (0 and absent
when they are not known). A reset that is not known is
`0001-01-01T00:00:00Z`.

A Codex login whose workspace has no credits left, or is at its usage
limit, has `stop` beside `reading`: `{"reason": "the workspace has no
credits left", "until": "2026-12-21T09:00:00Z"}`. It counts as 100% used
until then, a day after Codex wrote so. After that its use is not known:
`stop` stays and `reading` is absent, until Codex writes a new record.

#### `bay quota plan [--threshold 90] [--json] [--notify]`

Inspect running agent panes on logins at or above `--threshold` (default
90% used, leaving 10% headroom for handoff) or stopped at a limit
notice. Recommends migrating on-screen and `front` items in priority
group order (`core`, `tooling`, `other` from `~/.local/share/load-sampler/shares.json`),
preferring another login of the same program (`bay sf carry-on` for a
Claude pane stopped at its limit, or `bay sf move ... --fresh` when
below the limit) before the `fallback_agents` of the pane's dock, and
marks non-front (`back`, `paused`, `idea`, or unlinked) sessions to pause
until reset. Groups
consolidated summaries by parent area, in order of their most urgent
action, as in `actions`. The plan sends a login one pane for each 10% of
its quota left below 90%, rounded up (5 panes at 40% used, 1 at 85%), in
priority order; a pane for which no login has room waits. The panes that a
login already has are not counted. The plan sends nothing to a login that a
pane shows to be at a usage limit, nor to one whose use is not known. A
Codex pane counts as stopped at its limit only when its own session file
says so: until the limit resets, or for a day when the file gives no reset.
Each `command` names the chosen login with `--account`, which is `default`
for the program's own folder when no account names it. With `--notify`,
sends one short notice to each owning area's running session.

#### `bay edit [bay] [--dock] [--editor CMD] [--window|--split h|v]`

Open the bay's root directory in an editor. Use the editor's
file browser to navigate within the project. To edit individual files,
open a shell instead.

Terminal editors (nvim, vim) create a tracked surface, splitting the
current window by default. Use `--window` for a new tmux window. The
surface is cleaned up when the editor exits. GUI editors (Cursor, VS
Code, Zed) launch and
return — running `bay edit` again focuses the existing window.

Editor resolution: `--editor` flag > `default_editor` in config >
`$VISUAL` > `$EDITOR` > probe (cursor, code, zed, nvim, vim).

```
bay edit                    # open current bay (default)
bay edit b1                 # open specific bay by ID
bay edit --bay home         # open the dock checkout
bay edit --editor vim       # use a specific editor this time
bay edit --dock             # dock editor (all bays)
bay edit --window           # terminal editor in new window
```

For editor configuration, see `bay config editor` below.

#### `bay config edit|show|path|editor [name]`

Manage bay's config file (`~/.config/bay/config.toml`).

```
bay config                      # show config-format docs
bay config edit                 # open config in your editor
bay config show                 # print effective config (TOML)
bay config path                 # print config file path
bay config editor               # print resolved editor command
bay config editor cursor        # set the default editor
```

The `editor` subcommand replaces the old `bay edit --set` and
`bay edit --show` flags.

#### `bay shell [name] [--bay BAY] [--dock DOCK] [--window|--split h|v]`

Open a shell surface in a bay. Defaults to a vertical split in
the current tmux window. Use `--window` for a new tmux window.

```
bay shell                   # shell as split pane
bay shell logs              # named "logs"
bay shell --window          # shell in new window
bay shell logs --bay b1       # in a different bay
bay shell --bay home        # shell in dock checkout
bay agent codex --bay home  # agent in dock checkout
```

### Headless round commands

```sh
review=$(bay agent codex --headless --brief review.txt)
round=$(bay agent codex --headless --role implement --brief implement.txt)
claude_review=$(bay agent claude --headless --brief review.txt)
fix=$(bay agent --headless --continue "$round" --brief fix.txt)
bay agent wait "$review" --timeout 10m --print
bay agent show "$round" --json
bay agent ls --all --json
bay agent ls --by-item --json
bay agent stop "$review"
```

Start in the current bay or select one with `--bay ID [--dock DOCK]`.
The agent is `codex`, `claude` or a profile of one, such as `opus`. With
none named, the round goes to the helper that the agent in your pane has
for the role: the first in its `helpers` list whose login is under 90%
used, where each helper is followed by its own `fallback_agents`. An agent
that took a lead's place has the lead's helpers. Without such a helper the
round goes to Codex. So does a round that names the bay with `--bay` from a
pane outside it. When every helper's login is used up, the command fails
and names the reset times.
Use `--brief -` for stdin and `--model MODEL` to select another model; name
the agent too when the round would go to a helper.
For a round, a profile may set only a model and a reasoning effort.
`--role` accepts `review` and `implement`. The default is `review`.
An implement round requires a commit at HEAD and creates its clone
after the load gate admits it. The start command prints the round
number when the runner publishes its record.
`--continue <number>` gives a finished Codex round's agent more work, with
its memory of that round. It is a new round in the same bay, with its own
number, clone and `implement/` branch, and it takes the agent, model, role
and name of the earlier one; giving any of those is an error. An implement
round starts from the bay's HEAD when that holds the earlier round's
commits, and otherwise from the earlier round's last commit. Uncommitted
changes in the earlier clone are not carried over. Rounds that are running
or `broken-off`, and Claude rounds, cannot be continued. The new round runs
under the login that has the conversation. `--continue` refuses while the
conversation is open in a pane of the bay, which it is until that pane
closes.
`open <number>` opens a finished Codex round's conversation in a new pane of
its bay, for the person to go on with. Codex works there in the bay's folder,
not in the round's clone, and with the permissions of any Codex pane. To give
a round more work yourself, use `--continue`.
`wait`, `show`, `ls`, `stop`, `open`, `bring-back`, and `remove-clone` are reserved program names under
`bay agent`. Profiles with those names must be renamed before they
can be launched with `bay agent`.

`wait` prints the result path if a result file exists. With `--print`,
it prints the file, including a partial result if one exists.
The exit code is 0 for `done` and 1 for `failed`, `stopped`,
`broken-off`, or a timeout. For an implement round, `wait` also lists
commits in the clone that were not brought back. `show`, `wait`,
`stop`, `bring-back` and `remove-clone` take the round number, used across the current
Bay state, or a name: a bare name in the current bay, or `item/name` or
`item:role/name`. `ls` lists rounds for the current bay, one per line:
number, state, dock/bay, role, name (`-` for none), and the profile or
model it was given (`-` for the program's own choice). Pass
`--all` to list the entire state directory. `ls --clones` lists implement
rounds whose clone is kept, one per line: number, dock/bay, what the
clone holds (`brought back as <branch>`, `not brought back`,
`commits off its branch`, `submodule commits`, `uncommitted changes`,
`no commits`, or `not checked`), the disk space that removing it would
free, and the clone's path. With `--json`, each record also has
`clone_bytes`. `ls --by-item` adds up the rounds of all bays, one line for
each docket item and lead (see below). Commits off a clone's
branch are those that any ref, reflog or HEAD in the clone reaches and
that neither the round's branch nor the repository holds. Files the
clone's `.gitignore` excludes are not counted. `bring-back <number>` brings a
finished round's commits back as `implement/<round>` when the runner
could not; it refuses while the round runs and once its branch was
brought back. `remove-clone <number>...`
deletes finished rounds' clones, with Bay's copies of their commits and
the rounds' temporary folders, and prints the space freed. The record and
result stay. In the record, `clone_removal_begun` is true once a removal
began to delete, and `clone_removed` gives the time. It refuses,
and lists what it found, when a clone holds commits that no ref of the
repository has (apart from a branch already brought back), uncommitted
files, ignored files that no `.bayignore` or `bayignore` pattern names, an
operation begun and not ended, a submodule's or another repository,
another worktree, or an incomplete Git log. It also refuses a
`broken-off` round, whose agent may still be running, a clone it
cannot check, and a `clone.removed` folder that no recorded removal made.
Even with `--force` it refuses a round whose recorded clone is not in the
round's own folder, as `bring-back` does. Otherwise `--force` deletes without checking and loses that work: ask
the person before you use it. A round awaiting its first
record reads as `waiting` while its runner
holds its lock or its folder is under 15 seconds old. After that it
reads as `broken-off` if the runner still has not published a record.

A live review runner holds locks on the worktree and its ancestor folders.
Bays that share the same state directory share this protection. Closing
a bay that would remove one of those folders fails, including with
`--force`. Batch close skips it and continues. Only a running review
refuses a close. Two closes of the same folder wait for each other for
up to 30 seconds, then the later one fails with "another close of this
folder is in progress". A close whose bay was removed meanwhile prints
"closed by another close while this one waited" and exits 0. Use
`bay agent ls --all` to find reviews started from other bays.

The sandbox covers the commands Codex runs for the round.
Your own Codex configuration, its MCP server commands and its hooks run
outside that sandbox, as they do in any Codex session.

`stop` prevents a waiting round from starting Codex. For a running
round, it sends SIGINT to Codex and sends SIGKILL if Codex is still
running after 10 seconds. The command waits up to 15 seconds.
A program Codex started and left running may continue under the
round's sandbox. If the runner is killed while Codex is running, the
round reads as `broken-off`. Codex may run on, and Bay allows the
worktree to close. Work from an implement round remains in its clone.

For implement rounds, `show` reports the starting commit and branch,
whether the starting bay was dirty, the commits made, and whether the
round's branch still contains its starting commit. It also gives the clone
path, any uncommitted changes, where HEAD ended if it left the round's
branch, commits in the clone that were not brought back, and the branch
brought back or the import error. Bay leaves any existing
branch of the same name in place.

`show --json` returns one record. `ls --json` returns an array of these
records. States are `waiting`, `running`, `done`, `failed`, and
`stopped`. Readers can also report `broken-off`. Optional fields include
`model`, `owner_session_id`, `conversation_id`, `started`, `ended`,
`exit_code`, and `error`.

```json
{
  "number": 12,
  "program": "codex",
  "role": "implement",
  "model": "example-model",
  "name": "implementer",
  "dock": "labs",
  "bay_id": "b1001",
  "worktree": "/worktrees/b1001",
  "folder": "16777233-42",
  "owner_session_id": "owner-uuid",
  "conversation_id": "codex-uuid",
  "login": "/home/me/.codex",
  "state": "done",
  "created": "2026-12-01T20:00:00Z",
  "started": "2026-12-01T20:00:01Z",
  "ended": "2026-12-01T20:01:00Z",
  "exit_code": 0,
  "brief_path": "/bay-data/headless/reviews/r12/brief",
  "events_path": "/bay-data/headless/reviews/r12/events.jsonl",
  "stderr_path": "/bay-data/headless/reviews/r12/stderr.log",
  "result_path": "/bay-data/headless/reviews/r12/result.md",
  "base_commit": "0f101112131415161718191a1b1c1d1e1f202122",
  "base_branch": "feature",
  "base_dirty": false,
  "repository": "/repos/example/.git",
  "clone": "/bay-data/headless/reviews/r12/clone",
  "result_commit": "1f202122232425262728292a2b2c2d2e2f303132",
  "head_on_branch": true,
  "dirty_after": false,
  "result_branch": "implement/r12"
}
```

`login` is the folder of the login that has the round's conversation.
Records made before bay kept it leave it out.
The fields from `base_commit` through `clone` are present in implement
records. A detached starting HEAD gives an empty `base_branch`. Bay
adds `result_commit`, `head_on_branch`, `head_after`, `stray_commits`,
`submodule_commits` and `dirty_after` when it reads those values from
the finished clone. `submodule_commits` lists the paths at which the
round's branch records a submodule commit that the starting commit does
not; such commits may exist only in the clone.
`name` is present when the round was given a name, and `continues` holds
the earlier round's number when the round continues one. `item` is the
docket item the bay worked on when the round started, and `lead` the agent
of the bay that directs the round; each is left out when there is none.
`settings` lists the repository settings copied into the clone, as key
and value pairs. `result_branch` names the branch if Bay created it.
`bring_back_error` records why the commits were not brought back, and
`inspect_error` records an error from reading the finished clone; an
inspection error alone does not fail the round. After `bay agent bring-back`, these fields show what it found.

`ls --by-item --json` returns one record for each item and lead:

```json
[
  {
    "item": "example-item",
    "lead": "neon-astra",
    "helpers": [{"agent": "astra", "role": "implement"}],
    "rounds": 3,
    "unfinished": 0,
    "corrections": 1,
    "no_result": 0,
    "seconds": 742,
    "tokens": {"input": 1286199, "cached_input": 1244488, "output": 5136},
    "rounds_without_tokens": 0,
    "prs": ["example/repo#12"]
  }
]
```

`item` and `lead` are empty for rounds that recorded none. `corrections`
counts rounds that continue another. `no_result` counts rounds that did not
end as `done` and implement rounds that made no commit. `seconds` is the time
the helpers ran. `input` includes `cached_input`. `unfinished` rounds are
waiting or running, and `rounds_without_tokens` ended without a count. The
lead's own time and tokens are not counted.

### Global commands

#### `bay ls [--json] [--rows] [-s]`

List bays in the current dock. Human output truncates long bay names and
branches; use `bay show` or `--json` for full values. Use `--json` for
automation.

```
bay ls
bay ls --json
bay ls --json --rows
bay ls -s
```

#### `bay tree [--json] [--rows] [-l] [--dirty]`

Show the full hierarchy: docks, bays, surfaces. Human output truncates
long bay names and branches; use `bay show` or `--json` for full values.

```
bay tree
bay tree --json
bay tree --json --rows
bay tree --dirty
```

#### `bay pwd [--json]`

Show the current bay context.

```
bay pwd
bay pwd --json
```

#### `bay recover`

Reconstruct all docks, bays, and surfaces after a reboot.
Recreates tmux sessions and windows, relaunches agents, starts the
monitor. Idempotent.

Each pane it makes again resumes its own conversation under the login it
ran under, as the newest list of what ran in each pane made before the
tmux server started names it (`bay running show`): `claude --resume
<id>` with `CLAUDE_CONFIG_DIR`, `codex resume <id>` with `CODEX_HOME`,
`agy --conversation <id>`. A conversation that ran in a shell pane is
resumed in that shell pane. An agent pane the list does not name resumes
its latest conversation (resume args, e.g. `--continue`). Outside tmux it also starts docket's view and the desk.

A conversation whose file is gone is not resumed (agent panes start their
latest), and one that worked in another folder is resumed there with a
leading `cd`. Each conversation is resumed in one pane only. A command is
typed only at a shell prompt. Panes waiting for their agent are marked,
so a `bay recover` after one that was stopped starts them.

Agents start in batches of `[recover] batch_size` (default 4), each
after the `[recover] gate` command exits 0, in this order: the docket
area's session, other area sessions, hotlist items, conversations that
were working, other front items, other items, panes of bays with no
item. It then lists the conversations that were working, whose running
turn is lost, and the agents it did not start again, with why.

Scope depends on where it runs: inside a dock's tmux session it
recovers just that dock; outside tmux it recovers every dock. Use
`bay dock recover <name>` to target one dock from anywhere.

Only single-dock recovery reopens the dock's editor. After recovery of every
dock in a new tmux session, an editor not reopened meanwhile has no window and stays in `bay tree`
until that dock is recovered or `bay edit --dock` runs in it.

After tmux has restarted and before recovery has saved, the pane and window
IDs in the record can name panes of other bays. In that time `bay close`
and `bay surface close` are refused for a bay or surface whose panes bay
cannot show to be its own: they exit non-zero with an error that begins
`not closing`, and change neither tmux nor the record. `bay close --all`,
`--done` and `--clean` list such a bay as skipped. `bay surface new --split`
opens a window of its own, and a rename leaves tmux window names alone.
Run `bay recover`, or wait for it to finish, and close again. A bay made
after the restart can be closed as usual. When tmux does not answer the
check, the close is refused in the same way and the error says that tmux
did not answer; try again.

`bay dock close` checks every bay first and is refused, with nothing
changed, when one is refused. `bay dock close --force` kills the dock's
session by name; a bay whose panes bay cannot show to be its own is archived
with `kept: true` and `kept_holds` (what its worktree holds that is nowhere
else), its worktree and branch are kept, and a line on stderr names it, its
worktree path and what it holds.

A close kills the panes before it changes the record, and tmux checks each
pane again as it kills it. When tmux restarts during the close, the kill is
refused and the record keeps the bay or surface. For `bay close` the
worktree has already been removed; the error begins `stopped closing` and
says so. Run `bay close` again once `bay recover` has run: it finds the
worktree removed and closes the bay without `--force`. A kill that tmux does not answer stops the close in the same way,
and the error says that the panes may be closed or open. A close run from inside the pane or window it closes changes the
record first, because the kill ends it; a refused kill then gives a warning
that no tmux pane was closed. Closing the home bay and `bay dock close`
also change the record first.

#### `bay backup [--dry-run]`, `bay backup init`, `bay backup status [--snapshots]`

Copy bay's state to the restic repository that `[backup] repository`
names: bay's config and data folders, docket's state folder, the Claude
and Codex conversations of open bays, the Codex and agy conversations
that the newest list of what runs names, and, for each open bay, its commits
not on its origin's default branch and its changed files (files git
ignores are left out). Docket's and bay's state folders are copied under
their locks first. The monitor runs it every `interval_minutes` (default
60) once a repository is configured, after the `gate` command exits 0
when one is set, and stops it after `timeout_minutes` (default 120; a
copy run by hand has no time limit). It
does not change any checkout, index, stash, branch or object store. A
file that cannot be read is left out with a warning; the copy is still
made. `--dry-run` lists each bay's copied commits and changed files and
the paths a copy would hold, without copying. `init` makes the
repository. `status` prints when copies were last made, the last error
and the last copy's warnings; `--snapshots` also lists the copies in the
repository. A scheduled copy that fails raises a docket alert, cleared by
the next copy made; an alert cleared by hand is raised again at the next
failure. The same alert is raised when the gate has held every copy and
none has been made for three intervals. A repository on this machine's
own disk is lost with the machine. Exits non-zero when no repository is configured or
the copy fails.

#### `bay running save`, `bay running show [--all] [--json]`

The monitor saves a list of what runs in each tmux pane every 5 minutes
in `<data>/running/<time>.json`, keeps the last 12 and the newest one made
before the tmux server started, and the hourly backup copies them. After
the server starts again it saves none until a pane of a bay runs, if the
last list named one. A pane counts as a bay's only while it is in its
dock's session. No list is saved when tmux cannot say when its server
started. `save` saves one now and prints its path. `show` prints the
newest: one row for each pane that runs an agent (`--all`: every pane).
Each agent's conversation is found from its program's own files: Claude's
`<login>/sessions/<pid>.json`, and the conversation file that Codex or
`agy` holds open (for a Codex or agy with none open, the newest conversation for
the pane's folder, changed since the process started; Codex looks under
its `CODEX_HOME`). `--json` prints the list as saved:

```json
{
  "version": 1,
  "made": "2026-12-16T19:30:00Z",
  "host": "mikecf.local",
  "home": "/Users/mike",
  "panes": [
    {
      "session": "loom",
      "window_id": "@45",
      "window_name": "b1072",
      "layout": "c6f2,239x63,0,0,47",
      "pane_id": "%47",
      "folder": "/Users/mike/projects/loom-worktrees/b1072",
      "dock": "loom",
      "bay": "b1072",
      "surface": "agent",
      "item": "people-design",
      "agent": {
        "program": "claude",
        "pid": 24116,
        "login": "/Users/mike/.claude2",
        "conversation": "ed2dc01a-4115-4255-aa6c-c035188de5f9",
        "file": "/Users/mike/.claude2/projects/-Users-mike-projects-loom-worktrees-b1072/ed2dc01a-4115-4255-aa6c-c035188de5f9.jsonl",
        "folder": "/Users/mike/projects/loom-worktrees/b1072",
        "status": "idle",
        "working": false,
        "found": "record"
      }
    }
  ]
}
```

`program` is `claude`, `codex` or `agy`. `found` says how the
conversation was found: `record` (Claude's file), `open-file`,
`newest-in-folder`, or `none` (not known; `conversation` is empty).
`working` is true when Claude's status is `busy`; it is false for Codex
and agy, whose files do not say. `dock`, `bay`, `surface` and `item` are
absent for a pane that is not a bay's. A window linked into several
sessions, such as a bay's window that the docket view shows, is listed
once, under its dock's session; `also_in` names the other sessions.

#### `bay backup restore [--repository R] [--password-command C] [--snapshot ID] [--force]`

Put a copy back on a new machine with the same home folder: restore the
copied folders at their paths, then for each open bay clone the dock's
repository if missing, add the bay's worktree at its commit with its
commits not on the origin's default branch and its changed files, put it back on its branch, and start
its prepare steps. A checkout already present is left as it is. Refuses,
unless `--force`, when bay already has open bays here, or when a file
here that the copy would write over changed after the copy was made (the
error lists them). Holds the backup lock throughout, so no copy is made
while it runs, and does not start the monitor. Exits non-zero when any
bay's checkout could not be made again. Run `bay recover` afterwards to make the tmux windows and
resume the agents.

#### `bay doctor`

Health checks: config validity, dock checkout accessibility, agent availability,
manifest consistency, monitor status, tmux keybindings, bay awareness
in dock checkouts, and (when `[describe]` is enabled) auto-description
summarizer health: it warns after three consecutive summarizer failures,
with the last error. It also warns when bay cannot tell whether a dock's
session is its own, or cannot read tmux's panes, and so leaves the records of
closed panes in place, and when a dock's tmux session is not the one bay
recorded. It says whether the record has moved out of `manifest.json`,
why not if not (such as an older bay program that still runs), why and since
when bays' files have not moved to their items' folders if they have not, and any
file or field of the record that its schema does not name. It lists the
running bay programs that are not this build. If bay
descriptions stop appearing, run this first.

#### `bay prepare [id] [--wait] [--timeout DURATION] [--log] [--follow] [--retry] [--kill]`

Inspect or control a bay's prepare steps: the setup commands, such as
installing dependencies, that bay runs in the background when it creates
a bay. With no flag it prints the steps and their status, or that the bay
has none. Defaults to the current bay.

```
bay prepare                   # steps and their status
bay prepare --wait --timeout 5m   # wait until the steps finish
bay prepare --log             # print today's prepare log for the bay
bay prepare --follow          # follow the log of a running prepare
bay prepare --retry           # retry failed, stale or pending steps
bay prepare --kill            # stop running steps
```

Steps are defined in `[[bay_prepare]]` blocks in `.bay.toml` at the
repository root, which bay reads only when `trust_repo_bay_toml = true`
is set in bay's config, or under `[[repositories.<name>.bay_prepare]]` in bay's
config.

#### `bay monitor start|stop|status`

Manage the background pane monitor. Detects when agents are waiting
for input and highlights those tmux windows. Also handles
activity-gated merge detection.

`bay monitor status` reports whether the running monitor is current
with the installed `bay` binary. Use `--verbose` for version, executable,
heartbeat, and reload-generation details. Use `--json` for structured
output with `running`, `pid`, `freshness`, `reason`, `monitor`, and
`current` fields. `freshness` is one of `not_running`, `current`,
`stale`, `unknown`, or `different_executable`. `monitor.idle` is present
while the monitor runs and checks nothing, and says why: it cannot tell
whose bays the tmux server has.

`bay monitor stop` returns once the monitor has exited, waiting up to 10
seconds. A stopping monitor begins no further bay in a cleanup pass, and
does not wait for the checks of a bay. It waits for a close that has begun
to run to its end, and for the reason a bay is kept to be written. The close
looks at the bay again just before recording its removal, and leaves the
bay in place if a stop was asked for; a removal already recorded is
carried out. If the monitor is still running after
10 seconds, `stop` exits non-zero and `monitor.pid` stays; a second
`bay monitor stop` ends the monitor at once. Only one monitor runs at a
time. A running monitor holds a lock on `monitor.lock` in bay's data
directory, and `status`, `start` and the automatic start before other
commands decide by that lock whether a monitor runs. A monitor that
holds no lock (one from an earlier bay, or on a file system that cannot
lock files) counts as running while `monitor.pid` and
`monitor-status.json` name the same live process and that process
started no later than the status file's `started_at`; without file locks,
one monitor at a time is not assured. `bay monitor start`
prints `Monitor already running (pid N)` and starts nothing when one
runs. `bay monitor stop` with no monitor running exits non-zero with
`the monitor is not running`.

The monitor exits by itself once tmux has reported no server for two
minutes, once none of its docks has had its tmux session for 10 minutes,
or once its data directory was removed or replaced; the next bay command
starts it again.

In a trial or test that runs bay with a private `HOME` or `XDG_DATA_HOME`,
set `BAY_NO_MONITOR_AUTOSTART=1`, or run `bay monitor stop` in it at the end.
Also unset `TMUX`, set a private `TMUX_TMPDIR`, and start the tmux server
with the same `HOME` and `XDG_DATA_HOME`. A monitor refuses to start, and
one that runs exits, on a tmux server that has the bays of another data
directory: the one that `HOME` and `XDG_DATA_HOME` in the environment the
server was started with lead to, or, when `HOME` is not the account's home
directory, the account's own. The monitor of `~/.local/share/bay` in the
account's home directory is never refused. Commands that change tmux, such
as `bay new`, `bay recover` and `bay sf new`, fail on such a server with
the same message; commands that only read still work. With a private
`HOME`, bay also does not change git in the account's own worktrees and
repositories: use a clone in a trial.

A monitor, worker or popup that bay starts gets `--config <absolute path>`
when the command that started it was given `--config`, so it reads the
same config file.

The monitor started in the background never holds the caller's stdout,
so capturing a bay command's output (`x=$(bay ls --json)`) returns when
that command exits. The monitor's error output goes to `monitor.log` in
bay's data directory, next to `monitor.pid`, or is discarded when that
file can't be written.

Waiting detection uses three mechanisms, all feeding into
`--next-waiting` navigation:

- **Bell** — `window_bell_flag` set when an agent sends `\a`. Used by
  Claude Code's `PermissionRequest` hook (installed by `bay setup`).
- **Turn-complete hooks** — `@bay-waiting=1` set on the agent's tmux
  pane when it finishes a turn. `bay setup` installs Claude's `Stop`
  hook in `~/.claude/settings.json`, Antigravity's `Stop` hook in
  `~/.gemini/config/hooks.json`, and Codex's `notify` entry in
  `~/.codex/config.toml`. The mark is removed when the pane comes into a
  window a client shows (it is selected, its window or session becomes
  current while it is the current pane, or the current pane is killed),
  through the `session-window-changed`, `client-session-changed`,
  `after-select-pane` and `after-kill-pane` tmux hooks (also installed
  by `bay setup`); when the docket view shows its window; and when Claude
  receives a prompt, through its `UserPromptSubmit` hook. `last-pane` and
  selecting the pane that is already current remove nothing. A pane without a mark of its own reads its
  window's mark, which the pattern-based monitor sets. A bay waits when
  any of its panes does, and `bay sf go --next-waiting` goes to the pane
  that waits.
- **Pattern-based** (fallback) — the monitor matches the last few
  lines of each agent pane against regexes in
  `~/.config/bay/waiting-patterns.txt`. One regex per line; the monitor
  reloads on every cycle (default 3s), so no restart is needed.

### Dock management

```
bay dock new [name] [--path PATH] [--worktree-dir PATH] [--agent TYPE] [--terminal APP]
bay dock init [name]
bay dock ls [name] [--json] [--rows]
bay dock show <name>
bay dock close <name> [--force]
bay dock recover <name>
bay dock sync [name]
```

`bay dock new` runs `bay dock init` after creating the dock, then opens
a `home` shell at the dock checkout path. Auto-bootstrap through
`bay new` creates only the requested worktree bay. `bay dock init` sets
up bay awareness: it writes a `CLAUDE.md` pointing at `bay agent-guide`
into the dock's worktree directory (Claude Code reads `CLAUDE.md` from
ancestor directories, so every bay picks it up with no files inside the
worktrees), and appends the same pointer to each agent's project file
(e.g., `CLAUDE.local.md`) in the dock checkout — but only when the repo
already gitignores that file. Bay never edits `.gitignore` or leaves
files git would report as dirty, and non-git checkouts are left
untouched. `bay dock sync` copies
`.worktreeinclude` matches from the checkout into existing worktrees.

`.worktreeinclude` uses gitignore syntax. Each pattern is resolved by
git; matching files are copied from the dock checkout into new worktrees.
Bay refuses to sync matches that are tracked in git or not covered by
`.gitignore` (refusals are logged to stderr; valid matches are still
copied) — only files that cannot be checked in are copied.

## Typical workflows

### Spin up a bay for a task

```
bay new auth-fix --dock labs
```

Creates a worktree bay. Opens a shell by default. Use `--agent`
to launch the dock's default agent instead. Without `--dock`, the bay
goes in the dock of the checkout your CWD is in, or else the dock of
the current tmux session.

### Track progress from inside

Branch, PR number, dirty, and merged are all tracked automatically.
Branch comes from the worktree on every display. PR is looked up via
`gh pr view` and cached. Merged is set to true automatically when bay
detects a merge. Just commit, push, and open a PR — bay sees all of
it.

### Open a shell alongside your agent

```
bay shell
```

Opens as a split pane alongside the agent. For a separate tmux window:

```
bay shell --window
```

### Open an editor for the bay

```
bay edit
```

Terminal editors appear as surfaces in `bay surface go`. GUI editors launch
and return — manage them with your OS window manager.

### Check on all active work

```
bay ls
```

Shows each bay in the current dock with its description, branch, dirty
or pending status, surface count and waiting indicator. `bay tree` shows
every dock.

### Message the agent in another bay

Claude sessions under different Claude logins (for example `~/.claude`
and `~/.claude2` via `CLAUDE_CONFIG_DIR`) don't see each other in
`ListAgents`, so don't address another bay by session name. Address it
by bay, and resolve the bay address each time you send. To see who is
there to talk to, run `bay peers`.

To reach the session of a docket area, use `bay docket tell --from agent <area>
"<text>"` and not `SendMessage`. Bay stops such a session when it has nothing to
do. `SendMessage` then reaches nobody and starts nothing; `bay docket tell`
starts it and gives it the text. For another bay:

1. `bay who loom:b100 --json`. If `occupied` is false, nobody is there
   to receive a message. Don't send; tell your user, or try again later.
2. If `transport` is `claude-uds`, call `SendMessage` with `to` set to
   the printed `address` (`uds:/tmp/cc-socks/<pid>.sock`).
3. Sign the message with your own bay address (the `bay_address` from
   `bay who --json` with no argument), e.g. `— from loom:b7:agent`.

A `uds:` address lasts only as long as that session. A reply sent soon
after can go to the message's `from` address. A later reply, or one sent
after either side restarts or changes login, should run `bay who` on the
signed bay address again.

Caveat: Claude Code's `SendMessage` documentation does not describe
`uds:` addressing. It has been tested on Claude Code 2.1.329 and
2.1.355, across both logins. Older sessions may not accept it. `version` in the
`bay who` and `bay peers` output shows what the target runs.

### Wait for something in another bay

Bay does not send events itself. Two Claude Code mechanisms cover
waiting, and both work across logins:

- **Ask the other agent to tell you.** For anything that agent can see
  (a PR merging, tests passing, a stage finished), say in your message
  what to wait for and ask it to `SendMessage` you when it happens. Sign
  the message with your bay address so the agent can find you again with
  `bay who` if your session restarts.
- **Subscribe to the end of its turn.** Pass `notify_when_idle: true` to
  `SendMessage`. You get one `[Cross-session idle notice]`. Use it as a
  backstop, in case the agent stops or exits without messaging you. It
  is one-shot. To keep watching, subscribe again with your next message
  to that agent, not on its own: after an "is idle now" notice the
  session is idle, and a subscription without a message fires at once.

When the notice comes depends on the other session's state:

- Send a message with the subscription. The message starts a turn, and
  the notice says "is idle now" when that turn ends.
- A subscription without a message to a session that is already idle
  (`status` is `idle` in `bay who`) fires at once. It reports the turn
  that ended before you subscribed, so it does not wait for anything.
  Subscribe without a message only to a busy session.
- If the session exits before its turn ends, the notice says "has exited
  ... before going idle". Run `bay who` on the bay address to see whether
  a new session took its place.

Across logins, two things differ from messaging within one login:

- `SendMessage` reports that idle-notice support is "unknown" and that a
  notice may never come, because "no readable session-registry record
  vouches for it": the other session's record is in the other login's
  directory. The notices do arrive.
- An "is idle now" notice has no summary of the turn. Within one login
  it includes one ("Its harness reports: ...").

Don't wait by running `bay who` or `bay peers` in a loop, or by sending
"are you done?" messages. Tested on Claude Code 2.1.355, with the
receiving session on each login in turn.

### Navigate to a waiting agent

Within current bay:

```
bay surface go --next-waiting
```

Across bays in the dock:

```
bay go --next-waiting
```

### Use an existing directory

```
bay new my-foo --dock labs --dir ~/projects/foo
```

External bays let bay manage tmux recovery for directories it
does not own. Closing removes surfaces but leaves the directory
untouched.

### After a PR merges

Merged is set to true automatically when bay detects a merge. Then either
keep the bay or close it.

**Do not** run `git checkout main` / `gh pr merge --delete-branch` in a bay
worktree — the dock root already holds the default branch checked out, so
those fail. To get a clean base, detach instead.

Keep the bay for the next task — reset it to a clean detached base and drop
the merged branch:

```
bay tidy b1
```

Close the bay entirely:

```
bay close b1
```

Or batch-close finished bays (not dirty, not pending):

```
bay close --done
```

### Manage multiple concurrent PRs

```
bay new auth-fix --dock labs
bay new perf-regression --dock labs
bay new update-deps --dock labs
bay ls
```

Each bay gets its own worktree. They share the same dock checkout but
work on independent branches.

### Recover after reboot

```
bay recover
```

Reconstructs all tmux sessions, surfaces, and agent sessions (with
resume args). Prints attach commands.

### Zero-config quickstart

From any git repo directory, with no prior bay configuration:

```
bay new
```

Bay auto-detects the checkout, creates a dock, probes for an agent on
PATH, and opens a bay. No config file needed for basic usage.
