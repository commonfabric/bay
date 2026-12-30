# One design for bay and docket

Captured 2026-12-20, from discussion with Mike from 2026-12-17 to 2026-12-20
(docket item one-coherent-design-for-bay, questions q1 to q9). Nothing is
built. "Decided" marks what Mike agreed to. "Proposed" marks what was put to
him and settled only as part of the whole; each step's item may ask again
before it builds it.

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
- **Host**: a computer that holds worktrees and runs sessions. Each item has one
  home computer, inherited from its area unless set; all its tabs, worktrees and
  sessions are there, and it moves whole and rarely. (Decided, q8, 2026-12-20:
  this keeps items small enough not to need two computers.)

Docks and bays go away as concepts. (Proposed; follows from Mike's direction)

## Tabs (decided)

- A tab is a saved record, shown as one tmux window. Its panes are stacked top
  to bottom. The record and its worktree survive a tmux crash, a restart of
  the machine, and the exit of an agent. A tab with nothing running stays in
  the header; selecting it offers to resume its agent or open a shell.
- The directory is a worktree, the item's notes folder, or another directory.
- The header of tabs always shows, even for one tab.
- Tabs are not rows in the item list.
- The notes tab exists only when opened, and is easy to open.
- An item with no tabs shows an "empty" tab that says how to open each kind.
  The status page shows only in status mode.
- Pausing an item stops its agents and keeps its tabs.

## Keys

- Option+h / Option+l: one step along the row list, tab 1, tab 2, ... (Decided)
- Option+[ / Option+]: reorder tabs. (Decided)
- Option+j / Option+k: move between panes. Option+J / Option+K: move between
  items. (As today)
- Option+a / Option+s / Option+e: agent, shell, editor in the current tab.
  (Proposed)
- Option+c, then w, n or d: a new tab for a worktree, the notes, or another
  directory. (Proposed)
- Option+w: close the pane. Refuses on the last pane when the worktree has
  uncommitted changes or unpushed commits. (Decided)
- Option+W: close the tab and remove its worktree. Asks for a second press
  when nothing would be lost; otherwise shows what would be lost and asks.
  Closing a tab on a plain directory never deletes files. (Decided)
- Option+z: restore the last closed pane or tab. Unsaved work is saved in the
  local repository for 30 days before a worktree is removed, so this restores
  it too. Files that git ignores are not saved. (Decided)

## New worktrees

The prompt is filled in with the area's usual repository and a new branch named
after the item, from the latest main. It also takes an existing branch or a PR
number. (Proposed)

An agent can add a worktree to its own item without asking, which adds a tab.
It can remove one that is merged and holds nothing unsaved. Anything that would
lose work needs Mike. (Decided)

## Repositories (proposed)

One list, separate from items and areas. Each entry has a name, the place of
the checkout on each host, the place of its worktrees, its main branch and its
setup steps. Today's docks provide the first list. An area can name its usual
repository, and items beneath it inherit that.

## Creating items (decided)

- Mike describes work to an area's or the overseer's session. It creates and
  places the item right away and tells him where. It asks only when it cannot
  tell whether the work belongs to an existing item. (That last condition is
  proposed.)
- Creating an item starts a session only when chosen: start, or only note it.
- A key in the list creates an item directly under an area. (Proposed)

## Sessions in an item

- Each item has one lead session. It keeps the item's record, carries the work
  to its merge, and receives Mike's answers and messages to the item. Other
  agents are helpers: they may ask questions and add history, and do not
  rewrite the state. (Decided, q1, 2026-12-20)
- A half of the work that is big enough to need its own record becomes an item
  beneath. (Decided with q1)
- The first agent started in an item is its lead. Mike can make another session
  the lead. A helper is never promoted automatically. (Proposed)
- Addresses: `item` is the item and its lead, `item:helper` a helper,
  `item/tab` a tab. (Proposed)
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
  lead of the item above. The overseer is the lead of the top item. (Proposed)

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

## Getting there (decided 2026-12-20, q9)

Each step leaves both commands working, and each is its own item.

1. Fixed ids for items, with each item recording its own parent and place.
   This is the change run-items-on-another-computer q9 proposes, and it can
   land first.
2. One record: an item's folder holds its tabs, worktrees and sessions. Bay
   reads and writes them there, and its own record keeps only facts true of
   one computer. The two records of which bay belongs to which item end.
3. Tabs on screen: one tmux window per tab, the header, and the keys above.
   Starting work means creating an item; `bay new` goes away.
4. Docket's commands move into the Go program, a group at a time, reading
   commands first. The Python script then only forwards, and is removed.
5. The program takes the name docket; `bay` stays as a second name for a time.

Steps 3 and 4 depend only on step 2 and can go on at the same time. The
run-queue design resumes after step 2, since a request then names an item and
a session.

## Considered and rejected

- Worktrees owned by the item that outlive their tabs: they pile up unseen,
  and need a separate panel to manage.
- Equal sessions in one item that all update the record: conflicting states.
- One window per item with panes from several worktrees: crowded.
- Worktrees as rows in the item list: mixes what the work is with where it
  happens.
