# One design for bay and docket

Captured 2026-12-20, from discussion with Mike from 2026-12-17 to 2026-12-20
(docket item one-coherent-design-for-bay, questions q1 to q9). Completed
2026-12-29 with the sections on panes, creating items, managing the work,
the record's layout, moving today's bays, the effects elsewhere, and how each
thing done today is done afterwards.

Mike approved the whole design on 2026-12-29 (q21). Only step 1 of "Getting
there" is built. "Decided" marks what he chose by itself. "Approved" marks what
he approved with the whole; a trial can still change it.

## Why

Bay and docket grew as separate tools. Bay holds one unit of work per git
worktree, grouped in docks. Docket holds the list of work. Mike wants one tool
that manages all of his work, with tmux hosting the sessions and worktrees
managed alongside. Work now often needs several worktrees or none, and
starts from an item and not from a worktree.

## The things in the model

- **Item**: a piece of work. An area is an item that holds other items.
- **Tab**: one directory that an item works in. An item has zero or more tabs,
  in an order. A tab belongs to one item.
- **Pane**: an agent session, shell or other program in a tab. Every session
  belongs to exactly one item, through its tab. (Decided)
- **Worktree**: a checkout of a repository. One tab owns it, one to one.
  (Decided)
- **Repository**: where worktrees come from.
- **Lead**: the agent session that keeps an item's record. Any other session in
  the item is a **helper**.
- **Host**: a computer that holds worktrees and runs sessions. Each item has one
  home computer, inherited from its area unless set; all its tabs, worktrees and
  sessions are there, and it moves whole and rarely. (Decided, q8, 2026-12-20:
  this keeps items small enough not to need two computers.)

Docks and bays go away as concepts. (Approved; follows from Mike's direction)
A dock becomes an entry in the list of repositories. A bay becomes a tab.

Every session, tab and worktree belongs to an item. There is no way to work
outside an item. Mike is bay's only user (agreed 2026-11-23), so the program
does not need a mode without items.

## Tabs (decided)

- A tab is a saved record, shown as one tmux window. Its panes are stacked top
  to bottom. The record and its worktree survive a tmux crash, a restart of
  the machine, and the exit of an agent. A tab with nothing running stays in
  the header; selecting it offers to resume its agent or open a shell.
- The directory is a worktree, the item's notes folder, or another directory.
- The header of tabs always shows, even for one tab. See "The header of tabs".
- Tabs are not rows in the item list.
- The notes tab exists only when opened, and is easy to open.
- An item with no tabs shows an "empty" tab that says how to open each kind.
  The status page shows only in status mode.
- Pausing an item stops its agents and keeps its tabs.

### The header of tabs (the look is approved, 2026-12-29)

The header is one row at the top of the right side, beside the list:

    collection-naming   [labs]  labs-2 ▶  notes          fix-names  #494

- It gives the item's name, then its tabs from left to right in their order. So
  Option+h goes to the tab on the left, and Option+l to the tab on the right.
  Option+[ and Option+] move the shown tab in the same directions.
- The shown tab has a different background. The brackets stand for it here.
- A tab in which an agent waits for Mike has the mark that the list uses.
- The right end gives the branch and PR of the shown tab.
- When the row is too narrow, the branch goes first, then the names of the other
  tabs are cut short. `‹` and `›` say that there are more tabs on that side. The
  shown tab's name always shows.
- A click on a tab shows it.
- The names of tabs are not in the list. The list shows items only.

## Keys

Mike asked on 2026-12-29 for a pass over all keys, because some of today's
commands belong to docks and bays and not to items (q20). This section is the
result. "Decided" marks what he agreed to before; the rest is approved with the whole.

### Rules

1. Each key acts on one kind of thing: an item, a tab, a pane, or the view.
   No key acts on a dock, a bay, a repository or a computer.
2. A plain letter works in the list and acts on the item under the cursor. An
   Option key works from both sides, and acts on the item shown and its tabs.
3. An area is an item, so every key works on an area as on any other item. "The
   same keys on each kind of item" gives the few differences.
4. A key that cannot act says why. Today the keys that open or create something
   act through the bay shown, so on an area or item with no bay they do nothing
   and say nothing.
5. A new pane opens on the item's home computer. No key chooses a computer.

### Keys that create or open something

| Key | What it makes | In |
|---|---|---|
| Option+c, or `i` in the list | An item: work, a note, an idea or an area | The tree |
| `S` in the list | The item's lead. When the lead runs, `S` goes to it | The item |
| Option+C, then `w`, `n` or `d` | A tab: a worktree, the notes, or another directory | The item |
| Option+a | An agent that knows the item. In the lead's own tab, when the lead is stopped, it resumes the lead | The tab shown |
| Option+A | A blank agent. (Decided that a separate key does this, q2) | The tab shown |
| Option+o, then an agent's letter | The same as Option+a, with that agent. With Shift, the same as Option+A. See "Choosing an agent" | The tab shown |
| Option+s, Option+e | A shell, an editor | The tab shown |
| Option+E | An editor on all of the item's worktrees | The tab shown |

`S` and Option+a differ in what they act on. `S` starts the item's work: when the
item has no tab, it makes a worktree in the usual repository for the lead.
Option+a puts one more agent where Mike is looking, and never makes a worktree.

In the line that Option+c opens, Option+o and a letter choose the agent for the
new item.

### The same keys on each kind of item

| | Item with tabs | Item with no tabs | Area | The top item (the desk) | Paused item or idea | Closed item |
|---|---|---|---|---|---|---|
| Option+c, `i` | A new item beside it, under the same area | The same | A new item directly beneath it | A new item at the top level | As for an item | A new item beside it. `N` makes one that is linked to it |
| `S` | Goes to the lead, or resumes it | Starts the lead in a new worktree | Starts, resumes or goes to its lead. The first time, in a notes tab, because it directs work and seldom changes files | As for an area | Starts the lead and brings the item to the front, and says so | Refused: `R` reopens it |
| Option+C | A new tab | Its first tab | The same. `w` offers the area's usual repository | The same. `w` asks which repository | A new tab. The level does not change | Refused, as above |
| Option+a, Option+A, Option+o | In the tab shown | In a notes tab, opened first. The first agent is the lead | As for an item | As for an item | As for an item, and brings it to the front, and says so | Refused, as above |
| Option+s, Option+e | In the tab shown | In a notes tab, opened first | As for an item | As for an item | As for an item. The level does not change | In a tab that is still open; otherwise refused |
| Option+E | All worktrees | Says that there is none | As for an item | As for an item | As for an item | Those still open |
| `x` | Closes it | The same | Refused while an item beneath it is open, as now | Refused | Closes it | Finishes a half-closed item, as now |
| `>`, `<` | Changes its level | The same | Changes only its own level, and says how many items beneath it still run | Refused | As for an item | Refused |

Bringing an item to the front obeys the limit of seven front items beneath an
area. An agent never runs in a paused item, because pausing stops its agents.

An item with no tabs shows the "empty" tab. No program reads the keyboard there,
so `S`, `w`, `n` and `d` work in it without Option, and the tab lists them.

### Keys that close or restore

- Option+w: close the pane. Refuses on the last pane when the worktree has
  uncommitted changes or unpushed commits. (Decided)
- Option+W: close the tab and remove its worktree. Asks for a second press
  when nothing would be lost; otherwise shows what would be lost and asks.
  Closing a tab on a plain directory never deletes files. (Decided)
- `x` in the list: close the item, with its tabs. (As today)
- Option+z: restore the last closed pane or tab. Unsaved work is saved in the
  local repository for 30 days before a worktree is removed, so this restores
  it too. Files that git ignores are not saved. (Decided)

Each closes one kind of thing: a pane, a tab, or an item. The same three can be
made: Option+a, Option+s or Option+e; Option+C; Option+c.

### Keys that move

The small letters change what is shown. The capitals move the keyboard between
the panes on the screen. (Mike, q22, 2026-12-29, for j and k, and for the
capitals H and L; the small h and l were approved with the whole, q21)

| | Left, right | Down, up |
|---|---|---|
| Small: what is shown | Option+h, Option+l: the item's previous or next tab | Option+j, Option+k: the next or previous item, as `j` and `k` do in the list |
| Capital: where the keyboard is | Option+H: to the list. Option+L: to the item | Option+J, Option+K: the pane below or above |

- With a small letter the keyboard stays on the side where it is. So Mike can
  look through items and their tabs from the list, or from a tab.
- Option+H reaches the list in one press from any tab. In the first form of these
  keys (decided 2026-12-17), Option+h went through each tab on the way.
- At the first or last tab, Option+h and Option+l stay there and say so.
- From the list, Option+J and Option+K go to the item's panes, as today's small
  letters do.
- Option+d: from the list to the item, or back. It does the same as Option+H and
  Option+L without Shift, because this move is frequent. (As today)
- Option+[ / Option+]: reorder tabs. (Decided) `[` and `]` in the list reorder
  items, as today.
- Option+g and Option+/: go to the list and search, as `/` does.
- Option+?: switch between the tab and the status page, as `s` does. (As today)
- Option+r, Option+N, Option+P, Option+-, Option+comma, Option+period, Option+!,
  Option+1 to 9, Option+', Option+M, Option+Space, Option+B and Option+D: as
  today. They act on items or on the view, and areas are included.
- Option+p: a palette of the commands for the item, tab and pane shown.

Every other key in the list and on the status page stays as it is. `w` in the
list is new ("Seeing what runs now").

### Choosing an agent

Mike asked on 2026-12-29 where the keys for agents belong, because there are now
many, with combinations of models. Today five agents have a letter in the
program's code, and an agent in the config has none.

A combination is an agent with a name, like any other (model-combinations.md). So
each choice is one name and needs one letter, and letters do not multiply. The
letter goes in the config, with the agent:

```toml
default_agent = "opus"

[agents.neon-astra]
extends = "antigravity"
launch_args = ["--model", "gemini-4-neon-high"]
helpers = { implement = ["astra"] }
key = "n"
```

- The built-in agents keep `c`, `x`, `g`, `f` and `o`. The config can change a
  letter, or remove it with `key = ""`.
- A key is one small letter. Its capital opens the same agent blank.
- Two agents with one letter are a mistake in the config. The popup still opens,
  gives the letter to neither, and says so. `docket doctor` says so too.
- The program reads the config when Option+o is pressed. A change works at once,
  without `docket setup` and without starting tmux again.
- An agent with no letter is still in the popup, behind `/`.
- Option+a, Option+c and `S` use the item's usual agent. An area can name one, as
  it can name a usual repository, and the items beneath inherit it. Otherwise it
  is `default_agent`.

Only agents have keys in the config. The other keys are the same for every
user of the program, and are changed in its code.

On the command line, Tab completes the names, as `bay agent` does now, and shows
what each one is: `neon-astra  antigravity, astra implements`. This holds for
`docket agent <name>`, and for `--agent` of `docket new` and `docket start`.

### What helps with the keys

Today Option+o shows one line of text for two seconds at the edge of the screen:

    agent: c Claude, x Codex, g Antigravity, f Fable, o Opus | Shift=window | b=bay | h=home

It is fixed text in the program, so it cannot show agents from the config, and it
has little room left. A small popup takes its place:

    +- Agent in this tab: labs ----------------------------+
    |  o  opus          claude            default          |
    |  c  claude        claude                             |
    |  f  fable         claude                             |
    |  x  codex         codex                              |
    |  g  antigravity   antigravity       no quota reading |
    |  n  neon-astra    antigravity, astra implements      |
    |                                                      |
    |  /  others (3)    Shift: blank agent    Esc: cancel  |
    +------------------------------------------------------+

- It stays until a key is pressed. A letter chooses at once, without Enter.
- `/` lists every agent, the ones used last at the top, and filters as Mike types.
- The last column shows the default, and an agent whose logins are nearly out of
  quota, from the readings that `bay quota` already keeps.
- The title says where the agent opens. For a new item it says "Agent for the new
  item".
- Someone who knows the letter does not wait for the popup. Tried on 2026-12-29
  on private tmux 3.7b servers: a letter pressed 1 ms or more after Option+o
  reached the popup, also when its program took 0.3 seconds to start. A letter
  sent in the same instant was lost, which fingers do not do.

One rule holds for all help: a key that waits for a second key shows a popup with
the choices, and any other key acts at once.

| Where | Help |
|---|---|
| Option+o | The popup above |
| Option+C | A popup of the same form: `w` worktree, with the repository and branch it would use; `n` notes; `d` directory or checkout |
| Option+' and Option+M | A popup of the marks that exist, with the item each one names. Today: one line of text |
| Option+c | The line itself names its keys: Tab, Shift+Tab, Option+o, Enter, Escape |
| An item with no tabs | The "empty" tab lists its keys |
| Option+p | The palette: every command for the item, tab and pane shown, with its key. It is also the place to look up a key |
| `?` in the list | All keys, as now, in the groups of this section |

The text of each popup, the palette and `?` come from one table in the program,
so that they cannot disagree.

### Which commands get the small letter

The rule: of two commands on one letter, the small letter is the one used more.
The capital is the rarer one, or the one that removes more.

Key presses are not recorded today. What exists was counted on 2026-12-29: 123 of
127 windows had one pane and 4 had two; six of about 107 items had more than one
worktree; and bay's record, open and recently closed, held 232 agent panes, 120
shells and 2 other commands. The panes include those that agents opened, so this
shows what exists and not what was pressed.

| Letter | Small | Capital | Changed? |
|---|---|---|---|
| c | A new item | A new tab in the item | Yes, from the first form of this section. New items are far more common than second worktrees, and Option+c stays "new work", as today |
| j, k | Between items | Between panes | Yes, from today (Mike, q22). Nearly every tab has one pane, so today's small letters mostly do nothing. It also makes Option+j do what `j` does |
| h, l | Between tabs | Between the list and the item | Yes, from today. The capitals follow j and k: Shift moves between the panes on the screen |
| a | An agent that knows the item | A blank agent | No |
| e | An editor on the tab | An editor on all worktrees | No |
| w | Close the pane | Close the tab and its worktree | No. The capital removes more |
| s | A shell | None | |

In Mike's own tmux sessions, outside docket, the keys stay as they are. Three of
the four pairs agree with these: Option+h and Option+l change the window, and all
the capitals move between panes. Only Option+j and Option+k differ: there they
also move between panes.

The program counts how often each key is used, by day, on this computer only, and
keeps no other detail. `docket keys` prints the counts. After four weeks they show
whether a key has the wrong letter.

### Keys that go away

| Key today | Why | Instead |
|---|---|---|
| Option+o, h, and its eight keys: the shell, editor or agent in a dock's main checkout ("home") | A dock is no longer a thing to be in, and no work is outside an item | Option+C, d and the repository's name opens the checkout as a tab. Then Option+s, Option+e or Option+a |
| Option+o, b: a new bay with a chosen program | It makes an item, which Option+c does | Option+c, with Option+o in its line |
| Option+S: a second window for a shell | A tab is one window | Option+s |
| Option+/: a bay's description for a moment | An item's title is in the list | Option+? for the status page |
| `B`, `X` in the list: an item's bays, and closing one with its changes | Bays are not rows | The header, and Option+W |
| `S` for a second session with a role | `S` acts on the lead only | Option+a or Option+C, w. `docket start <item> --helper <name>` gives a name |

No key opens a shell on another computer. A shell belongs to an item, and
Option+s opens it on the item's home computer.

Terminals send Option+[ as Escape followed by `[`, which is also how the arrow
keys and other special keys begin. Mike's own tmux settings already bind
Option+[ and Option+] to reorder windows, with a wait of 10 ms after Escape. The
view does not handle the two keys yet. An agent checks them in the view when it
is built. If they are not told apart reliably, Option+{ and Option+} are used.

## Opening agents, shells and editors in an item with several worktrees

Mike asked on 2026-12-29 whether he must choose a worktree first. He does not.
There is always one tab that the key acts on:

| Where the keyboard is | What Option+a, Option+s and Option+e act on |
|---|---|
| In a tab | That tab |
| In the item list | The tab shown beside the list. This is the tab last used in the item under the cursor |
| On a status page | The tab last used in that item. The tab is then shown |
| In an item with no tabs | A notes tab, which is opened first |

To use another worktree, move to its tab with Option+l and press the key there.
On the command line, `docket agent`, `docket shell` and `docket edit` take
`--tab <name>`. Without it they act on the caller's own tab, or on the item's
last used tab when the caller is not in the item.

The notes tab is the default for an item with no tabs because it creates
nothing that must be cleaned up. An agent that starts there can add a worktree
to its item when it finds that it needs one.

**An agent that works in two worktrees.** A session belongs to one tab, and its
working directory is that tab's directory. It may also read and change the
other worktrees of its own item. It may not change the worktrees of any other
item. When a session starts:

- it is told the name, directory, repository and branch of each tab of its item;
- a program that limits which directories it can use is given all of the
  item's worktrees;
- when a worktree is added later, sessions already running are told. A program
  that cannot add a directory while it runs gets it when it is next resumed.

Two agents that change the same worktree at once can damage each other's work.
So a helper that changes files gets a tab with a worktree of its own. The lead
may change files in a helper's worktree only after the helper has stopped.

**Two panes on one worktree** are two panes in one tab. A tab stacks its panes
top to bottom, so there is one order, and one pair of keys moves through it.

## New worktrees

The prompt is filled in with the area's usual repository and a new branch named
after the item, from the latest main. It also takes an existing branch or a PR
number. (Approved)

The prompt also says what opens in the tab: an agent when the item has no lead
session, and a shell otherwise. Tab changes it. (Approved)

### Where worktrees go

Each repository has one worktree folder on each computer, such as
`~/projects/labs-worktrees`. This continues today's arrangement: the folder is
carried over from the dock to the repository's entry. All worktrees of that
repository go there, whichever item they belong to.

Inside it, each worktree has a folder of its own. These rules hold whatever the
folder is called:

- It never changes its name, also when the item is renamed or the tab moves to
  another item. A running program's folder must not move, and Claude Code files
  its conversations by folder. The tab's file holds the path.
- A folder name is never given out twice. In a reused folder, an agent could
  resume the conversation of the earlier work.
- Two worktrees of one repository in one item are two folders side by side, each
  with its own name.
- Today's `b<number>` folders stay where they are, and their tabs hold those
  paths.

A new worktree's folder takes the item's name at the time it is made, such as
`labs-worktrees/collection-naming`. When that name was used before in the same
repository's folder, it takes the next free number: `collection-naming-2`, then
`collection-naming-3`. This covers a second worktree of the same item, and a
later item with the same name. Names of closed tabs count as used. An item that
starts without a name keeps a folder such as `untitled-1` after it gets its
name. The list, the header and the commands show the tab's name, so an old
folder name is seen only in a shell prompt, an editor's title and a path.
(Decided, q10, 2026-12-29)

A tab's name is its repository's name, such as `labs`. A second worktree of the
same repository is asked for a name, and gets `labs-2` without one. The notes
tab is `notes`. (Approved)

After a merge, `docket tab tidy` puts the worktree back on the latest main and
deletes the merged branch, as `bay tidy` does. (Approved)

An agent can add a worktree to its own item without asking, which adds a tab.
It can remove one that is merged and holds nothing unsaved. Anything that would
lose work needs Mike. (Decided)

## Repositories (approved 2026-12-29)

One list, separate from items and areas. Each entry has a name, the place of
the checkout on each host, the place of its worktrees, its main branch and its
setup steps. Today's docks provide the first list. An area can name its usual
repository, and items beneath it inherit that.

To work in the main checkout of a repository, which today is the dock's `home`
bay, open it as a directory tab: Option+C, d, then the repository's name.
Several items may have a directory tab on the same checkout. Closing such a tab
never deletes files.

## Creating items (decided)

- Mike describes work to an area's or the overseer's session. It creates and
  places the item right away and tells him where. It asks only when it cannot
  tell whether the work belongs to an existing item. (That last condition is
  approved.)
- Creating an item starts a session only when chosen: start, or only note it.
- Option+c and `i` create an item directly under an area, or beside an item that
  is not an area. (Approved)

### Creating an item in one step (approved 2026-12-29)

Option+c works anywhere in the view, and `i` does the same in the list. It
opens one line:

    New item under docket  [start]: _

- Type what the work is and press Enter. The item appears in the list, its
  worktree is made in the area's usual repository, and an agent starts with the
  text as its first instruction.
- Tab changes the word in brackets: `start`, `note` (a front item with no
  session), `idea`, or `area` (an ongoing item).
- Option+o and a letter choose the agent.
- Shift+Tab searches for another place in the tree, which can be any open item.
  The first offer is the nearest ongoing item at or above the one shown.
- Escape gives up, and nothing is made.
- Enter on an empty line makes an item named `untitled-1`, with a worktree and
  a blank agent. This is what Option+C does with bays today. The lead gives the
  item its name and purpose when the work is clear. The item's fixed id makes
  the rename safe.

An area with no usual repository gives the new item a notes tab.

Creating must be as fast as `bay new` is now. Only two things happen before the
pane appears: the item's folder is written, and git makes the worktree. Nothing
in that path asks a model, uses the network, or runs a repository's setup
steps. Fetching, setup and choosing a better name happen afterwards, in the
background.

The command is `docket new "<what the work is>"`, with `--under <item>`,
`--start`, `--idea`, `--ongoing`, `--repo <name>` and `--name <name>`. Without
`--start` it only notes the item. It takes the place of `docket capture`,
`docket idea`, `bay new`, `bay start` on new work, and `bay spinoff`, each of
which keeps working. `docket start <item>` starts the lead of an item that
exists. The present form, `docket new <name> --title "<title>"`, still works,
because `--title` marks it.

## Sessions in an item

- Each item has one lead session. It keeps the item's record, carries the work
  to its merge, and receives Mike's answers and messages to the item. Other
  agents are helpers: they may ask questions and add history, and do not
  rewrite the state. (Decided, q1, 2026-12-20)
- A half of the work that is big enough to need its own record becomes an item
  beneath. (Decided with q1)
- The first agent started in an item is its lead. Mike can make another session
  the lead. A helper is never promoted automatically. (Approved)
- Addresses: `item` is the item and its lead, `item:helper` a helper,
  `item/tab` a tab. (Approved) Today `item/agent` names a pane. So that both
  forms keep one meaning, tabs and panes share one set of names within an item,
  and `item/<name>` finds either. A role that a bay has today, as in
  `item:review`, becomes the name of the helper and of its tab.
- An address does not name a computer. An item has one home computer, recorded
  in the item, so the program finds it. This replaces the `mini:` part that
  run-items-on-another-computer.md adds to bay addresses. (Approved)
- A session's state, such as `building` or `review`, is set with
  `docket state`. The item's mark is worked out from its sessions, as a bay's
  is from its panes today. (Approved)
- The item's title and its State take the place of a bay's description, and the
  background job that writes descriptions ends. (Approved)
- A second agent opened with Option+a reads the item's record and is told that it
  is a helper. A separate key opens a blank agent. (Decided, q2, 2026-12-20)

## Areas and the overseer

- There is one kind of item. An area is an item that has items beneath it. A
  mark says that an item is ongoing and is never finished. (Decided, q3,
  2026-12-20)
- Sessions are not items. There are two separate structures: the tree of items
  says what the work is, and the sessions of one item are the workers that get
  that item done. A helper has no record, level or place in the tree. (Mike,
  q3)
- An area's lead runs when needed: a message from Mike, or a report or question
  from an item beneath, resumes it, and it stops after a time with nothing to
  do. A setting keeps chosen ones, such as the overseer, always running.
  (Decided, q4, 2026-12-20)
- A lead directs the leads of the items directly beneath, and reports to the
  lead of the item above. The overseer is the lead of the top item. (Approved)
  Its session is the one that the desk's row opens today.

## Managing the work (approved 2026-12-29)

### Seeing what runs now

- The list shows one mark for each item, which says who has the next move, as
  now: Mike, an agent, something outside, or nobody.
- `w` in the list shows only the items with a running session or headless
  round, and `w` again shows all.
- `docket running` prints every session and headless round: item, tab, program,
  login, computer, state, and time in that state. `--json` gives the same to
  programs. When the run queue exists, its waiting and running launches appear
  here too.
- The status page of an ongoing item collects what the items beneath it raise,
  as it does now.

### Making sure work closes

The rule: **every open front item has somebody who moves it next.** That is one
of:

- an agent that is working;
- Mike, through an open question or a trial;
- the lead above, through a report that is not handled;
- something outside, through a hold.

The program can work this out for each item from its record and its sessions. A
front item with none of the four is **unattended**. Today that is the mark `○`
or `▷` on a front item, and nothing acts on it.

- After four hours unattended, the program sends one report to the lead of the
  item above, which starts that lead if it is not running. The lead continues
  the item, holds it, pauses it, or closes it. It does not send a second report
  until something about the item changes. (Decided, q11, 2026-12-29)
- A hold names the item it waits for, or a date to look again. When that item
  closes or the date comes, the hold is released, the item's lead is told, and
  the item is unattended if nobody takes it up. A hold with neither counts as
  a hold for seven days.
- An item cannot be closed as finished while an item beneath it is open. The
  command lists the open ones.
- The lead above closes an item whose work is merged, with main passing, no
  open question and nothing unsaved. Mike closes the items at the top level.
  (As now)
- Closing an item closes its tabs, with the checks that closing a docket item
  makes today. A tab that holds something is kept, and the item shows as
  half-closed until it is settled.
- The limit of seven open front items directly beneath an ongoing item stays,
  and so does the review of ideas and paused items every 28 days.

### What a lead may do in its part of the tree

This is the design for the item area-sessions-govern-their-subtree. Mike's
direction of 2026-12-17: the tree is a hierarchy of authority, each lead manages
the items directly beneath it, and each item reports up.

- A lead may create, start, order, hold, pause, land and close the items
  directly beneath it.
- It may read anything further down. It changes an item further down only
  through the lead between them. When there is none running, starting that lead
  is the way to do it.
- It answers what it can for the items beneath it, and passes to Mike only what
  it cannot settle.
- It keeps its State as an overview that Mike can read alone.
- It is called by its item's name, not by a role.

A lead of an ongoing item that has nothing to do stops 30 minutes after its last
turn (Mike decided that it stops, q4; the time is approved with the whole). It does not stop
while text waits in its input box or while a command it started still runs,
other than `docket follow`. When something resumes it within an hour of its last
turn, the same conversation continues. Later than that, a new session starts
from the record, because a long conversation is expensive to load again.

### Priority

Mike settled the rule in run-queue q1 (2026-12-15): launches go in three tiers,
and each area has a share of the machine that he sets. This design gives that
rule one place to be stored, so that nothing keeps a second list:

- The **level** says whether an item is active: front, paused or idea.
- The **order in the list** is the priority among items with the same parent.
  Mike changes it anywhere with `[` and `]`. A lead changes it for the items
  directly beneath it.
- The **share** is a setting of an ongoing item, such as
  `docket set tooling --share 20`. Items beneath it inherit it. This replaces
  the names kept in the load gate's `shares.json`.

`docket priority <item> --json` prints the item's level, its place, its share
and its line of parents. The run queue, the choice of a login by quota, the
order of restarting after a crash, and the list of what needs Mike all use it.
No other program reads docket's files. This matters: the load gate read
`items/<name>/item.json`, and when step 1 named the folders by id, the gate
stopped finding every item's level (seen 2026-12-29).

The run queue and the choice of logins stay as their own items design them
(run-queue, agents-and-logins-by-quota). From this design they get the item and
session that a request names, and `docket priority`.

## One program and one record (decided 2026-12-20, q5, q6, q7)

- Today docket is a Python script of about 4,000 lines that owns the items.
  Bay is a Go program that owns worktrees and tmux, and also the docket view.
  Each runs the other's command. An item's record lists its bays, and a bay's
  record names its item.
- One Go program, grown from bay's code. Docket's commands move into it a group
  at a time, and the docket command keeps working throughout. (Decided, q5)
- The program is named docket. The bay command keeps working during the move.
  (Decided, q7)
- One folder per item holds the item's fields, its written record, its tabs
  with their worktrees, and its sessions. Repositories and hosts are separate
  lists. What tmux shows is worked out from the record.
  (Decided, q6)
- The folder is named by a fixed id, and each item records its own parent and
  place, as run-items-on-another-computer q9 proposes.
- Facts true of one computer only, such as tmux pane ids and process ids, stay
  in a separate file that is not shared with other computers.

### Which file holds which fact

In docket's data folder:

| File | What it holds | Written by |
|---|---|---|
| `items/<id>/item.json` | Name, title, parent, place, level, questions, links, holds. New: ongoing, usual repository, share, home computer, which session is the lead, whether the lead always runs | docket |
| `items/<id>/record.md` | Purpose, State, History, Handoff | docket |
| `items/<id>/sessions.jsonl` | The agent conversations that worked on the item: program, login, conversation id, start and end | docket |
| `items/<id>/sent-reports.jsonl` | The reports the item has sent | docket |
| `items/<id>/tabs/<tab>.json` | One open tab: its name, directory, worktree (repository, branch, PR, merged), and its panes with their programs, logins, states and order. Until step 3 also the bay's role | bay |
| `items/<id>/tabs/closed.json` | The item's closed tabs, in the order they closed | bay |

In bay's data folder, for this computer only:

| File | What it holds |
|---|---|
| `record/whole.json` | This record's own id, where docket's items folder is, and the order of the docks. Until bay stops writing descriptions, also the health of the program that writes them |
| `record/docks/<dock>/dock.json` | The checkout's place, the worktree folder, the default agent and the order of the open bays. From step 3 this is an entry in the list of repositories, and the order of tabs is kept in the item |
| `record/docks/<dock>/state.json` | tmux ids, process ids, times of the last checks, setup steps. From step 3 there is one such file for the computer |
| `record/docks/<dock>/bays/<id>.json` | A bay with no item. Until step 3 |
| `record/docks/<dock>/closed.json` | Closed bays. After step 2, only those whose item docket does not have |
| `record/locks/`, `running/` | The locks, and the list of what runs in each pane |

"docket" and "bay" in the first table are the two programs of today. After step
4 they are one program with one set of locks.

Rules:

- The folder that a tab's file is in is the only record of the tab's item. A tab
  moves to another item by renaming its file, so it is never in two items.
- Until step 3 a tab is a bay, and its file is named `<dock>-<bay id>.json`. In
  step 3 the file takes the tab's number, `b<number>.json`. A tab for the notes
  or a directory takes a number from the same counter. The number names only
  this file; a new worktree's folder is named after its item. A bay with an id
  below 1001, which is unique only within its dock, gets a new number for its
  file and keeps its directory.
- When step 3 renames a tab's file, it writes the address the tab had as a bay,
  such as `labs/b3`, in a field `was`. A command that is given the old address
  finds the tab.
- Each tab's file gives the id of the computer's record it belongs to. Bay
  ignores a tab that belongs to another record, and never changes it. So a
  computer can hold read-only copies of another computer's items.
- `whole.json` gives the place of docket's items folder relative to bay's
  record. So a trial on a copy cannot touch the live tabs: a copy of both
  folders side by side uses its own items, and a copy of bay's folder alone
  stops with an error. The record's id does not give this protection, because a
  copy has the same id.
- A bay with no item keeps its file in bay's own record until step 3, which
  gives it an item. On 2026-12-29 there were four.
- Closed bays move into their items' folders as the second part of step 2. The
  ones whose item docket does not have stay where they are.
- Reading the record must not become slower in a way that the list or the
  monitor shows. Measured on 2026-12-29 by the one-record-per-item session, on
  three copies with 60 reads each, on a busy machine: the fastest read took 3.1
  to 3.4 ms before the move and 11.8 to 14.7 ms after it. The median was 4.1 to
  10.9 ms before and 14.4 to 38.5 ms after. The move is not installed until this
  is repaired. The two places to repair are reading each `item.json` for the
  item's name, and decoding each tab's file twice. Neither repair has been
  tried.

### The move into item folders runs by itself and has no undo command

In step 2, the first bay command after the install moves the live record. Nobody
is asked at that moment.

- It waits until no older bay program runs. An older program then stops with
  the message "install a newer bay".
- It builds the new files in memory, compares them with the present record, and
  stops at any difference.
- It keeps the old record as one file beside the new one.
- No command moves the data back. Going back means restoring that file by hand,
  which loses every change made since the move.

The record moved out of `manifest.json` in the same way on 2026-12-20. The
reason is that no session then works on a record that has not moved. This is a
different move from `docket migrate` in step 3, which Mike starts and can undo.

## Moving today's bays, docks and tmux sessions (approved 2026-12-29)

On 2026-12-29 there were 8 dock sessions in tmux with 128 windows and 132 panes,
103 bays that name an item, and 4 that do not. No terminal was attached to a dock
session: Mike works in the docket view only.

### What each thing becomes

| Today | Afterwards |
|---|---|
| A dock | An entry in the list of repositories, with the same checkout and worktree folder |
| A dock's tmux session | Nothing. One session named `docket` holds the window of every tab on the computer |
| An item's primary bay | A tab of the item, named after its repository. Its agent is the item's lead |
| A bay with a role, such as `collection-naming:helper` | A tab of the same item, named after the role. Its agent is a helper |
| The several bays of one item (six items have them) | The tabs of that item, with the primary bay first |
| A bay for an area | A tab of that ongoing item |
| A bay made with `--dir` | A directory tab |
| A `home` bay | A directory tab on the checkout, in a new item named `<repository>-checkout` beneath the inbox |
| Any other bay with no item | A new item beneath the inbox, with the bay's description as its title |
| A bay of a closed item | A tab of that item, which stays half-closed |
| An item of kind `area` | An item marked as ongoing |
| The desk's window | The top item's lead, set to run always |
| The levels `back` and `shelved` | Unchanged by the move. The item old-levels-review sorts them |

Worktrees stay in their directories, so Claude Code's conversations, setup and
Loom's pointer to a worktree are not affected. Nothing is stopped: a paused item
whose agent runs keeps it until Mike next pauses the item.

### How it is done

`docket migrate` does it for the whole computer at one time, and
`docket migrate --undo` moves it back. (Decided, q12, 2026-12-29)

1. `docket migrate --dry-run` prints the table above with the real names, and
   everything it cannot place. Mike reads it before the move.
2. An agent runs the move on a copy: a private tmux server and a copy of both
   data folders.
3. The real run takes a backup, stops the monitor, and holds the program's locks
   until it ends. Without this, the monitor could see a pane outside its dock's
   session and take it for closed.
4. For each bay it writes the tab's file, moves the window with
   `tmux move-window`, and checks that each pane has the same pane id and process
   id as before. It writes down each move as it is made. At the first difference
   it stops.
5. Windows that bay does not know stay in their old session and are listed. A
   dock's session ends by itself when its last window leaves.
6. The monitor starts again, and `docket doctor` compares tmux with the record.

`docket migrate --undo` moves the windows back from the list written in step 4,
and writes each bay's file again from its tab as the tab is then, so that later
changes are kept. It is offered until the first tab is created or closed after
the move. The backup is for a failure that undo cannot repair. A run that was
cut off continues when the command is given again.

Tried on 2026-12-29 on a private server with tmux 3.7b: a window with two panes,
which was also linked into a second session as the docket view does, was moved to
another session and back. The program in it went on running, the window, pane and
process ids stayed the same, the link stayed, and the empty session ended.

### Which references stay valid

Mike asked on 2026-12-29 whether existing references to the windows stay valid.
Those that use an id, a bay's address or a directory do. Those that use the name
of a tmux session do not.

| Reference | After the move |
|---|---|
| A tmux window id or pane id, such as `@12` or `%266`, and `$TMUX_PANE` in a running program | Valid. The ids do not change until the tmux server restarts, as now |
| A bay's address, such as `labs/b3` | Valid in every command that takes a bay, by the `was` field |
| A worktree's path, a Claude Code conversation, a process id | Valid. None of them changes |
| A tmux target with the dock's session, such as `labs:3` or `labs:b3` | Not valid. tmux answers "can't find session". It does not reach another window, because no session is named `docket` before the move |
| `tmux attach -t labs` | Not valid, for the same reason. The docket view takes its place |

What bay and docket themselves hold is changed so that nothing depends on a
session's name:

- Bay's code that finds a window through its dock's session uses the window's
  id. This is part of tabs-on-screen.
- `docket migrate` rewrites the top item's link to the desk's window
  (`_docket-desk:desk`). It turns an item's link to a dock into the item's usual
  repository. On 2026-12-29, 15 open items had such a link.
- The window and pane ids in bay's record, the ids in the list of running
  sessions, and the window id that the status line gives to bay stay correct. The
  session names in that list are written again when the monitor starts.
- A question, decision or report in docket names the bay and the conversation
  that asked, and not a window. The `was` field finds the tab.
- `docket migrate --dry-run` also searches the open items' records, the agent
  instructions and the tmux settings for targets that name a dock's session, and
  lists them. A search on 2026-12-29 for tmux targets (`-t`) that name a dock
  found none in any of these. An agent corrects the ones in records. Mike
  approves changes to his instructions.

A tmux command that an agent gives without a target acts on the session's
current window, and not on the agent's own. The move does not cause this: a
window that was never moved does the same. But one session then holds every
window, so such a command can reach the window of any item, and not only one of
the same dock. The instructions for agents say to give `-t "$TMUX_PANE"`.

Tried on 2026-12-29 on private servers with tmux 3.7b, with one window moved
between two sessions: each kind of tmux reference in the table except
`tmux attach`, and commands without a target in a moved window and in one that
was not moved.

### Bay ids in what is already written

Records, history lines, topics and commit messages that name a bay are not
changed. `docket at bay labs/b3`, `docket show labs/b3` and any command that
takes a bay find the tab by its `was` field, also after the tab has closed.
Where docket shows which bay asked a question, it shows the item and session.

## What changes elsewhere (approved 2026-12-29)

Both forms work from the day of the move until the old form is removed. The
`bay` command stays as a second name for the program, and each old command does
what the table in the next section gives for it. When an agent uses an old
command, the output ends with one line that names the new one. The program
counts the use of old commands. When none was used for 14 days, the old form is
proposed for removal.

Files in `~/.config/agent-instructions` are Mike's. The step that needs a change
there drafts it, and he approves it.

| What | Today | Afterwards | Changed in step |
|---|---|---|---|
| `docket.md`, finding the item | `bay pwd`, then `docket at bay <dock>/<bay>`, then `docket site` | `docket show` with no name shows the session's own item. A session always has one | 3 |
| `docket.md`, names used to Mike | The item, or the item with dock and bay | The item, `item/tab` or `item:helper` | 3 |
| `docket.md`, states and closing | `bay state`; "set the bay's state" | `docket state`; the same words | 3 |
| `docket.md`, installing | "Never install bay" | The same rule for `docket` | 5 |
| `area-session.md` | The session of an area | The lead of an item with items beneath it, with the authority given above. The file keeps its name until step 5 | 3 |
| `global.md`, load gate labels | `<bay>: <what>` | `<item>: <what>` | 3 |
| `topics.md`, the agent's name on the topics board | `mike-{dock}:{bay}` | `mike-{item}`, and `mike-{item}:{helper}` for a helper. Old comments keep their names | 3 |
| Skills `bay`, `docket` and `stage-loop` | Bay and docket commands | One skill, `docket`; `bay` points to it; `stage-loop` says "tab" | 3, 5 |
| `CLAUDE.md` in each worktree folder, `CLAUDE.local.md` in each checkout | "Run `bay agent-guide`" | "Run `docket agent-guide`" | 5 |
| Claude settings of both logins | Hooks `bay agent-session`, status line `bay quota statusline`, allowed command `bay describe` | The same commands under `docket`. The old ones work, so running sessions are not affected | 5 |
| `~/.tmux.conf` | Bay's keys, which act only in a session with bay's marker; `status-right` | Written again by `docket setup`. The marker is set on the session `docket` and on the view's sessions | 3 |
| `~/.zshrc` | `bay completion zsh` | `docket completion zsh`, for the whole program | 5 |
| The status line of a dock's session | Bay's name, branch and PR | The header of tabs, and the branch and PR of the tab shown | 3 |
| The monitor | Watches each dock's bays; closes a bay 60 seconds after its last pane ends | Watches each item's tabs. A tab stays when its last pane ends, as decided. It closes with Option+W, with its item, or when an agent removes a merged worktree | 3 |
| The load gate | Reads `items/<name>/item.json` and `shares.json`, and the dock | Uses `docket priority`. This is needed now, before the other steps | Now |
| Loom's pointer to a worktree | `loom-worktrees/b<number>` | The same directories | None |
| Config `~/.config/bay/config.toml` | `[docks.<name>]` | `[repositories.<name>]`; the old name is still read | 3 |
| `.bay.toml`, `.bayignore`, `.worktreeinclude` in a repository | Read by bay | The same files, and also `.docket.toml` and `.docketignore` | 5 |
| Data folders `~/.local/share/bay` and `~/.local/share/docket` | Two folders | Two folders until step 5, then one, at docket's place. `DOCKET_STATE` still names it | 5 |
| Backup and restore | Two folders with two locks | One copy that holds both locks, since a tab's file is then in docket's folder | 2 |
| `bay recover` | A window for each bay, in its dock's session | A window for each tab, in the session `docket`. The order of starting agents is the same | 3 |
| Pane layer and Rex | Groups are dock sessions | One group for the computer. The Rex session that pane-layer.md names `bay` is named `docket` | 3 |
| Items on another computer | `bay start --host`, and addresses such as `mini:loom:b100` | `docket start <item> --host mini` sets the item's home. Other commands find it from the item | With its own item |
| The repository `commonfabric/bay` | | Renamed to `commonfabric/docket`. GitHub forwards the old address. Mike does the rename | 5 |

## How each thing done today is done afterwards (approved 2026-12-29)

### For Mike, at the keyboard

| Today | Afterwards |
|---|---|
| Option+c, a new bay with a shell | Option+c, then the text or an empty line. Option+C, w for one more worktree in the same item |
| Option+C, a new bay with an agent | The same as Option+c, which starts an agent |
| Option+a, Option+s, Option+e | The same, in the tab shown |
| Option+A and Option+S, a second window on a bay | Another pane in the tab. Option+A opens a blank agent; Option+S goes away |
| Option+E, an editor on the whole dock | An editor on all of the item's worktrees |
| Option+o, then a letter for a program | The same: that program as a helper in the tab shown. With Shift, a blank agent |
| Option+o, b, then a letter | Option+c, with Option+o and the letter in its line |
| Option+o, h, then a key, for the main checkout | Option+C, d and the repository's name, then Option+a, Option+s or Option+e |
| Option+h and Option+l, between the list and the window | Option+H and Option+L, or Option+d. The small letters move between the item's tabs |
| Option+j, Option+k, Option+J, Option+K | Exchanged: the small letters move between items and the capitals between panes |
| Option+r, Option+g | The same |
| Option+H and Option+L, the pane left or right | The list or the item, which are the panes to the left and right |
| Option+w, Option+W, Option+z | As "Keys" says |
| Option+/, a bay's description | Option+? shows the item's status page, as now. Option+/ searches |
| Option+p, bay's command palette, which the view does not offer | A palette of docket's commands that acts on the item shown |
| `S` in the list, a session for the item | Starts, resumes or goes to the item's lead. Option+a adds a helper |
| `B`, `X` and `↳` rows, for an item's bays | Gone. The header shows the tabs, and Option+W closes one |
| `x`, `>`, `<`, `[`, `]`, `N`, `R`, `C`, marks and the hotlist | The same. `>` from front to paused also stops the item's agents, and asks first when one is working |
| Attaching a terminal to a dock's session | `docket open <item>` shows one item's tabs in any terminal |

### On the command line

A tab is named by `--tab`, and an item by its name. Without them a command acts
on the caller's own.

| Today | Afterwards |
|---|---|
| `bay new` | `docket new --start "<work>"`, or `docket tab new` for one more worktree |
| `bay new --branch`, `--dir` | `docket tab new --branch <branch>`, `--pr <number>`, `--dir <path>` |
| `bay start <item>`, `--role`, `--show` | `docket start <item>`, `--helper <name>`, `--show` |
| `bay spinoff` | `docket new --start --from-here`, which also takes the messages of the topic |
| `bay close <id>`, `--force` | `docket tab close [<item>/<tab>]`, `--force` |
| `bay close --done`, `--clean`, `--all` | Not needed: closing the item closes its tabs. `docket doctor` lists tabs that are merged and hold nothing |
| `bay tidy`, `bay clean-review` | `docket tab tidy`, `docket tab clean-review` |
| `bay item`, `bay role`, `docket site <item> bay` | Not needed. `docket tab move <tab> --to <item>` moves a tab |
| `bay rename`, `bay describe` | `docket rename`, `docket set --title`. `docket tab rename` for a tab |
| `bay state` | `docket state` |
| `bay show`, `bay pwd` | `docket show` for the item; `docket tab show`; `docket pwd` for the caller's item, tab and pane |
| `bay ls`, `bay tree` | `docket tab ls`, and `docket tree --tabs` for all items |
| `bay go`, `bay next`, `bay prev`, `bay sf go`, `bay sf next`, `bay sf prev` | `docket go <item>[/<name>]`, with `--next-waiting`; the keys for the rest |
| `bay home` | `docket tab new --dir <repository>` |
| `bay agent`, `bay shell`, `bay edit` | `docket agent`, `docket shell`, `docket edit` |
| `bay sf new cmd "<command>"` | `docket run "<command>"`, in a new pane of the tab |
| `bay sf close`, `restore`, `rename`, `ls`, `show` | `docket pane close`, `restore`, `rename`, `ls`, `show` |
| `bay sf carry-on`, `bay sf move` | `docket pane carry-on`, `docket pane move` |
| `bay agent <program> --headless` and `wait`, `show`, `ls`, `stop`, `bring-back`, `remove-clone` | The same under `docket agent`. A round belongs to the item, and starts from the tab's worktree |
| `bay who`, `bay peers` | `docket who <item>[:<helper>]`, `docket peers` |
| `bay docket view`, `status`, `tell`, `check` | `docket view`, `docket status`, `docket tell <item>`, `docket check` |
| `bay dock new`, `init`, `show`, `ls`, `rename`, `sync` | `docket repo add`, `init`, `show`, `ls`, `rename`, `sync` |
| `bay dock tree` | `docket tab ls --repo <repository>` |
| `bay dock close` | `docket repo remove`, which refuses while a tab uses the repository |
| `bay dock recover`, `bay recover`, `bay running` | `docket recover`, and `docket running --saved` for the list saved before a crash |
| `bay prepare` | `docket tab prepare` |
| `bay quota`, `bay backup`, `bay monitor`, `bay doctor`, `bay config`, `bay setup`, `bay completion`, `bay version`, `bay agent-guide`, `bay palette`, `bay status-line` | The same words after `docket`. `docket doctor` makes both programs' checks |
| `docket capture`, `docket idea` | `docket new`, `docket new --idea` |
| `docket desk` | `docket start` on the top item |
| All other docket commands | The same |

JSON output keeps its present fields under the old command names. Under the new
names it has `item`, `tab` and `pane` in place of `dock`, `bay_id` and
`surface`.

### Things an agent does

| Today | Afterwards |
|---|---|
| Learns what it works on from `bay pwd` and `docket at bay` | Is told its item, its tabs and whether it leads. `docket show` prints the same |
| Keeps the bay's description and state, and the item's State | Keeps the item's State and its own state word. A helper keeps only its own state word |
| Works on a second repository by asking for another bay with a role | Runs `docket tab new --repo <name>` in its own item |
| Starts a reviewer with `bay start <item> --role review` | `docket start <item> --helper review --new-worktree` |
| Closes its bay when done | Reports that the item can close. The lead above closes it, and its tabs go with it |
| Messages another session by its bay | `docket who <item>` gives the address, whichever computer and login it is on |

## Getting there (decided 2026-12-20, q9; detail added 2026-12-29)

Each step leaves both commands working. Each is one item or more.

1. Fixed ids for items, with each item recording its own parent and place.
   Merged and installed 2026-12-28.
2. One record: an item's folder holds its tabs, worktrees and sessions. Bay
   reads and writes them there, and its own record keeps only facts true of
   one computer. The two records of which bay belongs to which item end. (Item
   one-record-per-item)
3. On screen, in three items that can go on at the same time after step 2:
   - tabs-on-screen: one tmux window per tab, the header, the keys, opening
     agents, shells and editors, and `docket migrate`. It is built on the pane
     layer (pane-layer.md), and it renames the view's sessions as that document
     says.
   - A new item, creating items in one step: `docket new`, Option+c, and the
     list of repositories. Until the move, `docket new --start` makes a bay.
     After the move, `bay new` makes an item.
   - A new item, leads that keep work moving: unattended items, holds that end,
     leads that start and stop when needed, `docket priority` and shares, and
     the new text of area-session.md. It takes over
     area-sessions-govern-their-subtree.
4. Docket's commands move into the Go program, a group at a time, reading
   commands first. The Python script then only forwards, and is removed. (Item
   docket-commands-in-go) It can go on at the same time as step 3. A command
   that is new in step 3 is written in Go from the start.
5. The program takes the name docket; `bay` stays as a second name for a time.
   The data folders, config, hooks and repository are renamed. (Item
   rename-to-docket)

The load gate's use of docket's files is repaired now, without waiting for a
step. The run-queue design resumes after step 2, since a request then names an
item and a session.

Mike tries step 3 before it lands: the tabs and keys on a copy with its own tmux
server, then `docket migrate --dry-run` on the real data.

## Considered and rejected

- Worktrees owned by the item that outlive their tabs: they pile up unseen,
  and need a separate panel to manage.
- Equal sessions in one item that all update the record: conflicting states.
- One window per item with panes from several worktrees: crowded.
- Worktrees as rows in the item list: mixes what the work is with where it
  happens.
- Asking which worktree to use each time an agent, shell or editor is opened:
  the tab that is shown already says it.
- Option+h and Option+l as one row of list, tab 1, tab 2 (decided 2026-12-17): it
  mixes moving the keyboard with changing what is shown, and the list is several
  presses away from a later tab. (q22)
- Keys in the config for every command: only the agents differ from one user's
  config to another's, and the help must match the keys.
- Letters given to agents automatically: they would change when an agent is added.
- A tmux menu in place of the popup: when the program makes it, a letter typed
  quickly falls into the pane beneath (tried on 2026-12-29). When it is written
  into tmux beforehand, it is out of date after a change of the config.
- Keys for the main checkout of a repository: it is one directory among others,
  and Option+C, d opens any of them.
- Different keys for areas and for other items: an area is an item (q3), and Mike
  would have to look at the kind of a row before each key.
- Naming a worktree's folder by the item's fixed id: nobody can read it.
- Naming a new worktree's folder by a number, as today: it is never wrong after
  a rename, but it does not say what the worktree is for. (q10)
- A separate priority field: the level, the order in the list and the share of
  the machine already say it, and a fourth value could contradict them.
- Resuming an unattended item's own session: it would also restart work that
  should be paused or closed. (q11)
- Only showing unattended items to Mike: he would have to act on each one. (q11)
- Letting other programs read docket's files: the load gate broke in that way.
- Moving the bays one repository at a time: the list, the keys and the monitor
  would have to support both structures until the last one has moved. (q12)
- Restarting every session in its new place during the move: it would
  interrupt the agents that are working, and moving the windows does not.
