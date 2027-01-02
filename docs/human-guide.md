# Bay -- Human Guide

Bay manages concurrent bays built on git worktrees and tmux. Each
bay gets its own worktree and tmux surfaces -- so you can work on
multiple branches simultaneously without stash juggling or directory
cloning. Bay handles session recovery after reboot, launches editors
and terminal panes, detects PR merges automatically, and optionally
launches AI coding agents.

## Prerequisites

- **tmux** -- bay manages tmux sessions and surfaces. Install with
  `brew install tmux` (macOS) or your system package manager. If you're
  new to tmux, the key concept is: tmux keeps terminal sessions alive
  in the background. You can detach and reattach without losing state.
  Bay leans on this heavily. See the
  [tmux Getting Started guide](https://github.com/tmux/tmux/wiki/Getting-Started).
  For a recommended starter config, see
  [Recommended tmux setup](tmux-setup.md).

- **git** -- for worktree-based bays.

- **An AI coding agent** (optional) --
  [Claude Code](https://docs.anthropic.com/en/docs/agents-and-tools/claude-code/overview),
  [Codex](https://github.com/openai/codex), or any agent that runs in a
  terminal. Agents are opt-in per bay.

- **gh** (optional) -- the [GitHub CLI](https://cli.github.com/).
  Enables automatic PR number detection and merge status monitoring.

## Installation

```
go install github.com/commonfabric/bay/cmd/bay@latest
```

For private repos, configure Go to use SSH:
```
go env -w GOPRIVATE=github.com/commonfabric/bay
git config --global url."git@github.com:".insteadOf "https://github.com/"
```

## Quick start

### Zero-config: just run it

Bay works without a config file. Navigate to any git repo and create a
bay:

```
cd ~/projects/myproject
bay new
```

Bay auto-detects the checkout, creates a dock (tmux session), probes for an
agent on your PATH, and opens a bay. If this is your first time,
it writes a minimal config for next time.

### With setup (recommended)

Run setup once to configure keybindings, completions, and your editor:

```
bay setup
```

This creates your config file, installs tmux keybindings, sets up shell
completions, and configures your default agent and editor. If Claude Code
or Codex is installed, it also installs hooks so tmux highlights the tab
when an agent needs permission or finishes a turn — Option+r then jumps
straight to it.

### Explicit dock

For more control, create a named dock for a checkout:

```
bay dock new dev --path ~/projects/myproject --agent claude
tmux attach -t dev
bay new
```

### Create bays and surfaces

From inside a dock:
```
bay new                  # shell bay (default)
bay new auth-fix         # with a display name
bay new --branch fix-it  # checkout or create a branch
bay new --agent          # agent bay (dock default, no shell)
bay new --agent=codex    # agent bay with specific agent
bay agent                   # launch default agent as a split pane
bay agent claude            # launch a specific agent as a split pane
bay shell                   # open a shell as a split pane
bay edit                    # open the editor
bay home                    # focus/create a shell in the dock checkout
```

### Navigate

```
bay go                   # pick a bay
bay surface go           # pick a surface (agent/shell/editor)
```

Or use keybindings: Option+h/l to cycle windows, Option+g for the
bay picker.

### Check on things

```
bay ls                      # bays in current dock
bay tree                    # full hierarchy with surfaces
bay pwd                     # current bay location
```

### Clean up

```
bay close b1             # by ID; safety checks for uncommitted work
bay close --done         # close bays that are not dirty or pending
bay close --clean        # close all non-dirty bays
```

For a full interactive walkthrough, see the [Tutorial](tutorial.md).

## Concepts

### The hierarchy: Dock > Bay > Surface

Bay organizes your work in three levels:

```
Dock (tmux session)
  Bay (git worktree + metadata)
    Surface (agent pane, shell pane, editor window, command pane)
```

**Surfaces** are the unit of navigation -- anything you can focus and
jump to. You don't think in "tmux windows and panes"; you think "agent",
"editor", "shell". That is what a surface is.

### Docks

A **dock** is a named tmux session that groups related bays. You
might have a `dev` dock for one project and an `ops` dock for another.
Each dock owns one local git checkout and has optional defaults for
agent and terminal.

When a dock is created explicitly, bay opens a `home` shell in the
dock checkout. Auto-bootstrap through `bay new` creates only the
requested worktree bay. If the last non-home surface in a dock closes,
bay creates or focuses a home shell instead of leaving an empty
placeholder.

```
bay dock new dev --path ~/projects/myproject
bay dock new dev --path ~/projects/myproject --agent claude
bay dock new dev --path ~/projects/myproject --terminal ghostty
bay dock ls
bay dock show dev
bay dock close dev
bay dock close dev --force
```

### Bays

A **bay** is a working directory with metadata. Three types:

- **Worktree** -- bay creates a git worktree from the dock's checkout.
  Bay owns the lifecycle: creation, safety checks on close, cleanup.
  This is the default.
- **External** -- bay points at an existing directory you own. Bay
  manages tmux surfaces and recovery, but does not create or delete
  the directory.
- **Home** -- a reserved per-dock pseudo-bay backed by the dock's
  canonical checkout (`dock.path`). Home supports shell, agent,
  command, and editor surfaces and appears in `bay ls`, `bay tree`,
  `bay go`, and cycling while it has surfaces. Empty home stays hidden
  from normal lists and pickers. Bay never deletes the canonical
  checkout.

Each bay has three identity concepts:

- An **ID** like `b1001`, `b1002`, `b1003` — the stable handle. Set at creation,
  never changes. Every command that targets a
  bay takes the ID: `bay close b1001`, `bay show b1001`,
  `bay edit b1001`. A bay made without a docket item has a worktree folder
  of the same name, such as `~/projects/myproject-worktrees/b1001`.
  Older bays may still have legacy `w<N>` IDs and paths;
  those persisted IDs remain valid.
- A **Name** like `auth-fix` — an optional friendly tag. Sticky once
  set. May be empty initially; sync fills it from the branch on first
  detection (`feature/refactor-memory` becomes `refactor-memory`).
  You can rename with `bay rename`. Names are not CLI keys — typing
  one returns `did you mean "b1001"?` with the canonical ID.
- An optional **description** (see below) for richer context.

A bay can also record the docket item it works on, and a **lifecycle
state**: one mark, such as 🦚 for looking after an open PR, that the bay's
session sets to say where the work is (see `bay state`).

Together the ID and Name produce the bay's **canonical label**:
- `home` for the home pseudo-bay,
- `<id>` when the Name is empty (e.g. `b1002`),
- `<id>.<name>` when both are set (e.g. `b1001.auth-fix`).

This single label is what every human surface shows — the bay picker
(M-g), tmux tabs, the status line, `bay ls`/`tree`/`show`, and
`bay pwd`. Unnamed bays render as their ID rather than blank. JSON
output keeps `id` and `name` as separate fields so scripts can use
them independently.

A new bay's ID is a number over all docks, from `b1001` up. It stays with
the bay for life and is not given to another bay after the bay closes. A bay
made before this has an ID below `b1001`, which it keeps until it closes;
such an ID may have had an earlier bay.

A bay made for a docket item, as `bay start` makes one, has a worktree folder
named after the item, such as `~/projects/myproject-worktrees/search`. The
folder keeps its name when the item is renamed. A name is not given out twice
in one worktree directory: the next worktree for `search` gets `search-2`,
also after the first is closed. The name of the repository's own folder, and
those at the top of its tree such as `src`, are not used: an item named `src`
gets `src-2`. The names given out are kept in `worktree-folders`, beside the
manifest. When bay cannot tell whether a name was used, the folder takes the
bay's ID.

The next number is kept in `next-bay-number`, beside the manifest. Restoring
a manifest backup does not change it. Each time bay gives a number out, it
goes above the highest one in the manifest, closed bays and docket's items.
If the file is lost, bay works the number out from those and the worktree
folders that are named by an ID. When one of those cannot be read, `bay new` stops and says which,
and you write a number above every bay's, closed ones included, to the file.
Replace every older `bay` program, and restart `bay monitor`, when you
install this. `bay new` refuses a number that another bay has.

A number can be given twice in four cases:

- The number file is lost or set too low, and so is every other record of a
  closed bay: its archive entry, its folder, and any mention in an item.
- The number file is lost or set too low (a restored copy of the whole data
  folder sets it too low), and the only record of a higher number is free
  text in an item, more than 1,000 above the rest. Text can name a bay that
  never was. A stored reference, such as the bay a question was asked from,
  counts whatever its size. When the data folder is gone and items name
  bays, `bay new` refuses and asks for the number.
- An older `bay` program is still running. It picks its own number for a
  `--dir` bay, and can pick one that another bay has or had.
- The number file is set too low, and the closed bays' file or an item cannot
  be read. `bay new` warns on the terminal and goes on.

Bays can also carry a **description** — commit-message-style
text with two parts:

- **First line**: a short (~40 character, cap 80) label shown in the
  bay picker (`Option+g`), `bay ls` / `bay tree`, and the
  `Option+/` flash.
- **Body** (optional): trailing lines separated from the first line by
  a blank line. Shown only in the `Option+?` popup — useful for longer
  context when you step back into a bay after working elsewhere
  ("paused mid-rebase; rename conflict on helper.ts; tests green except
  auth_test.go").

Set it with `bay describe "Login flow fixes"` (or `bay describe`).
Shells handle newlines in quoted strings, so you can pass a multi-line
body directly; or use `bay describe --edit` to open `$EDITOR`.

You may not have to set one: if you enable auto-descriptions (opt-in;
see Configuration), bay fills in empty descriptions in the background by
summarizing the bay's agent conversation (Claude or Codex). Anything you
set by hand — or that an agent sets via `bay describe` — is owned and
never overwritten; `bay describe --clear` hands a bay back to the
auto-summarizer. `bay setup` offers to turn the feature on.
Descriptions don't affect tmux tab names — tabs stay short and truncate
to fit, while descriptions give you a more human-readable hint when
you're scanning for the right bay.

#### Items and roles

A bay can record the docket item it works on. `bay item docket` sets the
current bay's item, `bay item` prints it, and `bay item --clear` removes
it. A bay with a different item already set needs `--replace`, because a
reused bay becomes a new item. An item name uses lower-case letters,
digits and hyphens. Bay does not check that docket has such an item, so
bay works without docket, but a bay is not given an item that docket has
as closed: reopen it first.

A bay also has an optional role within its item, such as `review` or
`helper`. The bay with the item and no role is the item's primary bay. An
item has at most one primary bay: bay refuses a second bay with the same
item and no role, in any dock. Set a role with `bay role review` (or
`bay new --item docket --role review`) and print it with `bay role`.
`bay role --clear` makes the bay the item's primary bay.

`bay item --all` lists every bay that names an item, one per line
(`dock/bay`, item, role), straight from bay's state without checking each
bay's git state; `--json` prints the same as a list of objects. Docket uses
it, and bay's docket view takes each item's bays from the same state.

The item and role appear in `bay show`, `bay show --json`, `bay ls --json`
and `bay tree --json`. `bay ls --json` and `bay tree --json` leave both
fields out for a bay with no item; `bay show --json` always has `item`,
`role` and `state`, as empty strings when unset. A single
argument that looks like a bay ID (such as `b3`) names the bay to read;
to set an item or role that looks like a bay ID, name the bay too:
`bay item self b3`.

In `bay ls` / `bay tree`, only the first line is shown and its length
adapts to terminal width (floored at 15 characters, capped at 80). Bay
names and branches are also capped in the human table so one long field
doesn't push the whole view sideways. Pipe the output or set
`COLUMNS=200 bay tree` to force a wider description layout; piped output
always uses the full 80-character description cap. Use `bay show`,
`bay ls --json`, or `bay tree --json` for full names and branches.

#### Spinning a topic off

When a conversation wanders onto other work, tell the agent to spin that
topic off. It runs `bay spinoff`, which makes a docket item for the topic
with a brief of the conversation and the exact messages since it began,
logs the move on the original item, and starts an agent on the new item
without leaving the window you are in. With `--wait` the item is saved and
no agent is started.

The new item goes under the original when that is an area and beside it
when that is a goal, unless `--under <item>` or `--top` is given.

#### Creating an item from one line

`bay docket new "<what the work is>"` creates a docket item. The first line
of the text becomes the item's title, the whole text its Purpose, and its
first words its name. The command prints the name.

```
bay docket new "Search the item list"                    # only note it
bay docket new "Search the item list" --start            # and start an agent on it
bay docket new "Search by date too" --idea               # an idea, reviewed on its area's page
bay docket new "Everything about search" --ongoing       # an area, which holds other items
```

The item goes under the nearest area at or above the item that the current
bay works on. When there is none, it goes under the area `inbox`, and a new
area goes to the top of the tree. The command says where. `--under <item>`
names another place, and `--name <name>` another name.

With `--start`, bay makes a bay for the item and starts an agent in it with
the text as its first instruction. The window you are in stays. The worktree
is in the area's usual repository, or else the one that the area's other
bays use, or else the current one; `--repo <name>` names another. A
repository's name is its dock's name. `--agent` and `--account` choose the
agent and its login.

An area can name its usual repository and agent:

```
docket set view --repo bay --agent codex
```

New sessions on the area and on every item beneath it use them, unless an
area nearer to the item names others. `--repo ""` and `--agent ""` remove
them. Every command that starts a session on an item uses the agent, unless
`--agent` names another. `default` names the dock's default agent, both as
`--agent default` and as an area's usual one. A name that bay does not know
is an error that says which area to correct.

#### Starting a session for an item

`bay start <item>` creates a bay for an open item or area that has no
primary bay, and starts an agent that begins from the item's record. The
agent is told to say where the work stands, continue it, and ask you only
for a design decision the record does not settle, a choice that is costly
to reverse or changes something you approved, a trial, or a problem
that blocks it. An agent started on an area is told to follow the role in
`~/.config/agent-instructions/area-session.md`; while that file is missing,
it gets an item's first instruction and `bay start` says so. The
window you are in stays. It also works for an item whose last bay was
closed; the new bay begins at the default branch as last fetched, or with
`--branch <branch>` at a branch the closed bay left. `bay start --show <item>` prints what the
agent would be given: its first instruction and the item's record,
including the Handoff. Without `--dock`, the bay goes in the dock of the
item's last closed bay, or the first dock recommended for the item
(`docket site <item> dock <dock>`, which `bay spinoff --dock` runs for a
new item), or its area's usual repository, or the dock all bays of its area
are in, or else the current dock. The agent is the area's usual one unless
`--agent` names another. `S` in the docket view starts a session too. An agent opened in the bay in any other way is given
no instruction.

With `--role <role>`, `bay start` starts a second session on an item that
already has a primary bay, such as a reviewer. It gets a bay of its own
with that role, at the default branch, in the primary bay's dock unless
`--dock` names another. Its first instruction is `--prompt <text>` or the
contents of `--prompt-file <file>` (`-` for standard input). The default
one tells it to read the item's record, to leave State and Handoff to the
primary session, and to wait for an instruction. A session that must not
read the record needs an instruction that says so. An item can have several
bays with the same role; the command names those there are.
`bay start --show <item> --role <role>` prints the instruction.
An instruction is refused when it is empty, begins with a dash, is one
word, holds a zero byte, or has more than 12,000 bytes once quoted for the
shell, where an apostrophe takes four. Put a long one in a file and write
"Read <file> and follow it".

#### Lifecycle state

A bay's session can record where the bay's work is with one mark, its
lifecycle state. `bay state pr` sets it, `bay state` prints it, and
`bay state --clear` removes it. A state is given by its word or its mark:

| Mark | Word | Meaning |
|------|------|---------|
| 🧱 | `building` | Building |
| 💬 | `answering` | Answering a question |
| 🐤 | `judging` | Waiting for you to judge the result |
| ✋ | `trying` | Waiting for you to try something by hand |
| 📚 | `stacked` | Stacked on unmerged work |
| 🔎 | `review` | Built and waits for its area to review and merge it |
| 🦚 | `pr` | Looking after an open PR |
| 👀 | `ci` | Watching CI |
| 🪻 | `merged` | Merged and doing follow-ups |
| 🚨 | `main` | Fixing a broken main branch |
| 🫖 | `done` | Nothing left to do; the bay can be closed |

When `bay state` runs in a bay's pane, it sets that pane's state. A bay
with several agents therefore has one state per agent pane, and its own
state is worked out from them. The strongest state decides. A state that
waits for you (judging, trying) comes first. Next is a state where an agent
works (building, answering, main), then stacked and review, then the landing states
(pr, ci, merged, done). Of two equally strong, the pane with the lower
surface number decides. `bay state collection-naming/agent` reads or sets
one pane's state. A bay whose panes have no state shows the state set on
the bay itself. Setting or clearing a pane's state removes the bay's own
state.

The state is kept in bay's own record, so it stays when the session ends
and when tmux restarts. A pane's state goes when the pane is closed, and
all of them go when the bay is closed. `bay show` shows the bay's state,
and each pane's own state in that pane's `st` column. `bay show --json`,
`bay ls --json`, `bay tree --json` and `bay item --all --json` carry the
bay's state as `state` (`bay_state` in `--rows` output). The `--json`
output of `bay show`, `bay ls` and `bay tree` carries each pane's state as
`state` on its surface.

### Surfaces

A **surface** is anything you can focus and jump to within a bay.
Surfaces have a type and a backend:

| Type | What it runs |
|------|-------------|
| `agent` | An AI coding agent (Claude Code, Codex, etc.) |
| `shell` | A plain shell in the bay directory |
| `cmd` | A specific command (`npm test`, `cargo watch`, etc.) |
| `editor` | A terminal editor (nvim, vim) in its own tmux pane |

All surfaces live in tmux (panes within windows). GUI editors (Cursor,
VS Code, Zed) are launched via `bay edit` but are not tracked as
surfaces — they manage their own windows.

Each surface has a name, unique within its bay, and a numeric ID. A new
surface's ID has 16 digits: it is made from the time the surface was
created, in milliseconds, and a random number. Surfaces made by an older
bay have small IDs. JSON output gives the ID.

Surfaces within a bay that share a tmux window are in the same
**layout group**. Splitting a pane creates a surface in the same group;
`--window` creates a surface in a new group.

### Headless rounds

A headless round runs outside tmux and continues after the command or
conversation that started it exits. Each round takes a number such as
`r12` that is unique within one Bay state directory, selected by
`XDG_DATA_HOME`. Bay keeps its brief, the program's event stream, error
log, and result in that directory.

Headless rounds run Codex unless another program is named. Name `claude`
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

A review gives Codex read-only access to the bay's worktree.

A waiting or running review blocks removal of its worktree or any
ancestor worktree for bays sharing the same state, including with
`--force`. Batch close skips blocked bays and continues with the
others. Automatic close retries later. Only a running review refuses a
close. Two closes of the same folder wait for each other for up to 30
seconds; after that the later close fails and says another close is in
progress. A close whose bay another close removed while it waited says
so and exits 0.
`bay agent ls --all` shows reviews started from other bays, including
ones registered against the same folder or a folder beneath it.

An implement round starts from the selected bay's committed HEAD.
Codex can edit files and use Git in the round's private clone, including
its `.git` folder. The clone is the only repository Codex can write to.
The system's temporary folders are not writable in the round; Codex gets
a temporary folder of its own beside the clone, as `TMPDIR`.
Local changes in the bay stay in the bay. You can close or tidy a bay
while an implement round runs. When the round ends, Bay brings its
branch back as a new branch such as `implement/r12` if the tip changed,
also when the round failed or was stopped, so that its commits are not
lost. Bay creates the branch only if no branch of that name exists in
any letter case, no
worktree is on an unborn branch of that name, and the repository then
holds all of the branch's history. A round whose commits could not be
brought back ends as `failed`.

In the clone, `origin/*` are the repository's remote-tracking branches
as they were when the round started, as the bay sees them, and
`source/*` are the repository's own local branches. Bay turns off the
sandbox's network access, so the round cannot fetch or push over the
network. Pushing back into the repository
from the clone is refused only by Codex's sandbox. The clone gets the
repository's settings for the commit author, line endings and commit
encoding. It does not get the repository's hooks, commit signing or
filters, and Bay checks out the starting commit with filters turned
off, so files kept in Git LFS appear as pointer files. The record's
note that the bay had uncommitted changes does not count changes inside
submodules.

Once Codex has started, Bay runs no Git command in the clone, so
nothing the round writes into the clone's configuration runs with your
rights. To read the finished round, Bay copies the clone's objects,
refs, reflogs and index as plain files into a repository it creates
beside the clone, `snapshot.git`, and runs Git there with its own
configuration. It brings the branch back from that copy. Bay copies
regular files only, for at most 10 minutes, and at most twice the size
of the repository's object folder: never less than 64 MiB and never
more than 1 GiB. It leaves 10 GiB or 5% of the disk free, whichever is
larger, and refuses a file of a megabyte or more that takes less than
half its size on disk. Rounds that end at the same moment each read the
free space once, so together they can leave less than that free. Before
bringing the branch back, Bay checks the free space on the repository's
disk the same way. When a later copy lacks the round's commit, Bay keeps the earlier
copy.

Bay keeps the clone at `headless/reviews/<round>/clone` beside the
manifest and leaves it there after the round, until you remove it with
`bay agent remove-clone`. Treat the clone as the
round's and inspect it before running Git there. Hooks and configuration
written during the round can run code on later Git commands.

The sandbox covers the commands Codex runs for the round.
Your own Codex configuration, its MCP server commands and its hooks run
outside that sandbox, as they do in any Codex session.

### Dirty and merged flags

Bays have two flags instead of a status enum:

- **dirty** (computed) -- the worktree has uncommitted changes or
  untracked files. Computed from git state on every display.
- **merged** (persisted) -- the bay's branch has been merged
  into the default branch. Set by the background monitor and persisted
  in the manifest.

Bays show `st=pending` when they have an unmerged branch (work is
out for review). `bay close --done` closes bays that are not
dirty and not pending — the truly finished ones. `bay close --clean`
is broader, closing anything not dirty. Use `--dry-run` with either to
preview what would be closed.

### Orphan cleanup

If a bay's last pane disappears — via tmux-native kill
(`Ctrl-B x`, process exit), or via `Option+w`/`bay sf close` (no
`--force`) — bay schedules the bay for auto-close after a
60-second grace window. You can rescue it during that window by
adding a surface back (`bay sf new --bay <id>`); the pending close
cancels. A pane that ends by itself does not schedule the close while bay has
stopped the bay's area session, because that session starts there again; see
`bay docket unattended`. `bay close` closes such a bay. If you don't act, bay runs `bay close` with the normal
safety gates: clean bays whose commits are pushed or already
landed on the default branch get cleaned up; dirty bays or
bays with unlanded commits stay in place, and so do bays with files
that git ignores, such as `.env`, with the exceptions listed under
[Closing a docket item](#closing-a-docket-item). Bay records why, and the
docket view shows it on the item's row, as `(not closed: 3 files)`.

### Closing a docket item

Closing a docket item, with `x` in the docket view or with
`docket close`, also closes the item's bays. Bay's background monitor
does it, at least a minute after the bay was given the item, and at least
a minute after the item was closed, or 10 seconds when you closed it with
`x` in the list, for each bay that:

- has no uncommitted files. Bay compares the files themselves with the
  commit, so a file that `git status` does not list, because of
  `skip-worktree`, `assume-unchanged` or `status.showUntrackedFiles`, counts.
  A file with a conflict counts too, and so does anything in a folder named
  `.git` that is not a repository, which git never lists. Bay ignores git's
  own variables (`GIT_DIR` and the like), so a close that a git hook runs
  looks at the bay it names;
- has its folder. A bay whose folder is missing is kept, since the folder
  may have been moved or be on a disk that is not mounted. The exception is
  a removal that bay began and that was cut off: the bay is closed once git
  has no record of the worktree either. Otherwise only `--force` closes it;
- has every commit on the default branch, by history or as equal
  patches, or in a PR merged into the default branch, by squashing or
  otherwise. HEAD must then be the PR's head or an ancestor of it: a
  commit made after the merge keeps the bay. A PR that GitHub cannot be
  asked about keeps it too, except for an item closed as dropped. The
  `x` key and the item's page count such commits as merged too. For an
  item closed as dropped it is enough that the remote has the commits
  on the bay's branch now, whatever GitHub answers. `bay close` is looser in this one thing: it accepts
  pushed commits always;
- has no commit or local branch that was in it before and whose commits
  are on no remote branch and not on the default branch, as equal patches
  or as one squashed patch. Git's logs of the worktree's HEAD and of its
  branch name those, up to 5, as `2 old commits`. A branch that is checked
  out in any worktree does not count. Commits that an amend, a rebase or a
  reset replaced count, unless a local branch or a tag still has them. The
  log of HEAD must also be there and begin with the worktree's creation.
  Otherwise dropped commits cannot be told, and the bay is kept as
  `no log`;
- has no rebase, merge, cherry-pick, revert or bisect that was begun and
  not ended. Every other way of closing a bay without force refuses or
  asks about one too;
- has nothing running in any pane of its windows but idle shells and
  idle agents. A Claude session is idle when it says so and runs no
  program but a language server: an MCP server that Claude runs as a
  program keeps the bay, shown as `running node`. A Codex session is
  idle when every turn begun in the bay's folder has ended. What cannot
  be told keeps the bay;
- has its windows in tmux, if it has any recorded. A bay whose windows
  tmux does not have, as after a reboot, is kept as `session unknown`
  until `bay recover` brings them back or the bay is closed by hand;
- holds no file that git ignores, such as `.env` or a folder of results,
  apart from what may be deleted with the bay:
  - what the bayignore patterns below match. Folders that are made again
    are matched without any setting: `.venv`, `node_modules`,
    `__pycache__`, `.pytest_cache`, `.mypy_cache` and `.ruff_cache`, at
    any depth. A matched folder still counts when it is a symlink, or git
    tracks a file in it. A matched folder that holds a git repository
    counts unless that repository would lose nothing. It must have no
    other worktree, no rebase or merge begun, and a whole log. Every
    uncommitted file in it must be matched by a pattern that names a
    path inside it from the root, such as `vendor/labs/deno.json`; a
    broader pattern such as `*.json` does not reach them. Every file it
    ignores must be one that the patterns let go, as for the bay's own
    files. And every commit that its log, HEAD, branches, tags, stash or
    other refs hold, apart from its copies of the remote's branches,
    must be on a branch or tag of its remote. bay runs git in it with
    what its configuration could start turned off: filters, hooks, the
    file system monitor, an ssh command, credential helpers, and every
    transport but https and ssh, whatever its configuration allows. A
    nested repository whose remote is on this machine, as a path or a
    `file://` URL, therefore keeps the bay, as `cannot be checked`: that
    remote may be inside the folder that is deleted. A commit counts as
    held only when the remote's branches or tags hold it when it is asked,
    not by the repository's own copy of them; a repository with no remote
    keeps the bay. An annotated tag counts as held only when the remote
    has the same tag object. This check does not see two cases: a
    remote reached by ssh or https on this machine that serves a
    repository inside the bay, and a repository elsewhere that borrows
    objects from one inside the bay through its `objects/info/alternates`. When it counts, the reason
    is named, as in
    `vendor/labs/ (2140): the repository vendor/labs has uncommitted files`;
  - `CLAUDE.local.md` at the root, while it holds only what bay wrote;
  - a file that the `.worktreeinclude` of the dock's checkout matches,
    while it is the same, byte for byte, as the checkout's file is now.
    One that was edited in the bay counts, and so does one whose file in
    the checkout has changed or is gone since.

What else may be deleted is written as patterns in the syntax of
`.gitignore`. A pattern can name a single file (`/bay` at the root), a
folder at any depth (`target/`), a path (`vendor/labs/`) or a glob
(`*.log`), and a line that begins with `!` takes a match back. As in git,
a `!` line cannot take back a file in a folder that an earlier line
matched: `node_modules/` with `!node_modules/keep/` still lets go of all
of `node_modules`. Outside a nested repository, a pattern only ever lets
go of a file that git already ignores. List the patterns
for a dock in bay's config:

```toml
[repositories.loom]
bayignore = [".python-runtime/", "vendor/labs/", "vendor/labs/deno.json"]
```

A repository can list them, one to a line, in a `.bayignore` file at its
root. Unlike `.bay.toml`, the file is used without the trust setting. It
runs nothing, and a nested repository that it names is still checked. The
file is read from the dock's checkout as it is when a bay closes, not from
the bay, so a bay's branch cannot add to it. A bay made from an old commit
without the file is treated by the checkout's file as it is now. What
counts is the file in the checkout, whether committed or not. Anyone who
can change it there, by a commit that reaches the checkout or by editing
it in place, can name an ignored file, such as `.env`, that your bays then
lose when their items close. A pattern that cannot be read keeps the bay,
shown as `check failed`.

A bay that fails is kept with the reason, and is tried again within a
minute, and less often, up to every 15 minutes, while nothing in it
changes. A bay kept only because its session is working, as `session
working` or `Codex working`, or because its window is starting, as `window
starting`, is tried again every few seconds when you closed its item with
`x` in the list, so it goes soon after the turn ends. That ignored files
are gone is noticed at the next try. While a bay is being removed, nothing
can be started in it. The close is never forced. `F` and `D` in the view, or
`docket close --keep-bays`, close the item and keep its bays.

A closed item with a bay left is half-closed. Its row stays in its place
at any level, as `⊡ name  41 commits`: `⊡` (closing) in the mark column,
the name dim as a closed item's, and why a bay is left. A closed item
with nothing left is marked `■` (closed).

An item that closes with decisions you have not dismissed keeps its row
too, as `■ name  12-30 finished +4`, with the number of decisions in the
color of something to read. It is listed at every level and does not
need you: `r` does not stop there. The row goes when each decision is
dismissed or reversed; `D` on the item's page dismisses them together.
Reversing one opens the item again, at the front, with each closed item
above it. An item that closed
before docket marked such items is not listed for them:
`docket questions --closed` names those, and `docket relist <item>` puts
one back.

The reasons for a half-closed item are uncommitted files,
commits not merged, ignored files, old commits, `no log`, `PR open`, `session working`, `kept by you`,
`closing`, `check failed`, and `not cleaned up` for an item closed before
bay closed items' bays. Uncommitted files, ignored files, unmerged commits and old commits need you:
the mark column shows `▶` in place of `⊡` (on an area, `▶` follows its name) and `r` stops there. The item's page
(`bay docket status <item>`) names each uncommitted file, ignored file and
old commit on a line of its own. `docket reopen` stops the cleanup. `x` on such a row closes the
bay as it was shown: a change since then, or a window that is not shown to
be the bay's, stops it.

The bays of an item that `docket close` marked are left to this. When
their last window goes away they are not closed a minute later, as other
bays are. While docket cannot be read, no bay that names an item is.

Closing can lose work unseen in four cases:

- A file written, or an item reopened, between the last check and the
  removal. As it removes the worktree, git refuses when it shows a new or
  changed file, but not for a file that it ignores or hides, and not when
  you agreed to lose files.
- An item was closed, its docket store was backed up, and it was reopened.
  Restoring that backup makes the item closed again, and its bay goes if it
  passes the checks above.
- You agreed to lose an ignored file over 64 MB, and before the removal it
  changed without changing its size or modification time.
- Someone deletes a branch on the remote in the moment between bay's last
  question to the remote and what bay does on its answer: deleting the local
  branch whose commits that remote branch held, or removing a worktree whose
  HEAD is detached at a commit that only that remote branch held. bay asks the
  remote again immediately before each, so the moment is short.

Nothing is closed this way when bay or docket uses other data than the
default (`HOME`, `XDG_DATA_HOME`, `DOCKET_STATE`), or when the monitor does not
run.

`bay sf close --force` and direct `bay close` are unaffected —
those are explicit user actions and close immediately.

### Last-surface close confirmation

Closing the only surface in a bay from a non-interactive
invocation, such as the `Option+w` keybinding, requires a second close
attempt to keep a stray keypress from tearing down the visible pane.
The first attempt flashes a status-line message ("press again to close
last surface in …") and leaves the surface intact; the message stays
on screen for as long as the second tap is accepted, 4 seconds, so when it
disappears the confirmation window has expired. A second `Option+w`
while the message is still up proceeds normally. Interactive
command-line invocations close the last surface on the first command.

Closes that aren't the last surface in a bay are unaffected, and
`--force` skips the double-tap entirely.

### Undo-close

`Option+z` (or `bay sf restore`) restores the most recently closed
surface or bay in the current dock. Bay keeps a per-dock LRU queue of the
last 10 bay-initiated closes or sync-discovered pane exits, retained
for 1 hour. `bay sf close`, `Option+w`, last-surface closes, and
closed tmux panes discovered by sync all push an entry; `bay sf
restore --list` shows the queue without restoring. Restore/list run a
sync first, so an agent pane exited with `Ctrl-D` can be undone
immediately from another pane; if a known undo entry is already queued,
it stays ahead of newly discovered exits.

Restore recreates the surface in its parent bay. If the
bay has since been closed (e.g. the 60s orphan-cleanup grace
window elapsed), the entry is silently discarded, and the same press
restores the entry before it.

A closed bay opens again with its ID, its folder, its name, its docket item
and its panes. Its agents resume their conversations. An agent starts a new
conversation when its own now runs in another pane, went on under another
login, or has no file any more, or when bay cannot read what runs now; a
message then says so. An agent whose conversation bay did not record also
starts a new one. Its worktree is at the
commit it was at, with the changed and new files that were saved when it
closed; none of them is staged, except a file that git ignores. Files that git ignored are not there, except
those that bay copies into every new worktree. The worktree is on its branch
again, unless the branch has moved or another worktree has it; a message then
says so. The queue names a closed bay for 1 hour. For the 30 days that its
files are saved, `bay restore --bay <id>` opens it. A bay on a docket item
that is closed, or that has another primary bay now, is not opened; `bay
restore --bay` says why. `Option+z` passes over such a bay and opens what
closed before it. A message for 5 seconds then says which bays it passed over
and why. When nothing else can be restored, or the restore fails, the message
says that. The queue does not get a bay that closed because its docket item
did, or one whose folder `--force` could not remove. Bay IDs are used again: `--bay` opens the bay
that closed last of those that had the ID.

Restored agent surfaces relaunch with the agent's configured
`resume_args` so the prior conversation continues rather than
starting fresh — see [Session resumption](#session-resumption).

### Identifiers and references

Bays are referenced by **ID** in commands. Bare form is `b1`;
fully qualified is `dev:b1`. The keyword `self` resolves to the
bay at your current tmux pane and working directory.

A bare ID resolves to the current dock first; if absent there, falls
through to a cross-dock search (which errors on ambiguity). Pass
`--dock <name>` to target a different dock without changing context.

A bay that records a docket item (`bay item`) can also be named by its
**item address**:

| Address | Names |
|---------|-------|
| `collection-naming` | the item's primary bay (the one with no role) |
| `collection-naming:review` | the item's bay with the role `review` |
| `collection-naming/agent` | the surface `agent` in the item's primary bay |
| `collection-naming:review/agent` | the surface `agent` in its `review` bay |

A command that takes a bay accepts the first two forms, and one that
takes a surface accepts the last two; `--bay` accepts the first two as
well. An address with a `/` is always an item address. Without one, an
argument is read as an ID or `dock:id` first, and as an item address only
when it names no bay that way. With `--dock`, the argument is always an
ID. When an item has two bays with the same role, bay lists them and asks
for `dock:id`. Nothing is stored for an item address: it is looked up in
the bays' item links each time.

Commands that remove something are stricter with item addresses:
`bay close`, `bay sf close`, `bay tidy` and `bay clean-review`.

- With `--force`, they refuse an item address. Name the bay as `dock:id`,
  or the surface as `dock:id:surface`.
- Without `--force`, they first print on stderr which bay or surface the
  address resolved to, such as `collection-naming is bay labs:b1002`.
- They refuse an argument that names a bay by its ID and is also an item
  address, since the two may be different bays. Give `--dock` with the ID.

Bay **Names** must match `[a-zA-Z0-9_-]+`, cannot match the
reserved generated ID patterns `^b[1-9]\d*$` or legacy
`^w[1-9]\d*$`, and cannot equal the reserved `home` handle — those
namespaces are bay's. If you type a Name where bay expects an ID, the
error names the ID for you: `bay "auth-fix" not found; did you mean
"b1"?`.

## Configuration

Bay's config lives at `~/.config/bay/config.toml`. It holds user
preferences and optional overrides — not instance state. Docks and bays
are tracked in bay's record (`~/.local/share/bay/record/`); see
[Bay's record](#bays-record).

### Zero-config behavior

No config file is needed. `bay new` auto-bootstraps: it detects the
CWD git checkout, creates a dock, probes for agents and editors on PATH,
and starts working. A config file is only needed to set preferences.

### Defaults

```toml
default_agent = "claude"
default_editor = "cursor"
```

Set via `bay setup` or `bay config editor <name>`. Built-in agents
(claude, codex, antigravity) and editors (cursor, code, zed, nvim, vim)
don't need config — bay knows their commands, resume args, and GUI
detection. Run `bay help config` for the full schema.

### Custom agents (optional)

Add agents beyond the built-in three, or add default args to a built-in:

```toml
[agents.claude]
args = ["--dangerously-skip-permissions"]      # default args for claude

[agents.my-agent]
command = "my-agent-cli"
args = ["--flag"]                              # args on every invocation
launch_args = ["--profile", "work"]            # args on fresh launch only
resume_args = "--resume"
project_file = ".my-agent.md"
env = { MY_AGENT_HOME = "~/.my-agent" }        # environment for the agent process
```

`args` apply to every invocation, including resume (recover,
undo-close restore). `launch_args` apply only to fresh launches —
that's where session-start flags like `--model` belong. Claude Code
restores a resumed session's own model, so a `--model` replayed on
resume would override any model you switched to inside the session.

`env` sets environment variables for the agent process. It applies to
every invocation, including resume — like `args`, and for a stronger
reason: environment usually carries *identity* rather than preference.
The motivating case is `CLAUDE_CONFIG_DIR`, which selects which Claude
account the agent authenticates as:

```toml
[agents.work]
extends = "claude"
env = { CLAUDE_CONFIG_DIR = "~/.claude-work" }
```

`bay new --agent work` then launches Claude against that account's
credentials. Values beginning with `~/` are expanded. An agent that
resumed without its `env` would silently reattach to your default
account, so bay replays it on every launch path.

### Logins (accounts)

An account is one login of an agent program: the folder the program
keeps that login's credentials and settings in. Name each login you use
in an `[accounts]` table, and give `--account` to start an agent under
it:

```toml
[accounts.second]
program = "claude"          # claude or codex
config_dir = "~/.claude2"   # the login's folder: absolute, or starting with ~/
```

```
bay agent claude --account second            # a pane in this bay
bay sf new agent claude review --account second
bay new --agent=claude --account second      # a new bay's first agent
bay start <item> --account second            # also bay spinoff
```

The account belongs to the pane, so two agents in one bay can run under
two logins. Bay sets `CLAUDE_CONFIG_DIR` (Claude) or `CODEX_HOME`
(Codex) to the account's folder when it starts the agent, and records the
account on the pane. Every later start of that pane uses it: recovery
after a tmux restart, and `bay sf restore` after a close. When the
account's folder is the program's own default (`~/.claude`, `~/.codex`),
bay starts the agent with the variable removed, because Claude started
with `CLAUDE_CONFIG_DIR=~/.claude` does not find the login kept there.
`--account default` names that login of Claude or Codex without an entry in
`[accounts]`; an account of yours with the name `default` takes its place.
With no `--account`, bay chooses the login when the agent's program has
two or more logins: the configured accounts for that program, and its
default login (`~/.claude` or `~/.codex`) when no account names it. Of
the logins under 90% of their weekly quota used, bay chooses the one
whose weekly quota resets soonest, so quota that is about to reset is
used first. When every login is at 90% or more, it chooses the one least
used. When no `--agent` is given either and every login of the default
agent's program is at 90% or more, bay falls back to the first agent in
`fallback_agents` (configured at the top level or per dock, such as
`fallback_agents = ["codex", "antigravity"]`; off when unset) whose
program has a login under 90% used. Bay prints the agent and login it
chose and records them on the pane. A pane restored after a close keeps the agent
and login it had. With one login and no fallback, or with no usage
reading for any login of the primary program, the agent keeps whatever
the tmux server's environment has: normally no such variable, and so the
program's default login.

Bay reads weekly usage across Claude, Codex, and Antigravity:

- **Claude:** add bay's status line command to Claude's shared settings
  file:

```json
"statusLine": {"type": "command", "command": "bay quota statusline"}
```

  It saves the usage reported on every turn of every session to
  `~/.local/share/bay/quota.json`, and prints nothing. When a Claude
  login's reading is missing or more than an hour old, bay asks the
  login with a one-message request (`claude -p`, about $0.005 of its
  quota, a few seconds) before it chooses.
- **Codex:** bay reads the newest rollout log under
  `<codex_home>/sessions` at no cost. It uses the limit that all of the
  login's work counts against, not the separate limit of one model. A
  login whose workspace has no credits left, or is at its usage limit,
  counts as 100% used for a day after Codex wrote so, and `bay quota` says
  why and until when. After that day its use is not known. Bay then starts
  an agent there only when no login is known to be under 90%, and the agent
  gives a new reading. `bay quota plan` and `bay sf move` do not choose it.
- **Antigravity:** bay runs `agy usage --json` at no token cost.

For Codex and Antigravity, a 5-hour window that is full counts while the
week is not. Once it has reset, the weekly figures apply again.

`bay quota` shows the stored readings across all programs and the agent
and login bay would choose next; `bay quota --refresh` updates stale or
missing readings. `bay quota plan` inspects running panes on logins at
or above 90% used (or stopped at a limit notice), orders migrations for
on-screen and front items by priority group (`core`, `tooling`, `other`
from load-gate's `shares.json`), marks non-front sessions to pause until
reset, and groups consolidated summaries by parent area, the area with the
most urgent action first (`--notify` delivers one notice per owning area
session). A pane goes to another login of its program, then to the
`fallback_agents` of its own dock. The plan sends a login one pane for
each 10% of its quota left below 90%, rounded up: 5 panes at 40% used, and
1 at 85%. The panes get the room in priority order, and a pane for which no
login has room waits. The panes that a login already has are not counted.
The plan sends nothing to a login that a pane shows to be at a usage limit,
as `bay sf carry-on` does, whatever its reading says. A Codex pane counts as
stopped at its limit only when its own session file says so: until the
limit resets, or for a day when the file gives no reset. Each command names
the login that the plan chose, with `--account`.

`bay sf move [surface] [--agent <agent>] [--account <account>] [--fresh] [--force]`
moves the work of an agent pane to another login or agent program,
seeded from the item record, git state, a mechanical extract of the
prior conversation (up to 40,000 characters), and the original
transcript path. Bay starts the replacement agent in a new pane beside
the old one, confirms it runs, and then closes the earlier pane when
Claude runs in it; if the new agent fails to start, the earlier pane stays as it was. Without
`--agent` or `--account`, it prefers another login of the same program
under 90% before falling back to `fallback_agents`. The work never moves
to the login that the pane already runs under: bay refuses an `--account`
that names it, and `--agent` with the pane's own program needs another
login under 90%.

The handoff has an extract, and the path of the transcript, only of the
conversation that bay knows ran in the pane. When bay does not know it, as
when it found only the newest conversation in the folder, or cannot read
it, the handoff has no extract and says why. Bay does not read the
conversations of Antigravity.

The earlier pane is named `<name>-moving` until it closes. Bay closes
only the pane of a Claude. It cannot tell whether Codex, Antigravity or
another program is idle, so their pane always stays open after a move:
the command and `bay show` say so, and you close it.

Just before bay closes the pane of a Claude, it checks again that the
pane runs the same session in the same conversation, that the session is
idle or stopped at a usage limit, and that the conversation has not
changed since the handoff. When one of these is not so, or bay could not
read the conversation, both panes stay open: the new agent keeps the
work, the command says that both sessions may run, and `bay show` says
why. Bay does not close that pane later; close the one you do not want.
When you close the new one, the earlier pane gets its name back.
`--force` moves a session that is in the middle of a turn. Bay's monitor
then closes the pane of a Claude when that turn ends, and not while it
waits for an answer, such as to a permission question.

When the command stops part way, or cannot read whether the new agent
started, bay's monitor ends the move of a Claude: it closes the earlier
pane by the same checks once the new agent runs. When no agent runs in
the new pane, both panes stay open, and `bay show` says so. Until the
move ends, neither the automatic carry-on nor `bay recover` starts the
moved work again in the earlier pane.

Claude keeps memories in the login's folder, so sessions under two
logins would each see only their own. When bay starts a Claude agent
under a login other than `~/.claude`, it starts it with Claude's
`autoMemoryDirectory` setting naming the memory folder that `~/.claude`
keeps for the project, so every login shares one set of memories. The
memories the login already kept for the project are first moved into
that folder; a file that `~/.claude` also has, with other contents, is
kept with the login's folder name added to its file name, and the
login's `MEMORY.md` lines are added to the shared one.

Bay refuses, before it makes anything, an account that is not
configured, one for another program than the agent runs, and one whose
folder is not an absolute path or does not exist. `bay sf list` shows a pane's account as `ac=`, and
its JSON as `account`. The login an agent actually runs under, as the
list of what runs in each pane names it, is the pane's `running.login`
in `bay show --json`.

#### Carrying a conversation on under another login

When a Claude session stops because its login hit a usage limit (the
docket list says it is out of quota), `bay sf carry-on` lets the
conversation go on under another login, in a new pane of the same bay.
`C` in the docket list does the same for the row under the cursor:

```
bay sf carry-on                         # the current pane
bay sf carry-on b12:agent               # the pane agent of bay b12
bay sf carry-on agent --account second  # name the login
```

Bay copies the conversation's file and the folder of the same name
beside it into the other login's folder, and opens a pane beside the
stopped one in which Claude resumes the copy. Claude asks there before
it goes on with a conversation that another account started: choose
"Copy to ... and continue", then "Continue". Under a login that has not
been told to trust the bay's folder, Claude asks that first; trusting a
parent folder such as `~/projects` once under that login covers every
bay beneath it. Bay answers none of these questions.

The new pane takes over the stopped pane's name and lifecycle state, so
messages to the bay and `bay who` reach the session that works.

The stopped pane stays open, named `<name>-stopped`, until Claude has
answered in the new one. Then bay's monitor closes it, because Claude
goes on by itself when the limit resets, and two sessions would do the
same work. The docket list does not count it meanwhile. When the new pane
closes before Claude has answered there, such as when you decline to go
on, the stopped pane gets its name and lifecycle state back. When Claude
does not start in the new pane at all, the command says so, and the
stopped pane is as it was.

The stopped conversation is unchanged, and `bay show` gives the command
that resumes it, for as long as the bay exists. To go back to it, open a
shell pane in the bay (`bay shell`), run that command there, and then
close the new pane. Open the shell first: a bay whose last pane closes is
closed too. Background tasks of the stopped session do not come along;
the new one is told so.

Bay reads the stopped conversation, its login and its process from the
list of what runs in each pane (see
[What runs in each pane](#what-runs-in-each-pane)), which it makes as the
command runs. It saves a new list after the hand-over, when the panes
have their new names. When it cannot make a list, it carries nothing on.
The monitor closes the stopped pane only while the pane is the bay's, the
Claude process in it is the one the list named, and the conversation's
file is what was copied. Otherwise the pane stays open,
the docket list counts it again, and `bay show` says why. That happens
when the limit resets, and the stopped session goes on, before you have
answered Claude's question in the new pane.

Without `--account`, bay chooses among the other Claude logins as it does
for a new agent, and leaves out a login that a pane of any bay shows to
be at a usage limit. A session that was carried on counts after its pane,
or its bay, is closed too: its login stays left out until its limit
resets. When the best login left has used 90% of its quota or more, bay
refuses; `--account` uses it all the same. Bay
refuses a conversation that is not stopped at a usage limit still in
force: only Claude's notice that the login hit its limit counts.
`--force` carries it on all the same, and the earlier pane is closed
whatever its session is doing. A copy of the conversation that the other
login already has is kept, renamed `<name>.replaced-<time>`. When that
copy has turns the stopped conversation lacks, because it went on under
that login, bay refuses and copies nothing; resume that copy there, or
move it aside to copy the stopped conversation over it.

Bay also does this by itself. The monitor looks for stopped sessions about
once a minute, in every open bay, and carries each one on as above; it
can take 5 minutes to notice one that started only just before. The
new pane opens beside the stopped one and leaves the pane you type in
active. The docket list marks the bay as waiting for you until you have
answered Claude's question, and bay writes a line to the History of the
docket item that the bay works on. When you decline, or Claude does not
start, bay does not carry that session on by itself again until it hits
another limit; `C` and the command still do.

At most 4 sessions that bay carried on wait for your answer at a time; the
next one goes on when you have answered. Sessions of `front` docket items
go before others. Before each one, bay runs the `gate` command of the
`[recover]` section, when it is set, and waits up to 5 minutes for it.
Bay uses only a login with a quota reading less than an hour old that is
less than 90% used. When none has one, or the gate holds, it tries again
10 minutes later. `monitor.log` in bay's data folder says when 4 sessions
wait and others are held back by that, and names them, and when a docket
item cannot be read; the sessions of that item are then left alone.
`logs/carry-on.log` there says why a session could not be carried on.

Bay leaves these alone: a session that stopped more than 24 hours ago, or
that still works in the background; a bay that is closing or whose state
is `done`; and a docket item that is closed, held, paused, shelved or an
idea. To turn it off:

```toml
[carry_on]
automatic = false   # default: true
```

Each list element is one argument. Bay shell-quotes elements
containing spaces or other special characters, so a multi-word value
(e.g. an initial prompt) reaches the agent as a single argument;
leading-tilde paths still expand.

### Reports of unattended items

While the monitor runs, it reports the docket items in front that nobody has
moved for four hours, and starts the session of the area above them when none
runs; see `bay docket unattended` in the command reference. To turn it off:

```toml
[docket]
attend = false   # default: true
```

### Sessions of areas that have nothing to do

The monitor stops the session of an area 30 minutes after its last turn when
it has nothing to do, and a message or a report to the area starts it again;
see `bay docket unattended` in the command reference. To turn it off:

```toml
[docket]
stop_leads = false   # default: true
```

### Model profiles

A profile is an agent that `extends` a base agent — the same client
pinned to a model, with its own name. Four come built in, no config
needed: **`fable`**, **`opus`**, **`sonnet`**, and **`haiku`**, each
launching `claude --model <name>` (`opus` pins `opus[1m]`, the
1M-context variant). So `bay agent opus --pane` or
`bay new --agent=fable` work out of the box, and `Option+o f` /
`Option+o o` launch fable / opus in the current bay.

Profiles work everywhere an agent name does: `bay new --agent=fable`,
`bay agent fable --pane`, dock defaults (`[repositories.dev] agent =
"fable"`), `default_agent`, and your own tmux keybindings (pin custom
bindings with `# bay-keep:` so `bay setup` preserves them). The
palette's agent picker labels profiles with their base client —
`fable (claude)` — to keep them visually distinct from the clients
themselves.

Add your own the same way the built-ins are defined:

```toml
[agents.fable-fast]
extends = "claude"
launch_args = ["--model", "fable", "--fast"]
```

A profile inherits the base's command, args, `resume_args`,
`project_file`, and `env`; its `args`/`launch_args` are appended to the
base's, its `env` is merged key by key over the base's (so a profile
that pins a model keeps the base's account), and other fields it sets
override. Only one level — a profile can't
extend another profile (including the built-in ones; extend `claude`
directly instead).

Built-in profiles are yours to adjust: a same-named config entry that
sets only args/launch_args/resume_args/project_file/env tweaks the
profile (fields you set win, the rest keep the profile's defaults);
one that sets `command` or `extends` replaces it entirely; and
`disabled = true` removes it:

```toml
[agents.opus]
launch_args = ["--model", "opus"]       # plain opus instead of the 1M default

[agents.haiku]
disabled = true                         # drop the built-in haiku profile
```

The base stays unpinned: a plain `bay agent claude` still starts on
whatever model Claude Code would pick itself, and resumed sessions
always continue on the model they were last using (launch args are
never replayed on resume).

### Letters for agents

`key` gives an agent the letter that chooses it after `Option+o` in the
docket view:

```toml
[agents.neon-astra]
extends = "antigravity"
key = "n"
```

A key is one small letter. Without a `key`, `claude` has `c`, `codex` `x`,
`antigravity` `g`, `fable` `f` and `opus` `o`. Another `key` changes the
letter, and `key = ""` removes it. In a dock's own tmux session, `Option+o`
does not read `key`: its letters are always these five. An agent with no
letter is behind `/` in the popup.

Two agents with one letter are a mistake: neither gets it, and the popup and
`bay doctor` say so. Bay reads the config when the key is pressed, so a
change works at once.

### Combinations of models

One model can direct another. A combination is an agent with `helpers`:
the agents that it gives headless rounds to, for each of the roles
`implement` and `review`.

```toml
[agents.astra]
extends = "codex"
launch_args = ["-m", "gpt-6.3-astra"]

[agents.neon-astra]
extends = "antigravity"
launch_args = ["--model", "gemini-4-neon-high"]
helpers = { implement = ["astra"] }
fallback_agents = ["opus"]
```

`bay start <item> --agent neon-astra` then opens Neon on the item. Its
first instruction also says who its helpers are, how to give them work,
to make only small edits itself, and to remove each round's clone and
`implement/` branch once the work is merged. When Neon starts a round and names no
agent, bay uses the helper for the role. The same holds for a round started
from a shell in Neon's bay. A round that names the bay with `--bay` from a
pane outside it goes to Codex, as without a combination.
Name the agent when you give a round `--model`.

`bay start --show <item> --agent neon-astra` prints the instruction; without
`--agent` it prints that of the dock's agent. An agent opened with no first
instruction, as `bay agent neon-astra` does, has the helpers but is not
told of them.

The lead's own program can stop it with a question. Antigravity asks
whether you trust a new worktree's folder, and asks permission before it
runs `bay agent --headless`. Answer in the lead's pane. Its second question
offers to allow commands that start with `bay`, for the conversation or
always.

You choose what happens when a model's quota runs out, for each model:

- `helpers` lists agents in order of preference. Bay takes the first whose
  login is under 90% used, or whose use is not known. When all are over
  90%, it takes the first that is not used up. When all are used up, the
  round is refused with the reset time, and the lead is told to wait.
- `fallback_agents` on an agent lists what takes the place of that agent
  itself, when every login of its program is at 90% or more. It applies
  also when you name the agent with `--agent`. The fallback replaces only
  the lead's model: it directs the lead's helpers, and has the lead's
  fallbacks. `bay sf move` keeps the helpers too, except when you name an
  agent that has helpers of its own and is not one of the fallbacks. A
  helper's own `fallback_agents` are tried right after that helper, without
  those that cannot do the role in a round. An agent with `helpers` and no
  `fallback_agents` of its own is never replaced: the dock's and the
  top-level lists do not apply.

Only Codex can implement in a round; Codex and Claude can review. Quota is
counted for each login, so another model of the same program is no way
around a used-up one.

For a round, a profile sets only the model (`-m`, `--model`) and the
reasoning effort (`-c model_reasoning_effort=...` for Codex, `--effort` for
Claude). Bay refuses a round for a profile with other arguments, a
`command` or an `env`, because a round's permissions are bay's to set.

### Per-repository overrides (optional)

`[repositories.<name>]` holds the settings of one repository, by its dock's
name. The table was called `docks` before. `[docks.<name>]` is still read, and
bay keeps each entry in the table where you wrote it. When a name is in both,
bay uses the one in `repositories`, and `bay doctor` says so.

A bay from before this table does not know it, and removes every
`[repositories.<name>]` when it saves the config. Keep to `[docks.<name>]`
until every bay that uses the config is updated.

Override the default agent or agent args for a specific dock:

```toml
[repositories.dev]
agent = "codex"                                # override default agent
terminal = "ghostty"                           # host terminal app

[repositories.dev.agent_args]
codex = ["--full-auto"]                        # per-dock agent args override

[repositories.dev.launch_agent_args]
codex = ["--model", "o3"]                      # per-dock launch-only args
```

`bayignore = [...]` under `[repositories.<name>]` lists patterns of git-ignored
files that may be deleted with a bay when its item closes; see
[Closing a docket item](#closing-a-docket-item).

### Auto-descriptions (optional)

Bay can fill in empty bay descriptions automatically, summarizing the
bay's agent conversation (Claude and Codex transcripts) on a slow
background cadence run by the monitor. It never overwrites a description
you (or an agent) set by hand.

A generated description is a status card for picking the work back up:
the first line is the purpose of the whole effort, and the body (shown
in the `M-?` popup) gives the current stage and the next step or
blocker. It draws on your prompts, the agent's latest reply, the
session summary written on `/compact`, and the branch's git state.

It's **off by default** — it spends model calls and assumes a summarizer
CLI you have — so it's opt-in. `bay setup` offers to turn it on; or set
it directly:

```toml
[describe]
enabled = true
# Summarizer argv. The full prompt is appended as the final argument.
# If an element is "{out}", bay substitutes a temp file and reads the
# answer from it (codex prints status chatter to stdout); otherwise it
# reads stdout. Set the model by editing the command — any CLI works.
command = ["codex", "exec", "--sandbox", "read-only", "--skip-git-repo-check",
           "--ephemeral", "-c", "model_reasoning_effort=low",
           "-m", "gpt-6-luna", "-o", "{out}"]
```

A plain stdout filter needs no `{out}`, e.g.
`command = ["llm", "-m", "gpt-4o-mini"]`. Leaving `command` unset uses
the codex default above. The summarizer runs as a detached background
process and never blocks `bay` commands. See
`docs/design/auto-descriptions.md` for the design.

If the summarizer keeps failing (the configured model is retired, the CLI
isn't installed, its login expired), descriptions stop updating without any
other sign. `bay doctor` reports this: it warns once three summarizer runs
in a row have failed with no success in between, and shows the last error
and when the failures began. Failed runs are also logged to
`~/.local/share/bay/logs/describe.log`.

### Backup to another machine (optional)

Bay can copy its state every hour to an encrypted
[restic](https://restic.net/) repository, so that a lost machine can be
replaced. The copy holds:

- bay's config and data folders, including its record of docks and bays;
- docket's state folder;
- the Claude and Codex conversations of open bays, so their agents can
  resume;
- the lists of what runs in each pane (see "What runs in each pane"
  below), and the Codex and Antigravity conversations that the newest
  list names;
- for each open bay, the work that its origin's default branch does not
  hold: its other commits and the changes to its files. Files that git
  ignores are left out. A commit pushed to a branch is still copied,
  since the branch can be deleted on the remote once it is merged.

Install restic (`brew install restic`), then name the repository and the
command that prints its password:

```toml
[backup]
repository = "gs:my-bucket:/bay"     # any restic repository: a cloud bucket, a disk, sftp
password_command = "security find-generic-password -s bay-backup -w"
interval_minutes = 60                # default: 60
paths = ["~/notes"]                  # further files and folders to copy (optional)
timeout_minutes = 120                # default: 120
gate = ["load-gate", "--check", "--label", "bay backup"]  # optional, see below

[backup.env]                         # added to restic's environment (optional)
GOOGLE_PROJECT_ID = "my-project"
```

A repository on this machine's own disk guards against state that is
deleted or damaged, but it is lost with the machine. To recover on
another machine, the repository must be somewhere else: a cloud bucket,
another machine, or a disk kept apart from this one.

Then run `bay backup init` once to make the repository. The monitor makes
a copy every `interval_minutes`, at low CPU priority; restic, which reads
and writes most of the data, also runs at low disk priority on macOS.
When `gate` is set, the monitor runs that command first and makes the
copy only when it exits 0; otherwise it tries again at its next round,
about five minutes later. A scheduled copy that takes longer than
`timeout_minutes` is stopped; a copy run by hand has no time limit. Keep
the password somewhere other than this machine as well, such as a
password manager: without it the copy cannot be read.

When a scheduled copy fails, bay raises a docket alert, and clears it
when a copy is next made. An alert cleared by hand is raised again at
the next failure. Bay raises the same alert when the gate command has
held every copy and none has been made for three intervals. `bay doctor`
warns when the last copy failed, had warnings, or is more than three
intervals old, and says when the gate command has been holding copies. A file that cannot be
read, or that is removed while the copy is made, is left out with a
warning, and the copy is still made. `bay backup status` lists the
warnings.

Bay's and docket's state folders are copied under their locks into a
folder in bay's data folder, so that no change that spans several files
is copied half made. That folder is removed once the copy is made.

Making each bay's record does not change its checkout, index, stash,
branches or object store. Bay copies the index to a temporary file,
writes a commit of the bay's files from that copy into a temporary
object folder, and copies from there the objects that the default branch
of the dock's origin does not reach.

On a new machine with the same user name and home folder, install bay,
git, restic and the agents, log in to GitHub and the agents, then:

```
bay backup restore --repository gs:my-bucket:/bay --password-command "..."
bay recover
```

Name the repository with the flags, as above, rather than writing bay's
config first. No copy is made while the restore runs, and `bay backup
restore` does not start the monitor; `bay recover` does. `bay backup restore` refuses when a file it would write
over changed after the copy was made, and lists those files; `--force`
writes over them. Files here that the copy does not hold are kept.

`bay backup restore` writes the copy into a folder in bay's data folder,
then moves its files into place. It then makes each open bay's checkout
again: it clones the dock's repository if it is missing, adds the bay's
worktree at its commit, puts back its commits and its changed files,
puts it back on its branch, and starts its prepare steps. It exits with
an error when any bay could not be made again. `bay recover` then makes the tmux windows and resumes
the agents. A copy cannot bring back running programs, files that git
ignores, branches other than a bay's own that are on no remote, commits
in submodules, files stored with Git LFS, or work done after the last
copy.

Making a copy holds bay's lock until docket's folder is copied too, because
a bay's file can be in the folder of its docket item. Docket's lock is held
while docket's folder is copied. Putting a copy back holds both locks until
the files are in place. A bay or docket command that changes something waits
for its lock.

## Agent integration

### Bay awareness

Instead of generating per-bay config files, bay uses a lightweight
awareness model. New docks run this setup automatically for their
checkout.

This does two things:
1. Writes a `CLAUDE.md` with a one-line pointer to `bay agent-guide`
   into the dock's **worktree directory**. Claude Code reads `CLAUDE.md`
   from ancestor directories, so every bay — current and future — picks
   the pointer up automatically. The file lives *outside* the worktrees,
   so it never appears in `git status` and needs no gitignore entry.
2. Appends the same pointer to each built-in agent's project file in
   the dock checkout (e.g., `CLAUDE.local.md` for Claude Code), so
   agents launched in the checkout itself know about bay too. This
   happens **only when the repo already gitignores the file** — bay
   never edits `.gitignore` or leaves files git would report as
   untracked or modified. If the file isn't gitignored, `dock init`
   skips it and prints a note; add it to `.gitignore` and re-run
   `bay dock init` to enable it.

Files that already reference `bay agent-guide` are left alone, and
project files from user-configured agents are covered the same way as
built-ins. Docks whose checkout isn't a git repository are skipped
entirely — without git there are no worktree bays to set up.
`bay doctor` flags docks missing bay awareness.

### Messaging between bays

Claude Code's `ListAgents` and `SendMessage` only see sessions under
the same Claude login. If you run agents under two logins (`~/.claude`,
and another selected with `CLAUDE_CONFIG_DIR`), an agent can only reach
some bays by name. `bay who` finds the session in a bay surface,
whichever login it uses, and prints an address that works across
logins:

```
$ bay who loom:b100
    bay loom:b100:agent
   pane %358
    pid 88226
  login /Users/you/.claude2
session b100-fe
 status busy
version 2.1.329
address uds:/tmp/cc-socks/88226.sock
```

Bay follows the surface's tmux pane to the `claude` process in it (the
pane's own process or one started from a shell there), and reads the
socket that process has open (with `lsof`, which must be installed). It
needs no configuration and changes neither bay's state nor either
login's files. Without a surface, it uses the surface
named `agent`, or the one surface running Claude. If several surfaces
run Claude and none is named `agent`, it lists them and fails. When the
surface runs Antigravity or Codex, it says so; they have no address to send
a message to.

`bay peers` lists every bay surface with a Claude session in it, under
either login, with the same fields. It's the cross-login version of
Claude Code's `ListAgents`. Only bay surfaces are listed:

```
$ bay peers
BAY ADDRESS       STATUS  LOGIN       SESSION  VERSION  ADDRESS
loom:b7:agent *   busy    ~/.claude2  b7-fe    2.1.329  uds:/tmp/cc-socks/88226.sock
loom:b100:agent   idle    ~/.claude   b100-05  2.1.329  uds:/tmp/cc-socks/7249.sock
```

`*` marks your own surface.

An area's session is not there while bay has it stopped, and `SendMessage` does
not start it. `bay who` then says so. Agents reach an area's session with
`bay docket tell`, which starts it when needed.

Agents use the `address` as `SendMessage`'s `to`. `bay agent-guide`
gives them the full procedure. `uds:` addressing is not part of Claude
Code's documented interface. It was tested on Claude Code 2.1.329 and
2.1.355.

To wait for something in another bay, an agent either asks the other
agent to message it when that thing happens, or subscribes with
`SendMessage`'s `notify_when_idle` to get one notice when the other
session's turn ends or the session exits. The notice says which. A
subscription sent without a message to a session that is already idle
fires at once and reports the turn that already ended, so an agent
subscribes along with a message that starts a turn. Both work across
logins. Bay does not send events itself. This was tested
on Claude Code 2.1.355.

### .worktreeinclude

To copy gitignored local files (`.env`, credentials, overrides) from
the dock checkout into new worktrees, create a `.worktreeinclude` file
in the checkout. Bay reads it as a **gitignore-format** file — each line
is a pattern (globs, negations, directory rules) resolved by git itself.
At worktree creation time, bay expands the patterns and copies matching
files from the dock checkout into the new worktree.

To protect against accidentally spraying checked-in files across
worktrees, bay refuses to sync any match that is **tracked in git** or
**not covered by `.gitignore`** — only files that cannot end up in git
get copied. Refusals are printed to stderr, but the worktree is still
created and other valid matches are still copied. Fix by adding the
refused files to `.gitignore` or removing the pattern from
`.worktreeinclude`.

### Agents keep descriptions current

Bay-aware agents treat the bay description as a context-recall
aid, not just a label. Expect them to:

- Set a first-line label on start if one isn't set.
- Maintain the body as a standing brief — what this bay is
  for, where it stands now, what's the immediate next move — so
  when you return after working elsewhere, `Option+?` swaps the
  whole picture back into your head without you re-reading the
  diff. They should update when the *situation* changes, not on
  every pause.

The dock setup (above) points agents at `bay agent-guide`, which
carries the full guidance — no user-global config needed.

`bay describe` only writes bay metadata, so it's safe to allowlist
and skip the permission prompt. For Claude Code, add to
`~/.claude/settings.json`:

```json
{ "permissions": { "allow": ["Bash(bay describe:*)"] } }
```

For Codex, add to `~/.codex/rules/default.rules`:

```
prefix_rule(pattern=["bay", "describe"], decision="allow")
```

### Session resumption

Built-in agents have resume args (`--continue` for Claude Code,
`resume --last` for Codex, `--continue` for Antigravity). Bay appends
these automatically on `bay recover` and on undo-close (`Option+z` /
`bay sf restore`). All three agents bind sessions to the project
directory, so the resume picks up the right conversation when the
restored pane lands back in the same worktree.

### Agent protection

Closing agent surfaces prompts for confirmation, since agents carry
valuable conversation context.

## Command reference

### Bay management

Across all create-verbs the rule is the same: the positional names the
thing being created. Container (dock, bay) is selected via flags
or, when omitted, inferred from context — in an interactive shell the
dock of the current checkout (the repo your CWD is in) takes
precedence, falling back to the current tmux session. So `bay new`
while standing in a dock's checkout targets that dock even if you're
attached to another dock's session. Keybindings (like Option+c) are
the exception: they run via tmux `run-shell`, whose working directory
is the server's rather than yours, so they use the tmux session and
create in the dock you're looking at.

```
bay new [name]                           # new bay (positional sets the display Name)
bay new [name] --agent                   # first surface is agent, not shell
bay new [name] --agent=codex             # specific agent type
bay new [name] --agent --account <a>     # agent under a login from [accounts]
bay new [name] --dock <d>                # target a specific dock
bay new [name] --branch <b>              # checkout or create branch
bay new [name] --dir <path>              # external bay
bay new [name] --description "<text>"    # set description at creation time
bay new [name] -q                        # suppress output (scripting)
bay close <id>                           # close + delete pushed branch ('self' for current)
bay close home                           # close home surfaces if other surfaces remain; keeps checkout
bay close <id> --force                   # close anyway; says what is lost (keeps unlanded branches)
bay close self --force --tap             # Option+Shift+W form: close an empty bay after a second press, or ask in a popup
bay close --done                         # close bays not dirty or pending
bay close --clean                        # close all non-dirty bays
bay close --all                          # close all bays, then home after confirmation if final
bay close --done --dry-run               # preview what --done would close
bay tidy [id]                            # post-merge: detach to clean base + delete branch, keep the bay
bay show [id]                            # detailed view (default: current)
bay show [id] --json                     # machine-readable
bay show [id] --short                    # one-line summary (label — first line of description — branch — PR#N)
bay show [id] --short --plain            # same, no ANSI (for tmux display-message etc.)
bay show [id] --flash                    # first-line flash in status bar (Option+/)
bay show [id] --popup                    # full description in popup (Option+?)
bay rename [id] <new-name>               # rename display Name (ID is unchanged)
bay describe                             # print current description
bay describe [id] [<text>]               # set (first line + optional blank-line-separated body)
bay describe --edit                      # open $EDITOR for multi-line editing
bay describe --clear                     # clear description
bay item [id]                            # print the docket item the bay works on
bay item [id] <name> [--role <role>]     # set the item (--replace to change an existing one)
bay item [id] --clear                    # remove the item and role
bay role [id] [<role>]                   # print or set the role (--clear = primary bay)
bay state [id] [<state>]                 # print or set the lifecycle state (--clear removes it)
bay item --all [--json]                  # every bay that names an item (fast; no git checks)
bay new --item <name> [--role <role>]    # create a bay with its item and role
bay new --background                     # create a bay without switching to it
bay spinoff <name> ...                   # move a topic to its own item and session
bay start <item> [--dock <dock>]         # create the item's bay and start an agent
bay start <item> --role <role> [--prompt <text> | --prompt-file <file>]  # start a second session
bay start --show <item>                  # what an agent on the item would be given
bay ls                                   # list bays in current dock
bay ls --json                            # machine-readable bay list
bay tree                                 # full tree (bays + surfaces)
bay go [query]                           # bay picker (intra-dock)
bay go home                              # focus/create home shell
bay go --waiting                         # filter to waiting bays
bay go --next-waiting                    # cycle to next waiting bay
bay next                                 # next bay in dock
bay prev                                 # prev bay in dock
```

Without `--branch` or `--dir`, a new bay's worktree starts at a detached
HEAD at `origin/<default>`, the default branch as last fetched. In a
repository that has no such ref, such as one with no remote, it starts at
the local default branch.

### Surface management

`bay surface new` (or `bay sf new`) has subcommands for each surface type:

```
bay surface new shell [name]               # shell as split pane (default)
bay surface new agent [type] [name]        # agent as split pane
bay surface new cmd "<command>" [name]     # command as split pane
bay surface new edit [id]                  # editor surface as split pane
bay surface new shell [name] --window      # shell in a new tmux window
bay surface new shell [name] --split h     # horizontal split
bay surface new shell [name] --bay <id>    # target a different bay
bay surface new cmd "git pull --ff-only" --bay home  # command in dock checkout
bay surface close <name>                   # close a surface (prompts on agents)
bay surface close <name> --force           # skip close confirmations
bay surface restore                        # restore the most recently closed surface
bay surface restore --list                 # show the undo-close queue
bay surface ls                             # list surfaces in current bay
bay surface ls --json                      # machine-readable surface list
bay surface show [name]                    # show details (defaults to current)
bay surface rename [old] <new>             # rename (defaults to current surface)
bay surface carry-on [name] [--account a]  # carry on a session that is out of quota under another login
bay surface go [query]                     # surface picker (intra-bay)
bay surface go --next-waiting              # next waiting surface
bay surface next                           # next surface in bay
bay surface prev                           # prev surface in bay
```

`sf` is an alias for `surface`:
```
bay sf new shell
bay sf close shell-2
```

### Top-level shortcuts

Common surface shortcuts:

```
bay shell [name]                # shell as split pane (default)
bay shell [name] --window       # shell in new window
bay shell --bay home            # shell in dock checkout
bay agent [type]                # agent as split pane
bay agent --window              # agent in new window
bay agent --with-item           # agent that reads the bay's docket item
bay agent codex --bay home      # agent in dock checkout
bay agent claude --account <a>  # agent under a login from [accounts]
bay edit [id]                   # open bay in editor (default)
bay edit --bay home             # edit dock checkout
bay edit --editor vim           # use a specific editor this time
bay edit --window               # editor in new window
bay edit --item                 # one editor on all worktrees of the bay's docket item
bay edit --dock                 # dock editor (all bays)
bay home                        # focus/create dock checkout shell
bay restore                     # alias for bay surface restore (undo-close)
bay restore --bay <id>          # open a closed bay again, with the files saved when it closed
bay rename [id] <new-name>      # rename bay (defaults to current)
```

With `--with-item`, which `Option+a` uses, the agent is told to read the
bay's docket item, and it is the item's usual agent when its area names one.
It is the item's lead, and carries the work on, when the bay is the item's own
and no agent runs there. When bay stopped the lead because it had nothing to
do, that session is started again in its pane, and no second agent is opened;
an agent in another pane of the bay counts as a helper. Otherwise the new agent
is a helper: it reads the record, and waits for an instruction. In a bay without an item the agent is blank. For a
closed item, the command says how to reopen it.

`bay setup` offers to change these two keys in a tmux config that has their
earlier commands.

### Headless round commands

```sh
bay agent codex --headless --brief review.txt
bay agent codex --headless --role implement --brief implement.txt
bay agent claude --headless --brief review.txt
bay agent astra --headless --role implement --brief implement.txt
bay agent --headless --role implement --brief implement.txt
bay agent --headless --continue r12 --brief fix.txt
bay agent wait r12 --timeout 10m
bay agent wait r12 --print
bay agent show r12 --json
bay agent ls --all
bay agent ls --by-item
bay agent open r12
bay agent stop r12
bay agent codex reviewer --headless --brief review.txt
bay agent wait my-item/reviewer --print
```

The start command prints the round number and returns once the runner
has written its record. If the start times out, Bay requests a stop.
Use `--brief -` to read the prompt from stdin.
Pass `--bay ID` and, if needed, `--dock DOCK` to select another bay.
The bay needs an absolute worktree path. `--role review` is the default and
works outside Git repositories. `--role implement` requires a Git
repository with a commit at HEAD. With either role, omitting `--bay`
selects your current bay.
The agent can be `codex`, `claude` or a profile of one. With none named,
bay uses the helper that the agent in your pane has for the role (see
[Combinations of models](#combinations-of-models)), or else Codex.
`--model MODEL` selects the model in place of the agent's. If `load-gate` is on PATH, the
round shows as `waiting` until Codex starts. Implement rounds create
their clone after the gate admits them.

`--continue r12` gives a finished Codex round's agent more work, such as a
correction. The agent remembers the earlier round. The work is a new round
with its own number, clone and branch, and with the agent, model, role and
name of the earlier one, so leave those out. It must start in the same bay.
An implement round starts from the bay's HEAD when that holds the earlier
round's commits, and otherwise from the earlier round's last commit, so
its branch then holds both rounds' work. Uncommitted changes in the earlier
clone are not carried over. The earlier clone may be removed first. A round
that is running or broke off cannot be continued, nor can a Claude round,
whose conversation is not saved. The new round runs under the login that has
the conversation, whichever login starts it. While the conversation is open
in a pane of the bay, `--continue` refuses.

- `open` opens a finished Codex round's conversation in a new pane of its
  bay, so that you can go on with it by hand. Codex works there in the bay's
  folder, not in the round's clone, with the round's model and login, and
  with the permissions of any Codex pane. If a pane already has the
  conversation, bay selects that pane. Bay refuses while a round of the same
  conversation runs, for a round that broke off, once the bay is closed, and
  for a Claude round. If the round's login is not Codex's own, the
  `[accounts]` section must have it. A later `bay recover` resumes the
  conversation in the pane, with the same model. Bay takes the conversation
  to be open until the pane closes, also when you start or resume another
  conversation in that pane.
- `wait` prints the result path when one exists. `--print` prints the
  contents, including any partial result. It exits 0 for `done` and
  1 for `failed`, `stopped`, `broken-off`, or a timeout. Without
  `--timeout`, it waits indefinitely.
  For an implement round, it also lists commits made in the clone that
  were not brought back, such as ones made at a detached HEAD or on
  another branch.
- `show` displays the round and its file paths. For implement rounds, it
  also gives the starting commit and branch, the clone path, the commits
  made, commits in the clone that were not brought back, where HEAD ended
  when it left the round's branch, any uncommitted changes left in the
  clone, and the branch brought back or the error that prevented it. Bay leaves any existing branch with
  the same name in place. `--json` prints the
  record, including its timestamps, exit code, and conversation ID
  when available. You can use a round number after its bay closes.
- `ls` shows rounds for the current bay: number, state, dock/bay, role,
  name (`-` for none), and the profile or model the round was given (`-`
  for the program's own choice).
  `--all` includes every saved round in the current Bay state, and
  `--json` returns an array of records. `--clones` lists the implement
  rounds whose clone is kept, with what each clone holds: brought back,
  not brought back, commits off its branch, submodule commits,
  uncommitted changes, or not checked when the runner ended before it
  could look. It also gives the disk space that removing the clone would
  free. "Commits off its branch" counts every commit that any ref,
  reflog or HEAD in the clone reaches and that neither the round's
  branch nor your repository holds. "Submodule commits" means the
  branch records submodule commits, which may exist only in the clone.
- `ls --by-item` adds up the rounds of all bays, to compare
  [combinations of models](#combinations-of-models). It has one line for
  each docket item and lead, the agent that directed the rounds:
  - the helpers that did the rounds, with their roles, and the number of
    rounds;
  - corrections: rounds that continue another with `--continue`;
  - no result: rounds that did not end as `done`, and implement rounds that
    made no commit. Bay cannot tell whether commits were thrown away later;
  - the time that the helpers ran, without the wait for the load gate;
  - the tokens they read, how many of those came from the provider's cache,
    and the tokens they wrote. A round that was stopped may not have
    reported its tokens. If it is continued, the next round's count includes
    them. Tokens used in a pane that `bay agent open` made are also in
    the count of the next round that continues the conversation;
  - the PRs linked to the item in docket.

  The lead's own time and tokens are not counted. If a fallback agent took
  the lead's place, the line still names the lead. Rounds that recorded no
  item, such as those of older versions of Bay, are together under `-`.
- `bring-back` brings a finished implement round's commits back as the
  new branch `implement/<round>`, as the runner does when the round
  ends. Use it when that failed, for example because a branch of that
  name existed, or when the runner was killed. 
- `remove-clone` deletes the clones of one or more finished implement
  rounds, with Bay's copies of their commits and the rounds' temporary
  folders. The record, brief, events and result stay. Bay looks at the
  clone again first, and refuses when it holds work that is nowhere else:
  - commits that no branch or other ref of your repository has, apart
    from those of a branch that was already brought back;
  - uncommitted files;
  - files that Git ignores, apart from those that `.bayignore`, the dock's
    `bayignore` setting and Bay's built-in patterns let a closing bay
    lose;
  - a merge, rebase or similar operation that was begun and not ended;
  - a submodule's repository, another repository or another worktree,
    which Bay does not look into;
  - an incomplete Git log, which can hide a dropped commit.

  It also refuses a `broken-off` round, because its agent may still be
  working in the clone, and a clone it cannot check. The refusal lists
  what it found. `--force` deletes the clone without checking. Files in
  the temporary folder are not checked. If a removal is interrupted, run
  the command again to finish it. A removal first moves the clone to
  `clone.removed` beside it. Bay refuses a folder of that name that its
  records do not say a removal made; to have it checked, move it back to
  `clone`. Bay also refuses, even with `--force`, a round whose recorded
  clone is not in the round's own folder, as after Bay's data folder was
  moved by hand. `bring-back` refuses such a round too.
- `stop` requests a stop and waits up to 15 seconds for the round to
  end. A round at the gate stops before it starts Codex. For a running
  round, Bay sends Codex SIGINT and gives it up to 10 seconds to exit
  before sending SIGKILL. A round whose Codex finished with a result
  before the stop reached it ends as `done`.

`wait`, `show`, `ls`, `stop`, `open`, `bring-back`, and `remove-clone` are reserved program names for
`bay agent`. Profiles with those names must be renamed before they
can be launched with `bay agent`.

A stop ends Codex. Any program Codex started and left running may
continue under the round's sandbox. If the runner is killed while Codex
is running, Bay shows the round as `broken-off`. Codex may run on, and
Bay allows the worktree to close. For an implement round, its work remains
in the clone.

### Config

```
bay config                      # show config-format docs (long help)
bay config edit                 # open ~/.config/bay/config.toml in your editor
bay config show                 # print the effective config
bay config path                 # print the config file path
bay config editor               # show the resolved editor command
bay config editor <name>        # set the default editor (e.g. cursor, code, nvim)
```

### Navigation summary

| Scope | Picker | Cycle | Waiting |
|-------|--------|-------|---------|
| Surfaces (intra-bay) | `bay surface go` | `bay sf next/prev` | `bay surface go --next-waiting` |
| Bays (intra-dock) | `bay go` | `bay next/prev` | `bay go --next-waiting` |

All pickers are built-in. They support fuzzy
matching: type a query to filter, single match jumps directly, multiple
matches open an interactive picker.

### Docks

```
bay dock new <name> --path <path>           # create dock + home shell
bay dock new <name> --path <path> --agent <a>  # with default agent
bay dock new <name> --terminal <t>          # with host terminal
bay dock init [name]                        # set up bay awareness for a dock
bay dock ls [name]                          # list dock contents (default: current)
bay dock ls --json                          # machine-readable dock view
bay dock show <name>                        # detailed dock info
bay dock rename [old] <new>                 # rename (defaults to current dock)
bay dock close <name>                       # close all bays + kill session
bay dock close <name> --force               # skip safety checks
bay dock recover <name>                     # recover a single dock
bay dock sync [name]                        # copy .worktreeinclude files to worktrees
```

`dk` is an alias for `dock`.

`dock init` sets up bay awareness: a `CLAUDE.md` pointer in the
worktree directory, plus agent project files in the checkout when the
repo gitignores them (see [Bay awareness](#bay-awareness)). `dock sync`
copies `.worktreeinclude` matches into existing bay worktrees.

### Listing and context

```
bay ls                                      # list bays in current dock
bay ls -s                                   # compact output (no labels or key names)
bay ls --json                               # machine-readable bay list
bay ls --json --rows                        # denormalized rows for current dock
bay tree                                    # full hierarchy with surfaces
bay tree -l                                 # show tmux IDs and extended detail
bay tree --json                             # machine-readable tree
bay tree --json --rows                      # denormalized row output
bay tree --dirty                            # only show dirty bays
bay pwd                                     # show current bay context
bay pwd --json                              # machine-readable context
bay who [[dock:]bay[:surface]]              # Claude session in a surface + its
                                            # SendMessage address (any login)
bay who loom:b100 --json                    # machine-readable
bay who collection-naming:review/agent      # by item, role and surface
bay peers                                   # every Claude session in a bay surface,
                                            # across logins (--json, --dock)
bay status-line <field>                     # output for tmux status bar
```

### The docket view

```
bay docket view                             # open the item list beside bay windows
bay docket new "<what the work is>"         # create an item from one line; --start starts an agent on it
bay docket status <item>                    # show an item's status page in any terminal
bay docket round <number>                   # show a headless round's page in any terminal
bay docket check [dock/bay...]              # compare each bay's session with its docket entries
bay docket unattended                       # list the front items that nobody moves
bay docket running                          # list what runs now, with its item
bay docket priority <item>                  # show an item's level, place and share of the machine
```

docket is a separate tool that keeps a tree of work items. Each item names the
bays where its work happens. `bay docket view` opens a tmux session named
`_docket` with one window. The view's sessions all begin with `_`, and
bay refuses dock names that begin with `_`, so they never meet a dock's
session:

- The left side lists the items, grouped under their areas. Each item's row
  begins with one mark that says who has the next move. The first rule
  that matches decides it:

  | Mark | Meaning | What sets it |
  |------|---------|--------------|
  | orange `▶` | Needs you | A question or a trial waits. Or, on an item with no hold: a bay's session set its lifecycle state to `judging` or `trying`, a bay's session stopped and waits for input (bay marks its pane or window as waiting, or it rang the terminal bell), or a Claude session in a bay is out of quota (its conversation ends in Claude's notice that the login hit a usage limit, and the limit has not reset yet) |
  | dim `●` | An agent is working | A bay's lifecycle state is `building`, `answering` or `main`; or a Claude Code session in one of a bay's windows is in the middle of a turn, whatever the bay's lifecycle state; or the item's first bay has set no lifecycle state and docket's work state is `running` |
  | dim `‖` | Waits on something outside | The item has a hold (`docket hold`) and no question or trial waits: a hold says the work waits, whatever its bays last said. Or its work state is `held`, or its first bay is `stacked` or `review` |
  | dim `✓` | Done and landing | The item's first bay is `pr`, `ci`, `merged` or `done`, and no agent in its bays is in the middle of a turn |
  | dim `○` | Idle | The item has a bay; nothing is moving and nothing is asked |
  | dim `▷` | No bay | Nobody has started it: yours to start |
  | dim `⊡` | Closing | The item is closed and a bay of it is left; the reason follows the name |
  | dim `■` | Closed | Listed while `c` shows the items closed in the last 14 days |

  Only `▶` is drawn in a strong colour, so that the rows that need you
  stand out. The lifecycle states are the ones a bay's session sets with `bay state`.
  A session that never sets one still gets a mark from docket's work state,
  holds and questions; it cannot get `✓`. Whether an agent is in the
  middle of a turn comes from the record Claude Code keeps for each running
  session (`~/.claude*/sessions/<pid>.json`); agents other than Claude Code
  are not seen this way. The list checks every two
  seconds. Showing a bay's window clears bay's waiting mark as selecting
  its tab in the dock does; while the agent's prompt is still on screen,
  bay marks it again.

  When a bay has several agent panes, the words after a mark name the pane
  (`needs you: the session in pane review stopped and waits for input`).
  A pane is an agent pane when it was made for an agent, when an agent
  program reported its conversation in it, or when an agent in it set a
  lifecycle state. A bell counts for a pane only when it is the bay's one
  agent pane in the window that rang it; otherwise it counts for the bay.
  A bay with one agent pane reads as before.

  Under an item, the list shows up to five headless rounds
  from its bays, newest first, and `and N more` when more qualify. Each row
  includes the name, if any, and the role, for example
  `r12 reviewer review running 4m`. It shows
  waiting or running rounds and rounds that ended less than an hour ago.
  For a broken-off round with no end time, it uses the last recorded start
  or creation time. Folding an area hides its round rows. Round rows leave the item's
  mark and the area's tally unchanged.

  Move the cursor to a round's row to see the round's page on the right side;
  `Enter` puts the keyboard there. The page shows what the agent wrote, the
  commands it ran with the last lines of their output, and the start of the
  brief. While the round runs, the page follows it. Once the round has ended,
  the page begins with its result and, for an implement round, its commits.
  On the page, `j`, `k`, Space, `g`, `G` and the mouse wheel scroll, `b` shows
  all of the brief, and `o` opens a finished Codex round's conversation in a
  new pane of its bay, as `bay agent open` does, and shows that bay's window.
  When no row of the list shows that window, as for a round of the desk's
  bay, the page stays and names the pane.
  A Claude round can be read but not opened, because its conversation is not
  saved. On a round's row, `-` goes to its item, and `n` and `p` go between
  the item's rounds. The keys that change an item do nothing there and say
  so. For a round that is no longer listed, use `bay docket round`.

  The other marks and colors of a row:

  | Mark | Meaning |
  |------|---------|
  | `⌄` / `›` in bold light blue | An area, unfolded / folded |
  | dim `(12)` after a folded area's name | The fold hides twelve items, at the levels and with the filter the list shows. Areas beneath it are not counted; their items are |
  | orange `▶3` after an area's name | Three items need you: the area itself, when it has a bay or questions of its own, and the items beneath it at the levels shown. A red `!` after it means all work is stopped on one of them. It is drawn whether the area is folded or not |
  | dim `●`, `‖` or `✓` after an area's name | Nothing in the area needs you. The mark is the strongest among its items: `●` before `‖` before `✓`. An area whose items are all idle shows nothing |
  | yellow `?2` | Two questions wait for your answer. On an area's row or the desk's, they are the area's own or the whole tree's own, after the count for everything in it |
  | yellow `✋` | A trial waits for you to try it |
  | red `!` | All work on the item is stopped until you answer |
  | dim `+3` | Three decisions were made without you. They do not change the item's mark. Dismiss or reverse them on the status page |
  | `■ name … +4` | The item is closed, and stays listed until its four decisions are dismissed or reversed |
  | red `▲1` on the desk's row | An alert concerns the whole tree, such as a failing main branch (`docket alert`) |
  | red `✗2` on the desk's row | `docket doctor` finds two problems in docket's files; the status page for the whole tree lists them |
  | amber `▁` `▃` `▅`, red `▇` | You could advance the item, and nobody has worked on it for 2, 4, 8 or 16 weekdays |
  | `▅3` on the desk or a folded area | Three items in it show an age, and the oldest is at this level |
  | violet `↺3h` | Drawn with what the row asks of you, after `+3` and before the age. A conversation with an agent in one of the item's bays has waited on you for three hours. The mark turns stronger at 4 hours and again at a day. It is separate from the age: an agent's reply resets the age, so a conversation you have forgotten shows no age, and this mark covers it |
  | `› hotlist (2) ↺3` | The hotlist's own row, folded: two pinned rows and three reminders |
  | dim `(paused)` | The item's level, when it is not front |
  | red `9/7` on an area's row | The area holds nine front goals directly beneath it, over its limit of seven. Pause one, make one an idea, or drop one |
  | yellow `↑2` on an area's row | Two goals whose nearest area this is are built and wait for the area to review and merge them: their first bay is in the `review` state. The area's status page names them under Review |
  | dim `◇3 □2` on an area's row | The area holds three ideas and two paused items. The list shows them only at more levels (`a`) |
  | yellow `↻2` on an area's row | Two of the area's ideas and paused items are due for review on its status page |
  | dim `(bay gone)` | None of the item's bays exists |

  Rows show names: an item's or an area's row shows its name, the word that
  `docket` commands take. The dim line above the last line shows the title
  of the item or area under the cursor, cut to the list's width. It is
  empty on the desk's row, and left out of a pane of one or two lines. A
  search that matches a title only is highlighted there.

  The dim line at the foot of the list is not a row. It reads `? help`
  while the keyboard is in the list. While the keyboard is in another
  pane, or the terminal is not the window in front, it reads
  `Option-H to type here` in place of `? help`. A status page does the same
  with its line of keys, which reads `Option-L to type here` while the
  keyboard is elsewhere. So only the pane that takes what you type shows
  its keys. This needs tmux's `focus-events` option to be on; with it
  off, both panes always show their keys. The line also says the list's mode only when that is not the default: `(fb)`
  when paused and back items are shown and `(fbs)` when every level is
  shown, ideas and shelved items too, a filter, a search (`/text 2 of 5`), or that every area
  is unfolded. At its right end it repeats what the desk's row says, so
  that it is seen wherever the list is scrolled: the dim `▶7` for the
  whole tree whenever some row needs you, and before it `▲1` and `✗2` in a
  strong colour when there is an alert or a problem. The line always fits
  the list's width: when it is too long, the least important parts are
  left out first (`▶7`, then the note that all is unfolded, then `? help`,
  then the levels, the filter and the search). While a key waits for
  another key or for typing (a filter, a search, a mark's letter, the
  reason for dropping an item), the line shows that instead. A prompt that
  waits for one key always shows the keys it accepts, such as
  `f finished  d dropped  esc cancels`; its question is shortened or left
  out first. When the list is too narrow for the keys, or is collapsed or
  hidden, the whole prompt is shown on the bottom row of the terminal
  until you press the key. What a mark
  means is in the legend (`?`) and on the status page (`s`).

  What a key has to tell you, such as that no row needs you or that the
  cursor is at the last sibling, is shown for three seconds across the
  bottom row of the terminal and then goes. It is shown the same way
  whichever side the keyboard is on, and while the list is collapsed or
  hidden. No line of the screen is kept for it. A notice never holds up a
  key: the next key acts at once and takes the notice away. The view sets
  tmux's `status-position` to `bottom` for its own sessions, `_docket`,
  so that notices are at the bottom whatever your setting is for other
  sessions. A notice that a command on the right side shows can take the
  place of the header of tabs, the right side's first row, while it lasts. Switching between windows and status pages with
  `s` shows no notice.

  Lasting conditions are on the desk's row. While `docket doctor` finds
  problems in docket's files, the desk's row shows their number as `✗2`,
  and the status page for the whole tree lists them. `docket doctor` also
  lists them and says what would repair each. The view runs the check each
  time docket's files change, in the background, without the slow check
  that each bay exists.
  When the list's program ends with an error or is killed, its pane stays
  and its last line says `List ended. Run: docket view` and how it ended.
  Running `bay docket view` (or `docket view`) again, in any terminal,
  starts the list in the same pane and binds the view's keys to it. It
  also starts a right side that has ended, puts back a pane that was
  closed, and makes the view's window again when only the `_docket`
  session is left.
  When the list that runs is of another build of bay than the command, as
  after an install, the command starts the list again. The view's keys and
  the list that reads them are then of one build. A search, a name being
  typed or an open question in the list is given up. While the list closes
  bays, or starts or carries on a session, the command changes nothing and
  says so; run it again afterwards. It also changes nothing when a bay
  program in another place started the list, and says how to change that.
  A right side that an earlier version of bay started, in a session named
  `_docket-aux`, is renamed to `_docket-item` and keeps what it shows. The
  list is then started again.
- The right side is a second tmux client inside the right pane. It
  always shows the `_docket-item` session. If something moves it to
  another session, the list moves it back within two seconds and says
  which session it showed. A right side that showed the `_docket`
  session would draw the view inside itself, and the view's width would
  change over and over.
- The right side shows the bay window of the item chosen in the list, with
  all of that window's panes. An item with no bay window shows its status
  page, and `s` shows the status page of any row (see below).
  The row of an item with more than one bay shows the bay that the right
  side showed last for that item, or its primary bay. Each bay also has a
  row of its own below it, which shows that bay's window.
- The first row of the right side is the header of tabs. It gives the
  item's name, then a tab for each of its bays, the primary bay first, and
  at the right end the branch and PR of the bay shown:

      collection-naming  fix-names  review-names ▶        #494

  A tab has its bay's name, which bay takes from the branch unless you give
  one. A bay with no name has its role in the item, or else the name of its
  repository. The branch is shown when it is not the tab's name. The tab shown has a lighter background. While the right
  side shows a status page, no tab has it. `▶` marks a tab in which an agent
  waits for you. A click on a tab shows it, and `Option+h` and `Option+l` go to
  the previous and the next tab. When the tab shown closes, as with
  `Option+W`, the right side shows the tab after it, or the one before it
  when it was the last. With `Option+W` it does so when the close begins; a
  tab that is kept after all is shown again. When the row is too narrow, the
  branch goes first, then the names of the other tabs are cut short, and
  then `‹` and `›` say that there are more tabs on that side. The header is
  brought up to date every two seconds.
  Closing a bay with `bay close` takes the bay off the docket items that
  name it and notes it in each item's history. `docket doctor` lists the
  open items whose bay does not exist or has no window.
  An area that has a bay of its own shows that bay. An area without one
  shows its status page.
- The right side always shows the cursor's row, except at these times:
  while you type a filter or a search, for a moment while keys you hold
  move the cursor, when the row it shows leaves the list (as when the
  item closes), and when a show fails. Then the line above the foot
  reads `right side shows` and the name of the row it shows, in place of
  the cursor row's title, and that row is shaded grey when it is in
  sight. Move to a row, or press `Enter`, to show it.
  When the window the right side shows closes, or another window takes
  its place, the list shows the row again within two seconds: the new
  window of its bay, or else its status page. A message at the bottom
  says so.
  When the list starts again, it shows the row it showed before. When
  that row cannot be found, the right side asks you to choose an item.
  The right side shows a bay's window only when one of the window's panes
  is a pane bay made for that bay, by the mark bay leaves on each pane it
  makes. After tmux restarts, it gives the old window numbers to new
  windows, so a window number in bay's record can name another bay's
  window. The right side then shows the item's status page, and a message
  says that the bay has no window.
  The hotlist is a section of the list with a row of its own, `⌄ hotlist`,
  which is first below the desk unless you move it. Under that row come
  the rows you pinned with `*`, numbered, and then up to three reminders:
  items whose conversation waits on you, the longest wait first.A
  pinned area has no `⌄` or `›` there, because it folds only in the tree. When
  there are more than three, a `+N more` row follows them; `Enter` or
  `Space` there lists every reminder in place, and they fold back to three
  when the cursor leaves them or you press the key again. `Space` or
  `Enter` on the hotlist's own row folds the section to that one row,
  which then shows its counts. `[` and `]` on that row move the section
  past the row above or below it at the top of the tree. The right side
  does not change while the cursor is on the hotlist's own row or on the
  `+N more` row. The section is left out while it holds no row.

  An item gets a reminder when all of these hold:
  - an agent's turn ended in a session of one of its bays after your last
    prompt in that session, and the list saw you type a prompt there (a
    prompt sent while nobody watched the window, as one agent sends to
    another, does not count). Or the item was made by the session of a
    bay where the list saw you type (docket records that bay on the
    item's `created` line in its log), and an agent's turn ended in a
    session of the item's bays that has no prompt of yours;
  - you typed no prompt in any of the item's bays since;
  - an hour has passed since that end of turn, or four hours when one of
    the item's bay windows was shown in a terminal after it, as when the
    right side showed it;
  - fewer than two weekdays have passed since it. After that the
    conversation is left to the age mark, which an open goal at the
    front level shows; an area, an item at another level and an item on
    hold have no age mark, so their reminder simply ends.

  A reminder goes away when you type a prompt in the item's bay, when you
  dismiss it with `d` (until an agent's turn there ends again), when you
  pin the item, when the item closes, or after two weekdays. The item's
  row in the tree shows the same `↺` mark. An agent that ended its turn
  to wait on something else, such as CI, gets a reminder too; dismiss it
  with `d`. The
  list reads the agents' transcripts every 15 seconds, so a reminder
  appears or goes away within about that time. Reminders are not sent
  anywhere outside the view.

  When the cursor is on a row of the hotlist, the row in the tree that `o`
  goes to has a dim grey background. When the cursor is on a row in the tree
  that is in the hotlist, its hotlist row has it. A row that is not in the
  list, as under a folded area or at a level not shown, is not brought in.
  The first line of the list is the desk, docket's agent session for asking
  about the whole tree. The desk's row stands for the root of the tree,
  which docket stores as an item named `_root`. After its name it shows
  the open alerts about the whole tree (`▲1`) and, as an area's row does,
  how many items need you. `s` on it shows the status page for the whole
  tree.

A status page gives you what you need to act on an item or an area. It
begins with what waits for you, and no question, trial or decision in
those first sections is cut short. Where a record or an
entry points to a question of another item by its item and id, such as
`answer-once q5`, the page puts the question's state now in brackets after
it: `answer-once q5 [open]`, `answer-once q5 [answered 2026-12-14: (a)
keep it]`, or `[withdrawn ...]`. It does so in the State, an area's
Purpose, each child's line on an area's page, and the text of each entry.
The pointers are the ones docket lists for the item (see docket's README).
The page of an item has, from the top:

- its mark beside its state in words, such as `▶ needs you: 2 questions
  and a trial`. A bay is named only when the item has several, and a pane
  only when its bay has several agent panes;
- **Where this stands**: the first lines of the State section of the
  item's record, as its session wrote it, with its date. The date is the
  one the State begins with, or else the day the record was last written.
  A long State is whole further down, under "State, whole";
- **Decide**: each open question, whole and in its parts: what is asked,
  the context, each option on its own lines, the recommendation, and the
  keys that answer it. A question asked with options shows the options
  docket stored for it, and says when a restate changed them. A question that leaves out a part `docket ask`
  wants is shown as it was asked, with a line that says what it lacks. The
  questions that stop all work come first. Then come the major questions,
  then the normal ones, each the oldest first. A question's weight is set
  with `docket ask --weight major|normal|minor` and changed with
  `docket weigh`; the first line of a major or minor question says so
  (`question, major`). Every open question that is not minor is shown
  whole here, however many there are, and each takes the keys that act
  on it. A line counts the minor questions, which are further down;
- **Acknowledge**: each major decision made without you, with what was
  decided, why, and the keys that let it stand or reverse it; then a line
  that counts the others. Docket takes no new major decision: a choice
  that weighs that much is asked as a question. Those recorded before
  stay major. The other decisions are further down,
  under "Decided without you". A minor decision
  (`--weight minor`) is recorded and never shown on a page; `docket show`
  prints it, and the page counts them (`3 minor, recorded and not shown
  here`);
- **Try**: each open trial, with its steps and its keys;
- **Can wait**: each minor question, whole, with its keys. A minor
  question is one whose session has a confident recommendation
  and goes on working with it; the answer only
  overrides it. A minor question that stops all work stays under
  "Decide". The heading is left out when there are none;
- **In progress**: each of the item's bays with its lifecycle mark, the
  word and its meaning, and what the item waits on. A bay with several
  agent panes has a line for each: its state, and whether its agent
  stopped and waits for input or is out of quota and until when. A bay
  with one agent pane says on its own line when that agent is out of
  quota;
- **Left**: what is left, in a line (`docket set <item> --remaining`);
- **Finished recently**: the entries closed and the history lines of the
  last seven days.

Each open entry is headed by its item and id, such as `restart q1`, which
names the entry in any session.

An area's page has the same first sections, and takes into them what the
items beneath the area raise. From each child of the area it takes the
open questions, the open trials and the major decisions of that child and
of every open item beneath it: at most five for a child, the most urgent
first. Each entry is headed by the name of its item, and a key on it acts
on that item, so you answer on the area's page without going to the item.
After "Try" the page has:

- **From below**: one line for each child, the children that raise
  something first: what the page took from it, how many entries it left
  (`3 more in closing`), how many decisions wait on its own page, and the
  first line of the State section of its record;
- **A session stopped, with nothing asked of you**: one line for each
  child that is marked `▶` only because its session stopped and waits for
  input, with what its record says is left;
- **Review**: when the area holds more than seven front goals, a line that
  says so; then how many ideas and paused items it holds and how many are
  due for review, and the first three that are due, the one reviewed
  longest ago first. Each shows its title, why it matters (its Purpose),
  the recommendation the area's session wrote with `docket recommend`,
  and its keys. An idea is a placeholder for work not started; paused
  work was started and stopped. An item is due when it has not been
  reviewed since it became an idea or paused, or 28 days after its last
  review. An area with no ideas, no paused items and no more than seven
  front goals has no Review section;
- **In this area**: counts of the items at every level, and the Purpose
  section of the area's record;
- the items in progress, waiting outside and landing, the items that are
  idle or record what is left, and the items closed in the last seven
  days.

The page for the whole tree ends with **Decided without you, in every
item**: each decision that is not major and not dismissed, whole, with its
keys. They are grouped by item, the closed items that are still listed
first, then the open items at every level. A line under "Acknowledge"
counts them, and `A` goes to the first. That line is followed by a count
of the decisions on closed items that are no longer listed.

The page of a closed item says after its title what is left to close, what
keeps it in the list, or that nothing is left. An area's page lists the half-closed items beneath it
after "Where this stands". The page for the whole tree begins with the
alerts and with the problems `docket doctor` finds in docket's files. A page follows docket's changes
while it is shown.

Keys on a status page:

| Key | Action |
|-----|--------|
| `j` / `k` | Choose the next / previous question, trial, decision or item under Review. With no entry to move to, scroll one line. Keys typed while docket runs for a key are dropped, so that none acts on the entry that takes the place of one that left the page |
| `Space`, `g`, `G`, wheel | Scroll down a screen, to the top, to the end, or by line |
| `d` | On a decision made without you: dismiss it, which lets it stand (`docket dismiss`) |
| `D` | On a decision: dismiss every decision of its item that the page shows, apart from the major ones, which take `d` one at a time. Nothing asks you to confirm. Docket is given the ids the page shows, so a decision recorded since is not dismissed; when one of them was settled elsewhere, none is dismissed and a notice says so |
| `A` | On the page for the whole tree: go to the first of the decisions gathered at its end |
| `r` | On a decision: type what to do instead and reverse it (`docket reverse`), which opens a closed item again, at the front. On a trial: type what to change (`docket answer`). `Esc` gives up the line. The line goes to the entry it was started on; when that entry is closed elsewhere before `Enter`, the line is given up and shown in a notice |
| `a` | On a question: type your answer under it (`docket answer`). `Esc` gives up the line |
| `y` | On a trial: accept it (`docket answer <item> <id> accepted`). On a question that gives a recommendation, which the bar shows: accept it (`docket answer <item> <id> "Accepted the recommendation: ..."`) |
| option's label, `n` | On a question asked with options (`docket ask --option a "<words>" --option b "<words>"`): an answer that names exactly one option records it at once. A typed answer names an option when it begins with the option's label: `(b)` followed by anything, or `b` alone or followed by `:`, `,`, `;`, `.` or `)`, as in `b: in Personal` or `b, but later`; `Option B` counts as well. `y` names the option its recommendation begins with, as in `Recommended: (a)`. An answer that also names another option, as in `a, b` or `b, as (a) said`, names more than one. When the answer names no option or more than one, after `a` and `Enter`, or `y`, the bar shows each option's label and words and waits for one key. The option's label records the answer with that option (`docket answer --option "<label>: <words>"`, with the words shown; docket refuses them if the question's options are no longer those words); `n` records that the answer chose none of them (`--no-option`); `Esc` records nothing and shows the answer in a notice. When the question is closed elsewhere first, or reworded so that its options change, nothing is recorded and a notice says so |
| `c` | On an alert: type what fixed it and clear the alert (`docket clear`) |
| `p` | On an item under Review: promote it to the front (`docket promote`) |
| `l` | On an item under Review: keep it; it is due again in 28 days (`docket keep`). An idea kept twice is then recommended for dropping |
| `x` | On an item under Review: type why, and drop it (`docket drop`), which closes it as dropped. An item with bays, as paused work often has, is closed in the list instead, as `x` there does, and the keyboard moves to the list: the list names its bays and what closing them loses, and `D` keeps them |
| `y` | On an item under Review with a recommendation: do what it recommends. A recommendation to drop an item with bays goes to the list, as `x` does |
| `Enter` | On an entry of another item, as on an area's page or the desk's, go to that item in the list and show its status page, where all of its questions are; `''` comes back. On an entry of the page's own item, go to the item and show its window. On an alert, go to the item that owns the fix. With no entry, go to the page's own item |
| `''` | Go back to the row the last jump left, and show its page or window, as `''` does in the list |
| `o` | Show the item's whole record; `o` again returns |
| `s` | Show the row's window again |
| `!` | Go to the status page for the whole tree, or back from it to the row and the page or window you left |
| Click | Choose the question, trial, decision or alert under the mouse: a click on any line of its text chooses it. The page acts when the button is released where it was pressed |
| Drag | In the docket view: select text, as in any tmux pane. Releasing the button copies the selection as tmux does in any pane: to its paste buffer, and to the system clipboard when tmux's `set-clipboard` option allows. A drag chooses nothing |

`bay docket status <item> --closing` shows what closing an item would
ignore: its open questions and trials in full.

After an answer, a trial's acceptance or change, or a reversal, the
session that has to act on it is told. A session that runs `docket follow
<item>` is told by that command, about a minute later, and the page types
nothing: it says at its foot that the session follows the item. `bay start`
tells each new session to run it. For a session that does not, the page
tells it. It finds the agent session in
the bay the entry came from, or in the item's bay when the entry records
none and the item has exactly one. The session can run Claude Code,
Antigravity (`agy`) or Codex: the one in the surface named `agent`, else the
one surface that runs Claude, else the one surface that runs another of
them. The page types one line into
it, such as `docket: restart q1 was answered on the status page. Run
docket show restart and act on it.` The line never carries the answer;
the session reads that from docket. A busy session queues the line. The
page types nothing, and says so at its foot, when the entry records no
bay and its item has no single bay, when the bay has no agent session, when the session waits on a
prompt such as a permission question, or when its input box holds text
you typed. A dim suggestion in the input box is not typed text; typing
replaces it. Antigravity draws its suggestion in grey, not dim, and the page
takes that for typed text. The line is pasted, and the page presses Enter only
when the input box then shows that line and nothing else. In all these cases
the answer waits in docket for the session to read.

When you typed at the same moment, the line can stay in the input box unsent.
The page then says `the line is still in its input box; send it or clear it
there`. Do that, because the session is told of no later answer while its box
holds text. For a later answer the page says that the box still holds an earlier
line. bay never clears the box. When a prompt opened in place of the box,
or the pane cannot be read, the page says that what became of the line is not
known; look at the session. It says the same when the box shows
`[Pasted text #1]`, because that can be a paste of yours. Claude shows a long
message of `bay docket tell` in that form too. For a message of 400 characters
or more, bay takes the form for its own line when nothing else is in the box,
and presses Enter. When docket does not
say in time whether the session follows the item, the page types nothing and
says that it is not known.

The page names the session by its bay, and also by its surface when several
surfaces of the bay run an agent, such as `told the session in bay/b9 (surface
agent)`. Telling a session can take a few seconds. The keys work meanwhile, and
the page shows the outcome when it is known and you are not typing a line. Several
answers are told one after another, in the order you gave them. A page that you
leave or close in that time still finishes telling. When the session was not
told, or that is not known, and the page could no longer show it, a page that is
open then or opens next shows it once, with the time, for up to a day.

#### An area's session

An area, and the desk, can have an agent session of its own, which you
talk to about the items beneath it. Its role is written in
`~/.config/agent-instructions/area-session.md`. The session is the agent
in the area's primary bay; the desk's is the desk window. Under the mark,
an area's page and the desk's page show one line for the session and,
when there are any, the number of reports from items that it has not yet
handled:

    area session: waiting, active 4m ago
    3 reports

`bay docket tell <area> "<text>"` gives the session a message. Docket runs
it for a report when the area has `--start-on-report on`. It never closes a
session:

- when Claude runs in a pane of the area's bay (in a surface of any
  type, or a pane split by hand), the message is typed into it, as an
  answer's line is. It is not typed into an input box that holds your
  text, a pane in tmux's copy mode, input in any vim mode but insert
  mode, or a session showing a question. When several panes run Claude,
  the one in the surface named `agent` gets it;
- when none runs, a session is started with the message: an agent in
  the area's bay, or a new bay in the dock `bay start` would offer;
- the desk is told when its window exists, and started when it does not;
- when bay cannot tell whether the area has a session (a pane that is
  not live, or another agent such as Codex), nothing is told or started.

An old session is told like any other; the page shows how long ago it was
last active. To start afresh instead, close the old session by hand (for
example `bay surface close agent --bay <bay>`), then tell it again.

A message that begins with `/` or `!` is refused, because the session
would run it as a command. So is a message with a control character or a
line break.

Messages to one area are given one at a time. When a `bay docket tell`
is stopped part-way, the next one for the area first checks whether that
message arrived, so a message is not given twice. Under the session's line
the page shows what came of the last message, such as `message of 10:42:
told the session in bay/b12`, or `message of 10:42 may not have arrived:
...`. The second is also what it shows when the message is still in the
session's input box, or when the pane cannot be read after Enter is pressed.
Running the command again with the same `--id` then gives nothing. Look at the
session first; when it does not have the message, give it again with a new
`--id`. The page also counts other messages of the last day that were not
delivered; they are listed in `~/.local/share/bay/area-tell/<area>.log`.
While the role file is missing, `bay docket tell` sends nothing and says
where the draft is.

Items tell their area about something that needs it with `docket report
<item> "<text>"`; the area's session reads them with `docket reports
<area>`. `docket set <area> --start-on-report on` makes each report run
`bay docket tell` for the area, so that a session starts; it is off by
default.

`bay docket status <item>` shows the same page in any terminal, and prints
it when its output is not a terminal. `bay docket round <number>` does the
same for the page of a headless round.

The page of a closed item with a bay left says what the bay holds now. To
find that, bay asks git and GitHub, which takes seconds. The page is drawn
at once, with "looking in the bay…" for each such bay, and is drawn again
when the answer comes. It looks again every 2 minutes, and shows the last
answer meanwhile. A printed page waits for the answer.

`bay docket check [dock/bay...]` compares what each bay's agent session says
with the docket entries for that bay, and reports where they differ. It
reports three kinds of difference: a question the agent's latest reply asks
the person that docket does not record, an open entry that the person
answered in the session, and an open entry the session shows no longer needs
an answer. Each finding quotes the session. The comparison is made by the
model of the `describe` command, so a finding can be wrong; read the quotation
before acting on it. The command never changes docket. With no bays named it
checks every bay that has entries or works on an open item. It reads the
transcripts of every Claude login (`~/.claude`, `~/.claude2` and so on). It
keeps its reports in `docket-check/` in bay's data directory, and a bay whose
session and entries are unchanged is not asked again. `--show` prints the kept
reports without checking, and `--force` checks again.

`bay docket running` lists every agent session in a tmux pane and every
headless round that runs or waits for its turn: its docket item, its dock and tab, its
program, its login, the computer it runs on, its state, and how long it has
had that state. The state is what Claude says of its session: `busy`, `idle`,
`waiting` for a person, or `shell`, which is idle while a command it started
runs. Codex and Antigravity do not say it, so their state is `running`, with
no time. What has no item comes last. `--json` prints an array. In the docket
view, `w` in the list shows only the items with one of these.

`bay docket unattended` lists the front items that nobody moves next, and how
long nothing has happened on each. An item is not listed while an agent works
in one of its bays, while it has an open question or trial for you, while a
report it sent waits for its area, or while it is held. A hold that names no
item and no date counts for seven days. Areas are not listed. `--json` prints
the list for other programs.

While the monitor runs, an item that has been unattended for four hours is
reported to the area above it, and to the desk when there is no area. The
area's session is told, or one is started. It continues the item, holds it,
pauses it or closes it. An item is reported once: it is not reported again
until something changes on it.

The monitor looks every ten minutes, and tells or starts one session each
time. It starts one only when the `gate` command of the `[recover]` section
lets it, a Claude login is known to be less than 90% used, and fewer than 3
of the sessions that it started in the last 4 hours still run. Until then the
items of that area are not reported, and a later look tries again. Once the
area has waited for 4 hours, its items are reported and no session is
started for them then. An area whose session bay cannot look up, for example because two
sessions run in its bay, waits in the same way. An area that was set to
`docket set <area> --start-on-report off` gets the reports, and no session is
started for it. `attend = false` in the `[docket]` section of the config turns
the reports off.

Each look also stops the session of an area that has had nothing to do for 30
minutes. Its pane stays open with a shell. A message to the area starts the
session again at once. The monitor starts it, within about ten minutes, for a
report to the area, an answer from you, or another change that `docket follow`
would have told it. An area with `--start-on-report off` is not started for a
report. For these it waits until the machine has room and a login has quota,
and it gives up after three starts that failed; a message still starts the
session. These starts do not count towards the 3 sessions above. The session starts in the same pane, with the same conversation
within an hour of its last turn, and from the area's record after that. When
something runs in that pane's shell, or the pane was closed, the session starts
in a new pane, and you go on typing where you were. If you start Claude in
that pane yourself, it is the area's session from then on, and bay does not
tell it what came in before; `docket show <area>` and
`docket reports <area>` do.

A session goes on while a terminal shows its window, also on the right side of
the docket view, while text waits in its input box, while it shows a question, while it is stopped at a usage limit, and while a command it
started, other than `docket follow`, or a headless round in its bay runs. It
also goes on when an agent that it started inside itself wrote something in the last 30 minutes. A timer inside the
session, such as a scheduled wake-up, does not keep it running and is lost.
Only the session in the pane named `agent` is stopped.
With a tmux too old to say whether a program takes pasted text, such as 3.4,
bay cannot tell whether text waits in the input box, and stops no session.
`docket set <area> --keep-running on` keeps the session of an area running.
The desk's session is never stopped. `stop_leads = false` in the `[docket]`
section of the config turns this off.

Each look also runs `docket end-holds`, which ends the holds whose date has
come, also when the reports are off. What fails or waits is written to
`~/.local/share/bay/logs/attend.log`.

`bay docket priority <item>` prints what says how important an item's work
is: its level, its place among the open items beside it, its share of the
machine, and the items above it. `docket priority <item>` runs it. A share is
a weight beside the other shares, set with `docket set <area> --share 20`.
Only an area can be given one. An item uses the share of the nearest item
above that has one. `--json` prints the same for other programs.

The bay window is not moved. It stays in its dock's tmux session, and it is
also linked into the view's own tmux session while it is shown. tmux lets
one window belong to two sessions, and each session has its own current
window. Choosing an item therefore does not change which window its dock's
session shows, and the dock's tabs do not appear in the view. The window is
the same window in both places: what you type on the right side reaches it,
and it takes the size of the right side while it is shown there.

Bay's keys and commands work on the right side as they do in the dock. Bay
finds the dock from the window, so a command run in a bay window acts on
that window's dock whichever session shows it.

tmux's prefix key works on the right side too, with your own prefix
bindings, except those that act on a session or a client: detaching,
switching or choosing sessions, renaming the session, making or moving
windows, and going to another window (`n`, `p`, `l` and the digits in
tmux's own bindings). Those would act on the view's own sessions, or show
a window other than the row's, so on the right side they show a message
instead. The view copies your prefix keys each time `bay docket view`
starts.

The mouse works on the right side as in any tmux pane, with your own mouse
bindings: a click selects the pane under it, and drags and the wheel act as
they do elsewhere. The view copies these bindings from tmux's root table
when it starts, and leaves out those that act on a session or a client.

Bay manages its docks' sessions and windows itself. It does not handle
tmux sessions made by hand to share a dock's windows (`tmux new-session
-t`): bay's window commands act on the dock's own session.

Press `?` in the list for the help: a popup that begins with the six marks,
then lists every key, your bookmarks and the other marks; `q`,
`Esc` or `Enter` closes it. Keys in the list:

| Key | Action |
|-----|--------|
| `j` / `k` | Move down / up one row; the right side shows the row the cursor is on |
| `n` / `p` | With no search set: move to the next / previous row with the same parent, passing over everything inside the rows skipped, folded or not. Areas are siblings of each other, and so are the headless rounds of one item and the rows of the hotlist. At the first or last sibling the cursor stays and a notice says so, as `last under docket`; there is no wrap. With a search set: go to the next / previous match |
| `J` / `K` | Move down / up ten rows |
| `r` | Move to the next row that needs you (`▶`), from the last row to the first. On an item that lists its bays, the stop is the row of the bay that waits. An area or the desk is a stop when it needs you on its own account, as with a question of its own |
| `Z` | Move to the next item that shows an age (`▁` `▃` `▅` `▇`), or folded area with one in it, from the last row to the first |
| `g` / `G` | Go to the first / last row |
| `Enter` | Move to the right side. On an area, the right side shows the area's own bay, or else its status page |
| `Space` | Fold or unfold the area under the cursor |
| `u` | Unfold every area; `u` again puts the folds back as they were, dropping folds made in between. The areas above the cursor's row stay unfolded |
| `/` | Search the names and titles of items and areas in the levels shown, folded areas included. The cursor moves to the first match as you type and the right side stays as it is. `Enter` keeps the search, shows the cursor's row and makes `n` / `p` go between matches; `Esc` while typing puts the cursor and the folds back. A match in a folded area unfolds it. The line at the foot shows `/text 2 of 5`, and how many more matches the levels not shown hold. `n` and `p` wrap at the ends and say so. Matches are highlighted, a match in a title on the title line. `Esc` clears the search |
| `F` | Filter the list by name, title or bay in the levels shown; an area that matches lists all its items. The right side stays as it is while you type. `Enter` keeps the filter and shows the cursor's row. `Esc` clears the filter and returns the cursor to the row the right side shows |
| `>` / `<` | `>` pauses a front item, and makes a paused item an idea (docket refuses an idea that has a bay or an open question); it moves an item on `back` to paused and one on `shelved` to idea. `<` brings an item on any other level to the front. An item that leaves the levels shown leaves the list |
| `x` | Close the item or area under the cursor: the lines above the foot name its bays and what goes. `f` closes it as finished, or `d` asks for the reason it is dropped and Enter closes it; its bays are closed afterwards (see [Closing a docket item](#closing-a-docket-item)). `F` and `D` do the same and keep the bays. Esc gives up. When questions or trials are open, the right side lists each in full and `y` closes the item and withdraws them as ignored. On a half-closed item (`⊡`), `x` names what closing its bays now would lose, and `y` closes them. An item or area with open items under it is not closed, at any depth and including items at levels not shown. An open area is listed whenever its own level is shown, whatever is beneath it; one with no open items at any level is drawn dim and marked `(empty)`, and can be closed. To close one tab of an item, show it and press `Option+W`. To take a bay that no longer exists off its item, run `docket site <item> bay <dock>/<bay> --remove` |
| `c` | List, in their places, the items closed in the last 14 days, dim and with the date and outcome, or stop listing them. The levels shown do not change. `/` and `F` look in what is listed |
| `R` | On a closed or half-closed item: reopen it, at the level it had. Each closed item above it is opened too, at the front. A reopened item has no bay unless one was left |
| `N` | On a closed or half-closed item: type a line to make a follow-up item beside it. Each is linked to the other |
| `S` | Start a session for the item or area under the cursor, as `bay start` does. The prompt names the dock: `y` starts there, `Tab` names the next dock, any other key cancels. With no dock to offer, `Tab` chooses one first. When the item's last closed bay left a branch that is not merged, `m` starts on main and `b` on the branch, in place of `y`. Refused with the reason on a closed item and on the desk. On an item that has a primary bay it asks for a second session instead: type a role, or press `Tab` for implementer, review or helper, and press `Enter`. Then `y` starts it, `e` edits its opening in a popup (a file left empty gives it up), `Tab` names the next dock, and any other key cancels. The dock offered first is the primary bay's. The prompt names the item's bays that already have the role. The editor is `$VISUAL`, `$EDITOR` or vi; one with a window of its own is replaced by vi. The list goes on working while the bay is made, and then shows its window on the right if the cursor is still on the row. After a second session the right side shows its tab |
| `i` | Open the line that makes an item, as `Option+c` does |
| `C` | Carry on a session that is out of quota under another login, as `bay sf carry-on` does: a copy of its conversation opens in a new pane beside it, where Claude asks you to confirm. It takes the first such session in the item's bays. Press it again for the next |
| `*` | Pin the row under the cursor at the end of the hotlist's pinned rows, or take it off. Pinning an item that has a reminder takes the reminder away. The hotlist holds at most nine rows, each an item or an area. The row stays in its area, which shows the row's number at its end as `*1`. The hotlist shows its rows whatever the levels, the filter and the folds show; only `w` hides some. The cursor stays on its row when it adds; after `*` takes off the row the cursor is on in the hotlist, it goes to the row that takes its place, or the one above when it was the last, or to the desk when none is left. The hotlist is kept in `items/_root/hotlist.json` in docket's folder. A row whose item `docket rename` renames stays in the hotlist under the new name |
| `1` to `9` | Go to that pinned row of the hotlist, and unfold the hotlist when it is folded. Numbers are positions, so they close up when a row leaves |
| `d` | On a row with a reminder (`↺`), in the hotlist or in the tree, dismiss the reminder. It comes back when an agent's turn in the item's bay ends again. Dismissals are kept in `items/_root/reminders-dismissed.json` in docket's folder |
| `Enter`, `Space` on the hotlist's rows | On the hotlist's own row, fold or unfold the hotlist. On its `+N more` row, list every reminder, or only the first three |
| `o` | On a row of the hotlist, go to the same row in its area. The row is brought into the list as a jump to a mark brings it: its areas are unfolded, its level is shown, the filter is cleared, as needed. When the row is an area, it is unfolded too, so its items are listed below the cursor. On a row in an area that is in the hotlist, go to its row in the hotlist. On any other row, `o` shows a notice. `''` goes back to the row `o` left |
| `[` and `]` | On a pinned row of the hotlist, move the row up or down. On the hotlist's own row, move the whole section past the row above or below it at the top of the tree; its place is kept in `items/_root/hotlist-place.json` in docket's folder. Reminders keep the order of how long they have waited. On any other row, move the item up or down among the shown items under the same parent, by running `docket set <item> --before <sibling>` or `--after <sibling>`; an item does not move to another parent |
| `m` then a letter | Mark the row under the cursor with that letter. The mark is drawn at the end of the row as `'a`. On the row that has the mark, `m` and the letter take it off. `m` and a digit is refused with a notice: only `*` changes the hotlist. Marks are kept when the view is closed. A mark is forgotten when its item is closed or deleted. When `docket rename` renames its item, the mark moves to the new name. The `?` screen lists the marks that are set, above its legend |
| `'` then a letter | Go to the row with that mark. A row that is not in the list is brought in with the smallest change that does it: its areas are unfolded, its level is shown, the filter is cleared. `'` and a digit goes to that row of the hotlist, as the digit does. `''` goes back to the row the last jump left |
| `a` | Show more levels: front, then front + paused + back, then every level, ideas and shelved too |
| `w` | Show only the items with a running agent session or a headless round that runs or waits for its turn, with the areas they are in. `w` again shows all. The line at the foot shows `(running)`. The items are shown at every level and in folded areas too, and the hotlist holds only those of its rows that run. `bay docket running` prints the sessions and rounds. A session that starts or ends shows within half a minute. When what runs on the item under the cursor ends, the item stays in the list until the cursor leaves it. `F` and `/` look in what is listed. A jump to an item that is not listed, as with `'`, shows all again |
| `s` | Switch the right side between each row's window and its status page. The choice stays as you move through the list. A row with no window always shows its status page |
| `b` | Collapse the list to a narrow strip |
| `=` | Give the list its first width again |
| Click | Go to the row. On the `⌄` or `›` before an area's name or before the word `hotlist`, fold or unfold it and leave the cursor where it is; when the cursor's row is folded away, the cursor goes to the area. On `«` in the line at the foot, collapse the list; on `»` in the same place, or anywhere on the collapsed strip, expand it |
| Double click | On an area's name or the word `hotlist`, go to the row and fold or unfold it. On the hotlist's `+N more` row, list every reminder, or only the first three. On the `⌄` or `›`, the first press folds or unfolds and the second does nothing. The two presses come within half a second. `Space` folds and unfolds from the keyboard |
| Drag | On the line between the panes, change the list's width. Expanding a collapsed list gives it the width it had. A double click on that line gives the first width again. The width is saved, and the list starts at it the next time the view starts |
| Wheel | Scroll the list. The cursor stays on its row, which can go out of sight; the next key brings it back |
| `,` / `.` | Go back / forward through the rows that jumps left, as `Ctrl+o` and `Ctrl+i` do in vim. A jump is a move by `-`, `!`, `'`, a digit, `o`, `r`, `Z`, or a search (`/`, `n`, `p`). The list keeps the last thirty such rows, each once, at the place of the last jump that left it. The first step back adds the row you are on, so `.` returns to it. A row whose item has been closed is passed over. `''` still switches between the last two rows |
| `-` | Go to the row's parent: from a headless round to its item, from an item or an area to the item or area it is under, and from a row at the top of the tree to the desk. A row of the hotlist goes to what holds its item in the tree. A parent that is not in the list is brought in as a jump to a mark brings a row in. `''` goes back to the row you left |
| `!` | Go to the desk's row and show the status page for the whole tree, whatever the right side was showing. `!` again returns the cursor to the row it left and the right side to what it showed, a window or a page. `''` returns too. Moving the cursor off the desk's row ends it |
| `?` | Show the help |
| `Q` | Leave the view: go back to the tmux session you came from, or detach when you opened the view from outside tmux. The view keeps running. `q` does nothing but say so |

Keys from either side of the `_docket` session:

| Key | Action |
|-----|--------|
| `Option+j` / `Option+k` | Go to the next / previous row, as `j` and `k` do in the list. The keyboard stays where it is |
| `Option+h` / `Option+l` | Go to the previous / next tab of the item shown. From a status page, go to the tab that was shown last. At the first or last tab the tab stays, and a notice says so. The keyboard stays where it is |
| `Option+H` / `Option+L` | Move the keyboard to the list / to the right side |
| `Option+J` / `Option+K` | Move the keyboard to the pane below / above on the right side, wherever it was |
| `Option+r` | Move to the next row that needs you, as `r` does |
| `Option+g` | Move to the list and start a search, as `/` does |
| `Option+N` / `Option+P` | Move to the next / previous item or bay, as `n` and `p` do |
| `Option+Space` | Fold or unfold the area under the cursor |
| `Option+?` | Switch between the window and the status page, as `s` does. In this session it replaces bay's description popup |
| `Option+-` | Go to the row's parent, as `-` does |
| `Option+,` / `Option+.` | Go back / forward through the jumps, as `,` and `.` do |
| `Option+!` | Go to the status page for the whole tree, or back from it, as `!` does |
| `Option+B` | Collapse or expand the list |
| `Option+'` and a letter | Go to a mark, or with a digit to that row of the hotlist, as `'` does; `Option+'` then `'` returns to the row the last jump left |
| `Option+M` and a letter | Mark the row the right side shows, as `m` does; the same mark again takes it off |
| `Option+1` to `Option+9` | Go to that row of the hotlist, as `1` to `9` do |
| `Option+d` | Move between the list and the right side |
| `Option+D` | Leave the view, as `Q` does |

The keys that move the cursor, fold, or use marks from either side work
while the list is collapsed and while a pane of the view is zoomed. When the list cannot be
seen, the row's name is shown for three seconds on the bottom row of the terminal.

`Option+o` opens a popup that lists the agents, each with its letter, and
waits for a key:

| Key | Action |
|-----|--------|
| An agent's letter | That agent in a new pane of the bay shown. It reads the bay's docket item, as with `Option+a` |
| The capital of the letter | The same agent in a new pane, blank, as with `Option+A` |
| `/` | Every agent, the ones used last first, with a filter. The one you choose reads the bay's docket item |
| `b`, then a letter | A new bay with that agent |
| `h`, then a letter, `Enter`, `s` or `e` | The dock's main checkout: that agent, the checkout, a shell or an editor |
| `Escape` | Close the popup |

The default agent comes first. Beside each name is the program that the agent
runs. "The program's own model" marks an agent with no model named, such as
`claude`: the program uses the model it is set to use. The last column says when the logins of an
agent's program are nearly out of quota, or have no reading. The letters come
from the config: [Letters for agents](#letters-for-agents). When an agent has
the letter `b`, `h`, `s` or `e`, the letter chooses that agent.

When an agent cannot be given the bay's docket item, because docket does not
have it or the agent takes no first instruction, the popup says so after the
agent opens, and waits for a key. When bay stopped the lead of the item, a
letter opens nothing, and the popup says to press `Option+a`, which starts that
session again.

`Option+c`, and `i` in the list, open a popup with one line that makes a
docket item. Type what the work is and press `Enter`.

| Key | Action |
|-----|--------|
| `Enter` | Make the item |
| `Tab` | Change what is made: `start` (an item with an agent in a new worktree), `note` (an item that waits), `idea`, or `area` |
| `Shift+Tab` | Search the open items for another place in the tree |
| `Option+o`, then a letter | Choose the agent that starts |
| `Escape` | Close the popup; nothing is made |

The first place offered is the nearest open area at or above the item shown.
On the desk it is the top of the tree. When there is no area, the item goes
under `inbox`. The popup says which agent starts, and in which repository:
the area's usual ones, as for `bay docket new --start`. When no repository is
known for the place, `Enter` asks for one first. With no text, `start`
makes an item named `untitled-1`, or the next such name, and its agent gets
no instruction. Pasted text can have several lines: the first is the title,
and all of them are the item's Purpose.

Bay's other `Option` keys, such as `Option+s` and `Option+a`, act on the
bay shown on the right: the view binds them again to run from that bay's
folder. With no bay shown they do nothing. `Option+p`, bay's command palette, is not offered in the view;
it shows the notice "not in the docket view". Every other key goes to the
window on the right, including the tmux prefix. The `_docket` session has its own key table and no prefix; no other
session's keys or options are changed.

The command reads docket's files (`$DOCKET_STATE`, default
`~/.local/share/docket`) and bay's manifest. It changes docket's items in
these cases: `>` and `<` change the level of the item under the cursor by
running `docket set`, `[` and `]` move it among its siblings the same way,
`x` closes it by running `docket close`, `R` reopens it with
`docket reopen`, `N` makes a follow-up with `docket capture`,
`docket link` and `docket log`, and the keys of a status page
dismiss or reverse a decision, answer a trial and clear an alert by running
`docket dismiss`, `docket reverse`, `docket answer` and `docket clear`. `S` starts a session by running
`bay start`, which records the new bay on the item. It keeps the marks and the hotlist in
the root item's folder, as `items/_root/marks.json` and
`items/_root/hotlist.json` in docket's folder. It reads the older
`view-marks.json` and `view-hotlist.json` when those are missing, and
removes them when it saves. It keeps the list's width in
`docket-view-width.json` in bay's data folder. The row the right side
shows is kept in `docket-view-row.json` in bay's data folder, so that a
list that starts again puts its cursor back on that row; a row whose
level the list does not show as it starts is brought in. The same file
keeps the areas that are folded, so that a list that starts again folds
them again; an area above the row it returns to is unfolded. It writes
nothing else.

### Infrastructure

```
bay setup                                   # first-time setup
bay recover                                 # reconstruct all state after reboot
                                            # (inside a dock: that dock only)
bay doctor                                  # health checks
bay backup                                  # copy bay's state to the [backup] repository now
bay backup --dry-run                        # list what a copy would hold
bay backup init                             # make the [backup] repository
bay backup status [--snapshots]             # when copies were last made
bay backup restore [--repository R] [--password-command C] [--snapshot ID] [--force]
                                            # put a copy back on a new machine
bay quota [--refresh] [--json]              # each login's quota usage across programs, and what bay would choose
bay quota plan [--threshold 90] [--json] [--notify]  # priority-ordered migration and pause plan grouped by area
bay quota statusline                        # Claude's status line command: save the usage it reports
bay running save                            # save a list of what runs in each pane now
bay running show [--all] [--json]           # show the newest saved list
bay monitor start|stop|status               # manage background monitor
bay prepare [id]                            # show a bay's prepare steps and their status
bay prepare [id] --wait [--timeout 5m]      # wait until the steps finish
bay prepare [id] --log | --follow           # print today's prepare log / follow a running one
bay prepare [id] --retry | --kill           # retry failed steps / stop running ones
bay completion bash|zsh|fish                # generate completion script
bay version                                 # show version + commit
```

Prepare steps are setup commands, such as installing dependencies, that
bay runs in the background when it creates a bay. A repository defines
them in `[[bay_prepare]]` blocks in a `.bay.toml` file at its root. Bay
reads that file only when `trust_repo_bay_toml = true` is set in bay's
config, at the top level or under `[repositories.<name>]`. A dock can define
its own steps under `[[repositories.<name>.bay_prepare]]` in bay's config.
`docs/design/prepare.md` describes the fields.

## Keybindings

Bay installs tmux keybindings using the Option (Meta) key. No tmux
prefix required — just press the key combo directly.

### Navigation

| Key | Action |
|-----|--------|
| `Option+h` / `Option+l` | Previous / next window (tmux-native) |
| `Option+j` / `Option+k` | Select pane down / up (tmux-native) |
| `Option+H` / `Option+L` | Select pane left / right (tmux-native) |
| `Option+J` / `Option+K` | Select pane down / up (mirrors `j`/`k`) |
| `Option+g` | Bay picker (popup) |
| `Option+r` | Jump to next waiting bay in dock (agent needs attention) |

### Creation (lowercase = split pane, Shift = new window)

| Key | Action |
|-----|--------|
| `Option+s` / `Option+S` | Shell pane / shell window |
| `Option+a` / `Option+A` | Agent pane that reads the bay's docket item / blank agent pane |
| `Option+e` / `Option+E` | Editor on the bay / on all worktrees of its docket item |
| `Option+c` / `Option+C` | Create bay in current dock (Shift adds the dock's default agent). In the docket view, `Option+c` makes a docket item |

### Utility

| Key | Action |
|-----|--------|
| `Option+w` | Close current pane/surface (press twice when it is the last surface in a bay) |
| `Option+W` | Close the current bay. When it would lose nothing, the first press asks for a second, and a press within 0.7 seconds of that message does nothing. When it holds something, or that was not checked within 3 seconds, the key opens a popup that asks as `bay close` does at a terminal; the popup refuses a question taller than itself and names the command to run in a terminal |
| `Option+z` | Restore the most recently closed surface or bay (undo-close) |
| `Option+/` | Flash current bay (label — first line of description — branch — PR#N) |
| `Option+?` | Popup with full bay description (including body) |
| `Option+p` | Command palette (Tab inside to flip window/pane mode) |

### Agent chord (`Option+o`)

This is `Option+o` in a dock's own tmux session. In the docket view it opens
a popup: [The docket view](#the-docket-view).

`Option+o` opens a tmux key-table for agent shortcuts and home
checkout actions. Each chord shows a 2-second toast reminding you of
the letters.

| Chord | Action |
|-------|--------|
| `Option+o c` / `Option+o C` | Claude in current bay (pane / window) |
| `Option+o x` / `Option+o X` | Codex in current bay (pane / window) |
| `Option+o g` / `Option+o G` | Antigravity in current bay (pane / window) |
| `Option+o f` / `Option+o F` | Fable in current bay (pane / window) |
| `Option+o o` / `Option+o O` | Opus (1M) in current bay (pane / window) |
| `Option+o b c` | New bay in current dock with Claude |
| `Option+o b x` | New bay in current dock with Codex |
| `Option+o b g` | New bay in current dock with Antigravity |
| `Option+o b f` | New bay in current dock with Fable |
| `Option+o b o` | New bay in current dock with Opus (1M) |
| `Option+o h Enter` | Focus/create home shell (`bay home`) |
| `Option+o h s` | Home shell (`bay shell --bay home`) |
| `Option+o h e` | Home editor (`bay edit --bay home`) |
| `Option+o h c` | Claude in home |
| `Option+o h x` | Codex in home |
| `Option+o h g` | Antigravity in home |
| `Option+o h f` | Fable in home |
| `Option+o h o` | Opus (1M) in home |

The fable/opus chords launch the built-in model profiles; redefining
or disabling those profiles in config changes (or breaks) what the
chords run, so re-point the binding if you repurpose the name.

### Pattern

Navigation is vim-flavored hjkl. `Option+h/l` cycle windows left/right
(tabs are horizontal in the status bar); `Option+j/k` select panes
down/up (most splits stack vertically). `Option+Shift+H/L` handle the
less-common horizontal pane axis; `Option+Shift+J/K` mirror `j/k` so
a sequence like H-J-L keeps the Shift held the whole time. For
creation keys, lowercase opens a split pane in the current window and
Shift opens a new window. The bay picker (`Option+g`) is usually the fastest way to
jump across bays — fuzzy-match by name or description.

### Where the keys are live

Bay's command keys fire only in the tmux sessions bay manages — the
dock sessions it created and tagged with the `@bay-session-id` session
option. In any other session they do nothing: the keystroke is handed
to whatever is running in the pane, exactly as if the key were
unbound. So a tmux session of your own — including one that *links in*
bay windows as views — keeps its keys to itself, and `Option+W` can't
force-close a bay from a terminal that has nothing to do with bay.

Do not set that option yourself. Bay also reads it to know its own sessions,
and while it is set on a window, a pane, the server or for all sessions or
windows, bay can be unable to tell. It then leaves the records of closed panes
in place. `bay doctor` and the monitor's log say so.

The navigation keys are the deliberate exception. `Option+h/l`,
`Option+j/k` and `Option+Shift+H/J/K/L` are plain tmux window and pane
movement, useful anywhere and harmless in a session bay doesn't own,
so they stay bound in every session.

Inside a dock nothing changes: every key, chord, popup and hint
behaves as it always has, and so do your own bindings on other keys.

Two consequences worth knowing:

- **A key bay owns is bay's, in scope or out.** If you had a personal
  binding on `Option+c` earlier in `~/.tmux.conf`, bay's block replaces
  it; outside a bay session `Option+c` reaches the application rather
  than reviving your binding. Scoping keeps bay's *command* out of your
  other sessions; it does not hand the key back. Your options, in full:
  - Rebind the key *after* bay's block. Yours wins everywhere — which
    includes inside docks, so you give up bay's command on that key.
  - Keep both, by writing the same test bay uses into your own line
    after bay's block:

    ```
    bind -n M-c if -F '#{@bay-session-id}' { run-shell 'bay new -q || true' } { <your command> }
    ```

  - Keep bay's command but leave it bound in every session: pin the
    unscoped line with `# bay-keep:` (below).
- **The scoping follows the session, not the window.** The same bay
  window viewed through its own dock runs bay's keys; viewed through a
  session bay doesn't manage, it doesn't.

If bay's keys stop working inside a dock, its tmux session has most
likely lost the marker — something other than bay recreated it. `bay
doctor` reports that, and `bay recover` re-tags the session.

### Installing and updating

`bay setup` installs all keybindings in `~/.tmux.conf`. It detects
conflicts with existing bindings and prompts before overwriting. Run
`bay doctor` to check if keybindings are current.

When bay ships a canonical change (e.g. flipping `M-s` from window to
pane, or confining the command keys to bay-managed sessions), `bay
setup` on re-run detects keys whose binding has drifted from canonical
and prompts to update them in place. A block installed before bay
scoped its keys shows up here: the commands are right, but they fire
in every tmux session. Only lines bay wrote itself are offered — a key
whose command you changed is left as it is. Opt out per-key by adding
`# bay-keep: M-s` to the bay block — bay will stop asking about that
key, and `bay doctor` will stop reporting it as out of date. That is
also how you keep a bay command bound globally on purpose: leave the
unscoped line in place and pin it. Chord sub-table bindings use a
`table:key` form, e.g.
`# bay-keep: bay-agent:c bay-agent-bay:x bay-home:Enter`.

The agent menu's hints (`M-o`, `M-o b` and `M-o h`) are written with
`display-message -C`, which keeps the panes drawn while a hint shows.
That flag needs tmux 3.6, and an older tmux rejects a line that holds it.
`bay setup` therefore leaves it out when the installed tmux is older. Run
setup again after upgrading tmux, or where a `~/.tmux.conf` is shared with
a machine whose tmux is older; it offers to change the three lines.

After writing changes, `bay setup` offers to reload `~/.tmux.conf` in
the running tmux server (`tmux source-file ~/.tmux.conf`) so updated
bindings take effect immediately. The prompt only appears when a tmux
server is running and the run actually changed active bindings.

## Command palette

`Option+p` opens the command palette in a tmux popup: a
fuzzy-searchable list of bay's commands. A command that has a hotkey
shows it in the right-hand column, so the palette doubles as a
cheat-sheet.

- **Filtering**: type to narrow the list (substring match on titles).
  The section grouping collapses to a single flat list while a filter
  is active.
- **Recents**: the top "Recent" section shows the most recently used
  command as slot 1 (for `M-p, Enter = redo last`), followed by the
  most frequently used commands from the last ~20 invocations.
- **Mode toggle**: entries that create a surface respect the Mode
  shown in the footer. The palette starts in **pane** mode (split the
  current window); press `Tab` to flip to **window** mode (new tmux
  window).
- **Parametric entries** end in `...`: they chain to a sub-picker
  (e.g., "New agent..." → pick agent type) or a text prompt
  (e.g., "Rename bay..." prefilled with the current name).
- **Scope**: entries that require a bay are hidden when you
  open the palette outside one; same for dock-scoped entries.
- **Home actions**: "Go to home", "Home shell", "Home editor",
  "Home agent", and "Home agent..." are dock-scoped. They work from
  dock surfaces even when there is no current bay and home has not
  been materialized yet.

Every command in the palette can also be run directly from the
shell — the palette is not a new surface, just a discovery and
launcher layer.

## Editor integration

`bay edit` opens your editor on the bay's root directory. Use
the editor's own file browser to navigate within the project. To edit
individual files, open a shell and launch your editor from there.

```
bay edit                    # current bay (default)
bay edit b1                 # specific bay
bay edit --bay home         # dock checkout
bay edit --editor vim       # use a specific editor this time
bay edit --item             # all worktrees of the bay's docket item
bay edit --dock             # dock editor (all bays)
bay edit --window           # new window instead of split pane
```

`bay edit --item`, which `Option+E` uses, opens one editor on the worktrees of
every open bay of the docket item, in all docks. The item's own bay comes
first. A bay without an item opens alone. `Option+E` used to open the dock
editor; `bay setup` offers to change it in a tmux config that has the earlier
command.

**GUI editors** (Cursor, VS Code, Zed) launch and return — bay does
not track the editor window. Running `bay edit` again focuses the
existing window (these editors reuse the window for an already-open
directory), so `Option+e` works as both "launch" and "switch to."

**Terminal editors** (nvim, vim) run as tracked tmux surfaces,
splitting the current window by default. Use `--window` for a new tmux
window. When you quit the editor, the pane closes and the surface is
cleaned up automatically.

Editor resolution order: `--editor` flag, `default_editor` in config,
`$VISUAL`, `$EDITOR`, then probing for cursor/code/zed/nvim/vim.

Configure with:
```
bay config editor cursor    # save preference
bay config editor           # check current editor
```

## Monitoring

Bay runs a background monitor that provides two services:

### Waiting detection

Bay detects agents that need your attention through three mechanisms,
all unified into the `Option+r` ("next waiting") navigation:

**Bell-based.** Agents that send a terminal bell (`\a`) are detected via
tmux's `window_bell_flag`. For Claude Code, `bay setup` installs a
`PermissionRequest` hook that sends a bell when Claude asks for
permission.

**Turn-complete hooks.** When an agent finishes a response, you usually
want to know — not because it's blocked, but so you can review and move
on. `bay setup` installs hooks for any agent it finds on your PATH:

- Claude Code: `Stop` hook in `~/.claude/settings.json`, and a
  `UserPromptSubmit` hook that removes the mark when Claude receives a
  prompt.
- Antigravity: `Stop` hook in `~/.gemini/config/hooks.json`.
- Codex: `notify` entry in `~/.codex/config.toml`.

The hooks set `@bay-waiting=1` on the agent's tmux pane, without emitting
a terminal bell. Each agent pane has its own mark, so in a bay with two
agents, `bay sf go --next-waiting` and `Option+r` go to the one that
finished. A bay counts as waiting when any of its panes is. The mark is
removed when the pane comes into view: when you select the pane, change
to its window or its session while it is the window's current pane, or
kill the pane that was current, and when the docket view shows its
window. A change in a window that no client shows keeps the marks; a
control-mode client counts as showing its window. Selecting the pane that
is already current removes nothing, and tmux's `last-pane` has no hook,
so it does not remove a mark either. `bay setup` installs tmux hooks for
this in `~/.tmux.conf` (`session-window-changed`,
`client-session-changed`, `after-select-pane` and `after-kill-pane`, each
at index 90, so reloading the file replaces them), and brings the running
tmux server's hooks up to date. The hooks and the tmux hooks are bundled
behind a single setup prompt because they only work as a unit.

Setups before this one marked the agent's window. Running `bay setup`
again replaces those hooks. In bay's commands in the Claude and
Antigravity hooks and in the Codex `notify` entry, only the tmux call
changes, and anything you added around it stays. Bay's old
`after-select-window` line in `~/.tmux.conf` is replaced, and the running
tmux server loses that hook too. Only the exact lines bay has written are
replaced; hooks of your own stay, even when they change `@bay-waiting`. If
you commented one of bay's lines out, setup leaves the hooks off and says
so. If a hook of your own uses index 90 of one of these hooks, setup
leaves it, does not set bay's there, and says so. The hooks need tmux
3.1 or later; with an older tmux, setup leaves them off and says so.
Setup also lists any other line in `~/.tmux.conf` that sets a hook
changing `@bay-waiting`, so that an old line of bay's written differently
can be found and removed. A Codex `notify` entry of your own
is left as it is. Until setup runs again the old hooks keep working,
because a pane without a mark of its own reads its window's.

**Pattern-based (fallback).** The monitor watches agent panes by
capturing the last few lines of output, stripping ANSI codes, and
matching against regex patterns in
`~/.config/bay/waiting-patterns.txt`:

```
# Claude Code
Allow.*Deny
# Codex
\[Y/n\]
# Antigravity
Approve\? \(y/n
# Generic
\(y/n\)
Do you want to proceed
```

When you see a prompt the monitor does not catch, edit
`~/.config/bay/waiting-patterns.txt` and add a regex on its own line.
The monitor reloads patterns on every cycle (default 3s), so no
restart is needed.

### Merge detection

The monitor performs activity-gated `git fetch` for checkouts with recent
bay activity (within the last couple of hours). After fetching, it
checks if bay branches have been merged into main. When a merge is
detected:

- The bay's `merged` flag is set automatically.
- Status line shows a count of merged bays.
- `bay ls` and pickers highlight merged bays.
- Navigating to a merged bay shows a suggestion to close it.

No fetches happen for idle checkouts or bays without recent activity.

Once a PR has merged, you have two ways to move on. If you're done with
the bay, `bay close` it. If you want to reuse it for the next task, run
`bay tidy` — it returns the worktree to a clean detached HEAD at
`origin/<default>` and deletes the merged branch, the same base a fresh
bay starts from. Don't reach for `git checkout main` in a worktree: the
dock root already holds the default branch, so the checkout fails. `bay
tidy` sidesteps that by detaching at the remote ref, and it refuses to run
if the worktree is dirty or has unpushed/unmerged commits, so nothing is
lost.

### PR detection

PR numbers are detected automatically via `gh pr view` whenever a
bay has a branch but no PR recorded. The lookup happens on the
first display after creation (and again on each monitor cycle for
bays that haven't been checked yet). The result — including
"this branch has no PR" — is cached so the lookup runs at most once
per bay.

### Managing the monitor

```
bay monitor status          # check if running and current
bay monitor status --verbose # show version, binary, heartbeat details
bay monitor status --json    # machine-readable monitor health
bay monitor start           # start background monitor
bay monitor stop            # stop monitor
```

The monitor is started automatically by `bay recover`. You rarely need
to manage it directly. When running, status reports whether the monitor
is `current`, `stale`, `unknown`, or running from a different `bay`
executable path. A stale or unknown monitor can be restarted with
`bay monitor stop` followed by `bay monitor start`. If the monitor's
heartbeat is old but the version and binary match, status still reports
`current` and includes a heartbeat warning.

`bay monitor stop` waits up to 10 seconds for the monitor to exit, so a
`bay monitor start` that follows it starts a new monitor. A monitor that
is stopping begins no further bay in a cleanup pass. It does not wait
for the checks of a bay, which can ask the remote and GitHub; the next
monitor makes them again. A fetch left from those checks can clash with
one of the next monitor, which then records an error as the reason the bay
is kept; a later pass clears it. The monitor does wait for a close of a
bay that has begun to run to its end, and for the reason a bay is kept to
be written. The close looks at the bay again just before the removal is
recorded, and a stop seen there leaves the bay in place. When that takes
more than 10 seconds, `stop` reports that the monitor has not exited, and
the monitor keeps `monitor.pid` until it does exit. Running
`bay monitor stop` again ends it at once. A later cleanup pass finishes
a removal cut short this way.

Only one monitor runs at a time. A running monitor holds a lock on
`monitor.lock`, next to `monitor.pid`, and bay decides whether a monitor
runs by that lock. `bay monitor start` reports a monitor that is already
running and starts no other. A monitor started while another is exiting
waits up to 10 seconds for it, then exits if it is still there. A
monitor started by an earlier bay, which takes no lock, is seen as
running while `monitor.pid` and `monitor-status.json` name the same live
process, and that process started no later than the status file says the
monitor did. A process that was later given the PID of a monitor that
died is therefore not taken for it. `bay monitor stop` stops a monitor
from an earlier bay, and nothing starts a second monitor beside it.

The monitor ends itself when tmux has reported no server for two
minutes, and says so in `monitor.log`. The next bay command starts it
again. A monitor whose tmux server has gone, such as one started for a
trial on a private tmux server, therefore does not outlive that server.
It also ends itself, and says so, in two other cases:

- None of the docks it has recorded has had its tmux session for 10
  minutes. A session that has a dock's name but is not the one bay
  recorded does not count.
- Its data directory was removed, or replaced by another. It notices this
  at its next check, 3 seconds later by default. The log goes with the
  directory.

A monitor does not watch a tmux server that has the bays of another data
directory. Bay looks at the `HOME` and `XDG_DATA_HOME` that the tmux server
was started with. When they lead to another data directory than the
monitor's, and a dock recorded there has its session on that server,
`bay monitor start` fails and says which directory it is, other commands
start no monitor, and a monitor that already runs ends itself and says so
in `monitor.log`. `bay doctor` also gives the reason. This keeps a trial
with a private `HOME` from marking the windows of your real tmux. To give a
trial a monitor, unset `TMUX`, set `TMUX_TMPDIR` to a private directory,
and start the tmux server with the trial's `HOME` and `XDG_DATA_HOME`.

The monitor of your account's own data directory, `~/.local/share/bay` in
the home directory the user database has for you, is never refused. A test
that ran without a private `TMUX_TMPDIR` after a restart can have started
the tmux server that your bays then run on. For the same reason, a monitor
with another `HOME` is also refused on any tmux server where a dock of
your own runs, whatever that server was started with.

If you set `XDG_DATA_HOME`, set it where the tmux server is started too. If
the server was started without it, a copy of bay's record that is left in
`~/.local/share/bay`, and has the ID of a session that runs, keeps your
monitor from starting. Bay cannot tell that from a trial that sets only
`XDG_DATA_HOME`.

Bay commands follow the same rule. On a tmux server that has the bays of
another data directory, a command that opens, closes, renames, marks or
selects a session, window or pane, types into one, or loads tmux
configuration, fails with the same message and leaves tmux as it was.
Closing a bay or a dock fails there before its worktrees are touched.
Commands that only read, such as `bay ls`, still work. While tmux or the
other directory's record cannot be read, such a command fails too.

A copy of bay's record names your real worktrees and repositories. With a
`HOME` that is not your account's home directory, bay therefore does not
change git in a folder that is a bay or a dock in the record of your
account's own data directory, on any tmux server. `bay new`, `bay close`
and `bay tidy` fail there and say which folder it is. For a trial, use a
clone of the repository. Bay cannot tell a trial that sets only
`XDG_DATA_HOME` from an owner who sets it, so this does not cover one.

While tmux or the other directory's record cannot be read, a running
monitor checks nothing and goes on once they can be. `bay monitor status`,
`bay doctor` and `monitor.log` say so and give the reason.

While no monitor runs, the work it does in the background pauses:
backups, merge detection, branch sync and the scheduled cleanup of closed
items' bays. It goes on when the next bay command starts the monitor.

Set the environment variable `BAY_NO_MONITOR_AUTOSTART` to any value, such
as `1`, to keep bay commands, `bay recover` included, from starting the
monitor. `bay monitor start` still starts it. Set it in a test or a trial
that runs bay with a private `HOME` or `XDG_DATA_HOME`, where bay would
otherwise start a second monitor for that directory. Do not set it in your
shell's startup files: bay then runs without its monitor, and `bay doctor`
says so.

A monitor that bay starts, and every other bay command that bay starts
in the background or in a tmux popup, uses the config file of the
command that started it. A command run as `bay --config <file>` passes
that file on as an absolute path.

On a file system that cannot lock files, the monitor runs without the
lock, says so once in `monitor.log`, and bay reads those two files
instead. One monitor at a time is then not assured: two
bay commands started at the same moment can each start one.

The background monitor does not hold the terminal or the output of the
command that started it. Its error output goes to `monitor.log` in bay's
data directory (`~/.local/share/bay/monitor.log`, or under
`$XDG_DATA_HOME/bay`). If that file can't be written, the error
output is discarded and the monitor still starts. Check that file when
the monitor stops unexpectedly.

### Which conversation runs in a pane

`bay show --json` and `bay tree --json` give, as `running` on a surface,
the agent that runs in the pane: its program, process, login,
conversation and file. The command looks at the panes as it runs. If it
cannot, it uses the newest saved list (see [What runs in each
pane](#what-runs-in-each-pane)), without the agents whose process has
ended.

The docket view looks at the panes every 30 seconds, to show which agents
are out of quota.

When a bay is closed, the archive of closed bays keeps, as
`conversation` on each surface, the conversation that runs in its pane as
the close begins. For a pane where none runs, it keeps the one that the
newest saved list names.

Earlier versions of bay recorded the conversation with `SessionStart`
and `SessionEnd` hooks that ran `bay agent-session`. Bay no longer has
that command, and such a hook now fails without a message. `bay setup`
names each `~/.claude*/settings.json` that still has one; remove them by
hand.

## Listing views

`bay pwd` shows your current location:

```
dock dev / bay b1.auth-fix / surface agent
```

`bay ls` lists bays in the current dock. The `bay` column carries
the canonical label (`<id>.<name>` for named bays, bare `<id>` for
unnamed ones), so unnamed bays never render blank:

```
dk dev *
  bay b1.auth-fix *  br=feature/auth  st=pending  n=3
  bay b2.perf-fix    br=fix/perf      st=pending  n=1
  bay b3                                          n=1
```

`bay tree` shows the full hierarchy:

```
dk dev *
  bay b1.auth-fix *  br=feature/auth  st=pending
    sf agent *  ty=agent ag=claude
    sf shell    ty=shell
    sf tests    ty=cmd
  bay b2
    sf shell    ty=shell
dk staging
  bay b1.deploy      br=release/v2    st=pending
    sf shell    ty=shell
```

`*` marks the dock, bay and surface you are in. `st=` is `dirty` for
uncommitted changes, or `pending` for a branch that is not merged.

Use `bay tree -l` for tmux IDs. Use `bay ls -s` for compact bay-list
output without labels or key names. Human `ls`/`tree` output truncates
long bay names and branches; `bay show` and JSON output keep the full
values.

## Machine-readable output

`bay pwd`, `bay ls`, `bay tree`, and `bay show` all accept `--json`.

```
bay pwd --json | jq '.bay_id'
bay ls --json | jq '.[] | select(.pending)'
bay tree --json | jq '.docks[].bays[] | select(.pending)'
bay tree --json --rows | jq '.[] | select(.bay_waiting)'
bay show b1 --json | jq '.branch'
```

## Status line

`bay setup` offers to install bay's tmux status line automatically — it
appends a `# Bay status line` block to your `~/.tmux.conf` if no
`status-right` is already configured. The block looks like this:

```tmux
# Bay status line
set -g status-right-length 40
set -g status-right '#(bay status-line full --window #{window_id} --width #{status-right-length})'
```

You can also add it manually if you skipped the prompt. If your
`.tmux.conf` already has a `status-right` setting, bay won't overwrite
it; setup prints the recommended lines so you can merge them yourself.

The `full` field outputs `label branch #PR status` (e.g.
`b4.auth-fix fix/login #42 dirty`). The label keeps the path-derived
worktree dir tag visible after rename. The `--width` flag enables
adaptive truncation — when space is tight, it crops the label's
bay-name portion first, then shortens branch/status metadata.
Pass `#{status-right-length}` so tmux tells bay how much space is
available.

Tmux reads the output of a `#()` command as a format, so bay writes each
`#` in a form that tmux draws as a plain `#`. Outside tmux you see that
form: `bay status-line pr` prints `####42`, which the status line shows as
`#42`. For a script, use `bay show --json` instead.

**Pass `--window #{window_id}`.** Tmux caches `#()` output per client
keyed by the literal command string, and only refreshes on the
`status-interval` tick (default 15s). Without an interpolated
`#{window_id}`, every window and dock shares a single cache entry, so
you'll see a stale status from another window until the next tick.
Interpolating the window ID gives each window its own cache, and bay
uses the explicit ID instead of asking tmux which window is "current".

Other fields:

- `id` — raw bay ID (`b1`).
- `name` — canonical bay label, the same string the picker and
  `bay ls` show (`home`, `b1`, or `b1.auth-fix`). Never blank for a
  real bay. Equivalent to the label portion of `full`.
- `dir` — the bay's ID (`b1`), or for an external bay the name of its folder.
- `branch`, `pr`, `status` — worktree metadata (suppressed for home).
- `dock` — current tmux session name.
- `merged` — count of merged bays in the current dock (e.g.
  "2 merged"). Useful for a status-bar reminder to clean up.

### Tab name truncation

Bay automatically shortens tmux tab names when a dock has many
bays, so tabs don't overflow the status bar. The full bay
name is preserved in the manifest for navigation and completion —
only the tmux window title is truncated. Names expand again when
bays are closed.

When sibling bays in a dock share a hyphen-separated prefix (e.g.
`codex-home-mail-account-filter` and `codex-lane-scheduler-phase1`),
the shared prefix is replaced with a leading `…` so the unique tail
of each name stays visible: `b1.…home-mail-…` and `b2.…lane-sched…`
instead of two tabs that both crop to `codex-`.

A tab shows a folder name or a surface name as it is, also when the
name has characters that tmux reads as a style or a format, such as
`#[fg=red]` or `#S`.

## Recovery

Bay is designed for everything to be reconstructable after a reboot.

### After a reboot

```
bay recover
```

This recreates all tmux sessions, windows, and panes from the manifest.
Worktrees are already on disk. Bay relaunches shells, agents, and
terminal editor surfaces. GUI editors are not recovered — reopen them
with `bay edit`. Starts the monitor and prints `tmux attach` commands.

Each pane that recovery makes again resumes the conversation that ran
in it, under the login it ran under. Recovery reads the conversation
from the newest list of what ran in each pane made before the tmux
server started (see [What runs in each pane](#what-runs-in-each-pane)).
A list that cannot be read is passed over for the next older one. When
every list was made after the server started, recovery uses the newest
and warns that it may not name the panes that ran before.
A conversation that ran in a shell pane, such as one started by hand
with a second login, is resumed in that shell pane: recovery types its
resume command, and the pane returns to the shell when it ends. An agent
pane the list does not name resumes its agent's latest conversation
(`--continue` for Claude Code). So does an agent pane whose
conversation's file is gone; recovery warns about it. A pane whose
session was carried on in another pane (see `bay sf carry-on`), or whose
work was moved to one (`bay sf move`), starts nothing, unless the list
names another conversation in it. The pane that carries it on resumes the
conversation. When the list is from before the
hand-over, that pane resumes its login's newest conversation in the
folder, and recovery warns about it. A
conversation that worked in another folder than the bay's, such as a
subfolder, is resumed there: the command starts with `cd` to that
folder. The commands are:

| Program | Resume command |
|---|---|
| Claude Code | `claude --resume <id>`, with `CLAUDE_CONFIG_DIR` set to the login |
| Codex | `codex resume <id>`, with `CODEX_HOME` set to the login |
| Antigravity | `agy --conversation <id>` |

Outside tmux, recovery also starts docket's view, and the desk with its
conversation, when the list shows that they ran.

The agents start in batches, in this order: the docket area's session,
the other areas' sessions, the sessions of the items on the docket
view's hotlist, the conversations that were working, the other front
items' sessions in the order of the tree, the other items' sessions,
and last the panes of bays with no item. Before each batch, recovery
runs the `[recover]` section's `gate` command, when it is set, and
waits until the command exits 0:

```toml
[recover]
gate = ["load-gate", "--check", "--label", "bay recover"]  # optional
batch_size = 4                       # agents that start together; default 4
pause_seconds = 30                   # wait after each batch; default 30
```

Each conversation is resumed in one pane only. When two panes would
resume the same one, the second stays at its shell, and recovery says
which pane has it. Recovery types a command only into a pane whose
foreground program is a shell: if someone started a program in the pane
while it waited, recovery leaves the pane alone and says so.

Each pane that waits for its agent is marked until its command is typed.
When recovery is stopped before then, such as with Ctrl-C, the next
`bay recover` starts the agents of the marked panes, though it makes no
pane.

Recovery then names the conversations that were working when the list
was made, because a turn that was running is not resumed: tell each
session to go on. It also names each agent of the list that it did not
start again, with why.

Recovery is idempotent -- run it multiple times safely. It detects and
reuses existing tmux state. Panes with live foreground processes are
left alone.

### Bay's record

Bay keeps its record of docks and bays in the `record` folder of its data
folder, `~/.local/share/bay/record/`. Each file is JSON, and each is
replaced whole when it changes:

| File | What it holds |
|------|---------------|
| `schema.json` | What each file and each field means |
| `whole.json` | The record's id, where docket's items are, the order of the docks, and the health of the summarizer that writes descriptions |
| `docks/<dock>/dock.json` | The dock: its checkout, default agent, terminal, its own panes, the panes closed in the last hour, and the ids of its bays |
| `docks/<dock>/bays/<id>.json` | One bay with no docket item: its name, type, folder, branch and pull request, item and role, description, close marks, and its panes. Each tmux window is a tree of the panes split from each other |
| `docks/<dock>/state.json` | What holds only while things run: tmux and process ids, the dock's tmux session id, when each bay was last used and its pull request last checked, the summarizer's back-off, and the state of prepare steps |
| `docks/<dock>/closed.json` | The dock's closed bays that have no docket item |

A change to one dock takes only that dock's lock, in `record/locks/`,
so changes to different docks run at once. A change to the whole record,
such as a new or renamed dock, runs alone.

The record used to be one file, `manifest.json`, with closed bays in
`archive.json`. The first bay command that finds no older bay program
using the same data folder moves them into the record. A program counts
as older when it runs another bay program file, or this program's file
as it was before it last changed. A bay program whose file cannot be
found also counts as older. That is how a long-running `bay docket
view` shows up after bay is installed again: restart it. The move
builds the record, reads it back, and compares it with the two files.
It stops at any difference and keeps the files. Then it renames each
file to `<name>.migrated` and leaves in its place a short notice that is
not JSON. An older bay program stops at that notice with a parse error,
and writes nothing. `bay doctor` says where the record is, why it has
not moved yet, and any file or field that does not match the schema. It
also lists the running bay programs that are not this build.

The file of a bay that works on a docket item is in that item's folder, as
`~/.local/share/docket/items/<item id>/tabs/<dock>-<bay id>.json`, and the
item's closed bays are in `closed.json` beside it. The folder a bay's file is
in is the only record of the bay's item. Only bay writes these files. A bay
with no item keeps its file in bay's own record, and so does a bay whose item
docket does not have. `whole.json` says where docket's items are, relative to
the `record` folder. So a copy of bay's data folder needs a copy of docket's
beside it, and bay stops with an error when that is missing.

The first bay command that finds no older bay program running, and no docket
command changing docket's files, moves the files there, when docket names its
items' folders by id. Otherwise bay tries again a minute later. Restart a bay
program that has run since before bay was installed, such as `bay docket
view` or the monitor, if `bay doctor` names it. The move compares the new
files with the record before it writes them, and stops at any difference. A
move that was interrupted loses nothing: the next command finishes it. No
command moves the files back. The move first keeps a copy of bay's record and
of docket's folder in `~/.local/share/bay/before-item-tabs.tar.gz`. To go back,
stop every bay program, and put its `bay/record` and `docket` folders back in
place of the present ones. The copy does not hold docket's own backups, so
first move the `backups` folder out of the present `docket` folder, and then
into the one you put back. Going back loses every change made since the move.

Each copy in `~/.local/share/bay/backups/` is still the whole record in
the form of `manifest.json`.

### What runs in each pane

Bay's monitor saves a list of what runs in each tmux pane every 5
minutes, in the `running` folder of bay's data folder, and keeps the
last 12. It also keeps the newest list made before the tmux server
started, which is the one `bay recover` reads, however many lists are
made after it. After the tmux server starts again, the monitor saves no
list until a pane of a bay runs again, if the last list named one. A
pane counts as a bay's only while it is in its dock's tmux session: the
session with the dock's name that bay set up, and not one of that name
made since by something else. If
tmux cannot say when its server started, the monitor saves no list.
For each pane the list names its tmux session, window, layout
and folder, its dock, bay and pane name in bay, the bay's docket item,
and the agent that runs in it: its program, the login it runs under, and
the conversation it holds. It lists an agent started by hand in a shell
pane, such as one started with a second Claude login, as well as one bay
started. `bay doctor` names the conversations that run in shell panes.
A pane whose window several sessions show, such as a bay's window in
the docket view, is listed once, under its dock's session.

Bay finds each conversation from its program's own files:

- Claude: the file Claude writes for each running process,
  `<login>/sessions/<pid>.json`. The login is the folder it is in, such
  as `~/.claude2`.
- Codex: the conversation file under `<login>/sessions` that the
  process holds open. The login is the process's `CODEX_HOME`, else
  `~/.codex`. A Codex that holds none open gets the newest conversation
  for the pane's folder under its login, changed since the process
  started.
- Antigravity (`agy`): the file `conversations/<id>.db` under
  `~/.gemini/antigravity-cli` that the process holds open. agy holds it
  open only while it works. Otherwise the list takes the newest
  conversation changed since the process started whose workspace is the
  pane's folder.

These files are not documented by their programs, and a new version can
change them. `bay doctor` warns when Claude's files cannot be read, and
when the newest list is more than 15 minutes old.

`bay running show` prints the newest list: one row for each pane that
runs an agent, or each pane with `--all`. `--json` prints the list as
saved. `bay running save` saves a list now. The hourly backup copies the
lists.

### After a tmux crash

If tmux dies and a fresh empty session of the same name comes back up
(e.g., your terminal auto-attaches and creates one), bay's monitor
won't mistake it for the original — it tags every session it manages
with an identity marker and refuses to clean up surfaces against a
session it doesn't recognize. Run `bay recover` to rebuild and re-tag.

### Closing, splitting and renaming before recovery has finished

Bay records each pane and window by the ID that tmux gave it. tmux gives
the same IDs out again after it restarts, so a recorded ID can then name a
pane or window of another bay, or of a session that is not bay's. Bay
changes tmux by a recorded ID only when one of two things shows the pane
to be its own:

- the dock's session has the identity marker that the record has; or
- the pane has the mark of the surface it was made for. Bay puts this
  mark (the pane option `@bay-surface`) on every pane it makes. Panes
  made by a version of bay before this one do not have it.

Neither holds after tmux has restarted and before `bay recover` has run,
nor for a surface whose pane a running recovery has not yet saved. In
that time:

- `bay close`, `bay surface close` and closing a dock-level surface are
  refused, and change neither tmux nor the record. The error says so; a
  close made from a key shows it on the tmux message line. Run
  `bay recover`, or wait for the recovery to finish, and close again.
  `bay close --all`, `--done` and `--clean` skip such a bay and list it.
- `bay surface new --split` and `bay surface restore` open the surface
  in a window of its own.
- A rename changes the name in the record and does not rename a tmux
  window.
- The monitor does not mark the dock's windows as waiting.

A bay made after a tmux restart and before `bay recover` has panes with
the mark, so it can be split, renamed and closed as usual.

tmux can also restart while a close runs. The tmux command that closes a
pane or window checks again, at that moment, that it is bay's, and does
nothing if it is not. A close closes the panes before it changes the
record, so that a close tmux refuses at that point leaves the bay or
surface in the record:

- `bay surface close` and closing a dock-level surface change nothing.
- `bay close` has removed the worktree by then, because it closes the
  bay's windows after the worktree is removed. The error says what was
  done. The bay stays in the record; close it again once `bay recover`
  has run. The second close finds the worktree removed, does not ask git
  to remove it again, and closes the bay without `--force`.

A close also stops in this way when tmux does not answer the kill. The
error then says that the panes may be closed or open; close it again.

A close run from a shell in the pane or window it closes changes the
record first, because closing that pane ends the command. If tmux then
refuses, the record no longer has the bay or surface, and bay warns that
it closed no tmux pane. Closing the home bay, and `bay dock close`, also
change the record first.

A dock whose record has no marker, with panes made by an earlier version
of bay, is refused in the same way. Do not run `bay recover` for it while
its panes run: recovery does not take over running panes, and makes a
second pane for each surface.

`bay doctor` reports a dock whose session does not have the record's
marker. `bay dock close --force` closes a dock's whole session by name in
any of these states. `bay dock close` checks every bay before it closes
any. A review running in one of them refuses it, even with `--force`.
Without `--force`, it is also refused, with nothing changed, when one bay
would be refused by `bay close`. With `--force`, a bay whose panes bay
cannot show to be its own is not closed as `bay close` closes a bay: its
worktree and branch stay on disk, and the bay is put in the archive marked
as kept, with what its worktree holds that is nowhere else. A line on
stderr names it, where its worktree is, and what it holds.

When the bay of a closed docket item cannot be closed for one of these
reasons, the monitor's cleanup records the reason and what to do, and the
docket list marks the item as needing you.

When tmux does not answer the check, `bay close`, `bay surface close` and
closing a dock-level surface are refused in the same way, and say that
tmux did not answer; try again. When tmux does not answer as a close kills
a pane, bay warns that the pane may still be open.

A refused close asks nothing first: at a terminal, in the popup and in the
docket list, a close that would be refused does not ask about what it would
lose.

The check and the change are one tmux command, so a recovery that starts
between them cannot make the change land on its panes.

### After closing your terminal

Same thing: `bay recover`. The tmux sessions may still be alive (tmux
survives terminal close). If they are, recovery reconnects. If they're
gone, it recreates them.

### Single-dock recovery

```
bay dock recover dev
```

Or run `bay recover` from inside a dock to recover just that dock.

Only single-dock recovery reopens the dock's editor (`bay edit --dock`). After
`bay recover` for all docks in a new tmux session, an editor that nobody
reopened while recovery ran has no window but
stays listed, and cleanup does not remove it. Recover that dock, or run
`bay edit --dock` in it, to open the editor again.

## Multiple checkouts

Each dock owns one checkout. Use a separate dock for another checkout:

```
bay dock new frontend --path ~/projects/frontend --agent claude
bay dock new backend --path ~/projects/backend --agent claude

bay new ui-changes --dock frontend
bay new api-changes --dock backend
```

Each dock has its own tmux session and worktree directory.

## Shell completions

`bay setup` prints a snippet for your shell rc file. Tab completion
covers bay IDs, dock names, agent types, and
surface names.

Add to your `.zshrc` or `.bashrc`:

```bash
if command -v bay > /dev/null ; then
  source <(bay completion zsh)    # or bash
fi
```

For fish, add to `~/.config/fish/config.fish`:

```fish
if command -v bay > /dev/null
  bay completion fish | source
end
```

## Tips and troubleshooting

**"I closed my terminal and everything is gone."**
It's not gone. Run `bay recover`. Bay stores everything in the manifest
and recreates tmux state on demand. Your worktrees and code are on disk.

**"bay close refuses and I just want it gone."**
Safety checks prevent losing work. Bay treats pushed branches and
commits included in a PR merged into the default branch as safe,
including multi-commit squash merges. It also accepts
squash-merged/cherry-picked patches on the default branch. For review bays where PR code was applied as dirty files,
bay also closes when it can verify the whole dirty tree exactly matches a
recoverable git ref. If a close keybinding refuses, bay could not verify
the local changes as review changes it can recreate. If you're sure
despite a refusal, press `Option+Shift+W` to be asked in a popup, and answer
`y` to lose what it names (unlanded commits stay on the local branch), or use
`bay close <id> --force` from a terminal. Or use `bay close --done` to batch-close all finished bays, or
`--clean` for anything non-dirty. Add `--dry-run` to preview first.

A close also refuses when it would lose files that git ignores, commits that
were in the worktree and are nowhere else, or when git's log of the worktree
is not whole, with the exceptions listed under
[Closing a docket item](#closing-a-docket-item). At a terminal, `bay close`
names all that would be lost and asks. `Option+Shift+W` waits up to 3
seconds to learn whether the bay would lose anything. When it would lose
nothing, a second press closes it, but not within 0.7 seconds of the message;
the close refuses whatever the bay holds by then. Otherwise the key opens a
popup that runs that question, and the popup always asks, also when the bay
would lose nothing that is kept elsewhere: one press never closes a bay. A
question taller than the popup is not asked: the popup names the command to
run in a terminal instead.

What a loss names is shown in printable ASCII: any other character in a name
is written as `\u{hex}`, and a backslash as `\\`, so that a name cannot change
what a terminal or tmux shows. A repository that removing the worktree
deletes keeps a bay: a submodule's, checked out or not, one inside another
submodule, or any other in the worktree's git folder. It is named first, as
`the submodule <name>: its own commits and files were not checked`, and is
never among the names that `and N more` stands for. bay does not look inside
it, but a commit made in it after the question changes what `y` agrees to.
`bay close --force` prints what it loses, or `NOT CHECKED`, and then closes
the bay without asking. When the folder cannot be removed, because a folder in
it cannot be read for example, the bay is closed and a line beginning
`Not removed:` says where the folder is.

Just before a close removes a worktree, bay saves the worktree's files in the
dock's repository for 30 days, also with `--force`. The save is a commit on top
of the worktree's last commit. It has the changed and the new files. It does
not have files that git ignores, or what is inside a submodule or another
repository in the folder, so a close names the same losses as before. To see
the saves, and to get the files of one back in a new folder:

```
git for-each-ref refs/bay/closed           # in the dock's checkout
git worktree add --detach <folder> <ref>
```

`bay restore --bay <id>` opens the bay again with those files (see
[Undo-close](#undo-close)).

When the files cannot be saved, the bay is kept and the message says why;
`--force` closes it without a save and prints a warning. A save that takes
longer than 2 minutes, as with gigabytes of new files, counts as one that
cannot be made. The next close in the repository deletes
the saves older than 30 days. `git log --all` lists the saves that remain.

**"A git command works, but bay says that it fails, or keeps a bay because something could not be checked."**
Bay removes git's own variables (the list `git rev-parse --local-env-vars`
prints, and `GIT_ATTR_SOURCE`) from the environment of the git commands it starts, so that a git
hook cannot point them at another repository. That list includes
any configuration given by `git -c` or `GIT_CONFIG_COUNT`: `safe.directory`
in a container, for example, or a login to the remote. If git needs such
configuration, put it in a git configuration file. Until then the checks
fail, and the bays are kept.

**"The waiting indicator isn't working."**
For bell-based detection: ensure `monitor-bell` is on in tmux (it is by
default). For Claude Code, re-run `bay setup` to install the bell hook.
For pattern-based detection: check `bay monitor status`. If running, the
prompt text probably doesn't match any pattern. Add a regex to
`~/.config/bay/waiting-patterns.txt` — the monitor reloads every cycle.

**"I want to use bay with an agent that isn't Claude or Codex."**
Add an agent definition to your config:

```toml
[agents.myagent]
command = "myagent-cli"
resume_args = "--resume"
project_file = ".myagent.md"
```

Then reference it with `--agent myagent` or set it as a dock default.

**"Can two docks use the same checkout?"**
No. A checkout belongs to one dock; create another local checkout if
you need a separate dock.

**"How do I update my keybindings after a bay upgrade?"**
Run `bay setup` again. It replaces the bay keybinding block in
`~/.tmux.conf` while preserving your other settings.

**"Bay's keys do nothing in this tmux session."**
Bay's command keys are live only in the sessions bay manages, so in
your own session — including one that links bay windows in as views —
they are meant to do nothing: the keystroke goes to the application.
Inside a dock, the same symptom means that session has lost its
`@bay-session-id` marker, which happens when something other than bay
recreated it. The tell is that navigation (`Option+h/l`) still works
while the command keys are silent. `bay doctor` names the dock; `bay
recover` re-tags it. Note that a *wrong-target* symptom — the keys fire
but act on another dock — is the next entry, not this one.

**"Bay acted on, or reported, the wrong bay or dock."**
Bay works out which dock you are in by asking tmux for the current
session. Asked without a target, tmux answers with the most recently
active session on the server — including a detached one just created by
unrelated background tooling — which is not necessarily the session bay
was invoked from. Bay now anchors that question to its own session, so
the answer no longer depends on what else is running. Upgrade to pick
it up; no `bay setup` re-run is needed, the fix is entirely in the
binary.

**"`bay recover` only recovered one dock."**
`bay recover` scopes itself to where it runs: inside a dock's tmux
session it recovers that dock, outside tmux it recovers every dock.
Older versions could not tell the two apart — run from a plain shell,
they recovered whichever dock tmux happened to report and exited 0
without an error. Upgrade to pick up the fix. To recover one dock
deliberately from anywhere, use `bay dock recover <name>`.

**"What's the ~ window?"**
A legacy placeholder that keeps a tmux session alive when bay cannot
open a real surface. Checkout-backed docks now use a `home` shell for
normal empty-dock cases.

**"How does bay know my branch and PR without me telling it?"**
The branch is read from the worktree's `HEAD` file on every sync cycle. PR number
is detected via `gh pr view` once a branch exists. Both are cached in
the manifest.

**"My agent lost context after recovery."**
Built-in agents have resume args configured automatically; bay uses
them on recovery and on undo-close. For custom agents, set
`resume_args` in the `[agents]` config section. See
[Session resumption](#session-resumption) for the full list.

**"How do I see my editor in bay surface go?"**
Terminal editors (nvim, vim) launched via `bay edit` appear as surfaces
in `bay surface go`. GUI editors (Cursor, VS Code, Zed) are fire-and-forget —
use Cmd+Tab or your OS window manager to switch to them.

## Appendix: abbreviations

| Short | Long |
|-------|------|
| `dk` | `dock` |
| `sf` | `surface` |
| `ls` | `list` |
| `mv` | `rename` |
| `rm` | `close` |
| `cat` | `show` |

These work everywhere: `bay sf list`, `bay mv`, `bay dock rm`, etc.
