# Running some items on another computer: a proposal

Written 2026-12-14 for the docket item `run-items-on-another-computer`. This
is a proposal. Nothing in it is built.

Terms used here:

- An **item** is one piece of work in docket, the list of Mike's work. Each
  item has a record (state, history, questions) in docket's store.
- A **bay** is a git worktree with its tmux window, where one item's agent
  session runs. Bay, the program, keeps a record of all bays.
- The **laptop** is Mike's MacBook Pro (10 cores, 32 GB memory), where all
  work runs today.
- A **host** is another computer that runs some items' bays.

## Summary

Running some items on a host would help. The measurements below show that
memory, not CPU, is what holds work back on the laptop. Most of the memory
is used by programs the agents start, such as Loom's services and browsers,
not by the agents themselves. An item moves all of that with it when its
bay runs on a host.

The proposed design keeps one record and adds one step to messages:

- Each item's record is owned by one computer, which alone writes it.
  Every computer keeps a read-only copy of the other computers' items.
  Each item has a fixed id under its name, so it can be renamed or moved
  without changing any other item.
  A docket service on each computer sends the changes to its own items to
  the other computers, and receives theirs. A computer that is
  disconnected keeps working on its own items.
- Each computer runs its own bay, tmux server, load gate and agents.
- A bay address gains a host part, such as `mini:loom:b100`. To deliver a
  message to a session on a host, bay runs the same bay command on that
  host over SSH, and the host delivers it as it does today.

This is the same mechanism that already lets sessions under two Claude
logins reach each other on the laptop: an address names a place (a bay or
an item), and bay finds the session there and chooses how to reach it. A
host adds one more way to reach it: SSH to the host, then the local way.

The host should be the Mac mini that the docket item `mini-host` proposes
to buy (its question q5). This proposal does not ask that question again.

## Would it help

Sources: the load gate's record of every launch and hold
(`~/.local/share/load-sampler/holds.jsonl`) and the load sampler's sample
of the whole machine each minute (`samples-*.jsonl`), from 2026-11-30 to
2026-12-14 08:20 (14.3 days).

### How often load holds work back

The load gate decides, before an agent starts a test, build, browser or
subagent, whether the laptop has room. It holds the launch while 8 or more
cores are busy or memory is short.

- 6,744 launches went through the gate. 1,403 of them (21%) waited first.
- Waits of 2 hours or less added up to 166 hours. The median wait was 2.2
  minutes under the present rule.
- At least one launch was waiting during 75 of the 344 hours (22% of the
  time).
- A further 1,955 launches were refused by a single check
  (`load-gate --check`, which agents use before they start a subagent).
  These are not counted in the waiting time. About 90 a day were refused
  under the present rule.
- 24 waits were longer than an hour, and add up to 212 hours. Four of them
  lasted about 44 hours each, from 2026-12-08. These are most likely
  launches whose session stopped while waiting, so they are left out of
  the figures above.

These figures count only launches that go through the gate. They do not
count work that was never started because the laptop was slow. Agent
sessions themselves are started without the gate.

### What holds it back

Memory is the limit, not CPU.

- While a launch was waiting, the median was 5.7 busy cores of 10. At
  other times it was 3.8.
- While a launch was waiting, the median rate at which memory pages came
  back in from swap was 8,765 a minute. At other times it was 528 a
  minute, which is 17 times less.
- 8 or more cores were busy in only 6% of minutes.
- Swap in use had a median of 11.8 GB, on a machine with 32 GB of memory.
- At 08:20 on 2026-12-14, the memory footprint of all processes (as `top`
  counts it, with compressed and swapped pages) was 62.6 GB.

The mini-host review of 2026-12-01 found the same: work was held at a median
of 51% CPU, with four times the usual swapping.

The gate's memory rules seldom fire: in 96 of 3,441 holds. They test free
memory under 30% and more than 2,000 swap-ins a second. Free memory stays
near 42% because macOS compresses memory instead of freeing it. So the
gate holds mostly on busy cores, and the busy cores include the system's
time spent compressing memory and swapping.

### Which kinds of work use the memory

Memory footprint by program at 08:20 on 2026-12-14:

| Program | Footprint | Processes | What it is |
|---|---|---|---|
| Deno | 17.9 GB | 48 | Mostly Loom's services: a local Loom for main, one for the `rapids` channel, and one for each worktree that has Loom running for a trial |
| Chrome | 13.0 GB | 76 | Mike's own browser, and browser tests |
| Claude Code | 9.6 GB | 78 | Agent sessions, about 125 MB each |
| Python | 5.6 GB | 27 | Loom's daemon, one for each running Loom |
| tmux | 3.9 GB | 2 | The shared tmux server, mostly scrollback |
| llama-server | 2.7 GB | 4 | Loom's local embedder |

Each running Loom (its Python daemon, its Deno services and its embedder)
holds about 3 to 6 GB. Several stay up for hours or days.

CPU in the minutes with 8 or more cores busy, in mean cores:

| Kind | Cores |
|---|---|
| Not attributed: processes that start and end between two samples, and the system's own time | 4.6 |
| Loom's daemon | 0.75 |
| macOS system processes | 0.64 |
| Python (Loom's services and test workers) | 0.62 |
| Deno | 0.44 |
| Claude Code | 0.37 |
| Bay | 0.34 |

Half of the CPU is not attributed. The sampler reads each process's
CPU time once a minute, so builds, test workers, git and other short
commands fall between two samples. The system's time spent compressing
memory falls there too.

### What this means for moving work

- Agent sessions are small: about 125 MB and less than a hundredth of a
  core each. Moving only the agent would save little.
- The programs an agent starts are large: a Loom for a trial, a browser
  test, a build. These run in the item's worktree, on the computer where
  the item's bay is. Moving the bay moves them.
- Loom's pytest runs already go to the test fleet. That moves tests, but
  not the Loom services that trials and browser tests need. The samples
  cannot show how much load that move removed, because test workers run
  as plain Python processes.
- The items that would free the most memory on the laptop are those that
  run Loom or browsers. Moving three such items would free about 10 to 18
  GB. That is about as much as the 11.8 GB of swap in use at the median.

A cheaper step is possible without a host: stop the Loom services of items
that have been idle for some time. This would free the same kind of memory.
It does not add capacity, so it limits how many such items can run at once.

## What a moved item needs

Each row is state that sessions share on the laptop today.

| State | Where today | What a host needs |
|---|---|---|
| Docket's store: items, records, questions, reports | `~/.local/share/docket`, plain files, written by every session | Each computer writes the items it owns, and keeps a read-only copy of the others. See "Docket's state on several computers". |
| Bay's record of docks, bays and panes | `~/.local/share/bay/manifest.json` | Each computer keeps its own record of its own bays. The laptop's bay asks each host's bay for its bays when it needs them. |
| The tmux server | One server on the laptop; bay and `docket tell` type into its panes | Each host has its own server. Messages reach it through bay on that host. |
| Claude Code and Codex conversations | `~/.claude/projects`, `~/.codex/sessions` | Each computer keeps the conversations of the bays it runs. Moving an item copies its conversation file, which the item `any-login-runs-any-item` showed works. The home folder must be `/Users/mike` on the host, because conversations are filed by worktree path. |
| Claude Code's message sockets | `/tmp/cc-socks/<pid>.sock`, one per session | Local to each computer. Bay on the host uses them. |
| The load gate and its record | `~/.local/bin/load-gate`, `~/.local/share/load-sampler` | Each computer runs its own gate and sampler, and measures itself. |
| Worktrees and their files | `~/projects/<dock>-worktrees/bN` | Each computer has its own worktrees. Branches go through GitHub. Work that is not pushed stays on the computer that runs the bay. |
| Agent instructions, skills and memory | `~/.config/agent-instructions` (no git remote), `~/.claude/skills`, `~/.claude/projects/*/memory` | A copy on each host, kept the same. This needs a copy step, such as a git repository for the instructions. |
| Programs | `bay`, `docket` (a link to docket's main checkout), `load-gate` and others in `~/.local/bin` | Installed on each host. `docket` on a host is a short script that runs `docket` on the laptop. |
| Logins and keys | macOS keychain, `~/.ssh`, `gh` | Set up by hand on each host. The keychain is locked in an SSH login; mini-host's setup script unlocks it once per login. |
| Loom's services | launchd jobs in the person's graphical session | A graphical login must stay open on the host (mini-host's README describes this). |
| Real personal data | Loom's primary instance and connector stores, on the laptop | Stays on the laptop. Items that need it do not move. |
| The topics board and the GitHub webhook relay | Services on the tailnet | Already reachable from any computer on the tailnet. |

## How sessions on different computers talk

What exists today, all on the laptop:

- Claude Code's `SendMessage` to a socket address that `bay who` gives. It
  works across both Claude logins.
- Bay typing a line into a pane through tmux (`bay docket tell`, used for
  area sessions).
- Docket's store as a shared record: reports to an area, questions,
  records. Every session reads and writes it.

None of the first two reaches another computer. Docket's store does not
either, because it is files on the laptop's disk.

Three ways to cross computers were considered:

1. **Bay over SSH.** An address gains a host part. `bay who`, `bay docket
   tell` and a send command run on the host over SSH, and the host
   delivers the message with the way it has today. Docket's store stays
   the shared record. New code: a host part in addresses, an SSH step in
   the commands that deliver, and a list of hosts in bay's config. SSH
   runs over the tailnet, which every computer of the team already joins.
2. **A message service on the tailnet.** Every session connects to a
   service and receives the messages addressed to it, as the GitHub
   webhook relay sends events. This needs a new service that stays up, a
   way to give each session its messages, and a store for messages that
   arrive while a session is not connected. It would also need a
   replacement for docket's store, or docket would have two places to
   read.
3. **Claude Code's Remote Control.** Claude Code can list and message
   sessions of the same Claude account on other computers. It does not
   cover the second Claude login or Codex, and it does not reach panes
   that are not Claude sessions.

Mike chose the first way on 2026-12-14 (this item's q3). It needs no new service. It reuses
bay's present addresses, which already hide the login and the program. A
message service is worth reconsidering if there come to be many hosts, or
a host that cannot be reached by SSH.

The second way and the first can both serve "a board every session reads
and writes". Docket's store already is that board for items. The topics
board already is that board for the team.

## How Mike sees, types into and recovers a session on a host

**Seeing.** The docket view lists every item, wherever it runs, because the
store is shared. For an item on a host, the view shows the host's name.
Its marks (for example, an agent waiting) come from the host's bay,
read over SSH on a slower cycle than local bays.

**Typing into a session.** Opening an item on a host opens a Ghostty
window on the laptop that attaches to the host's tmux over SSH
(`ssh -t <host> tmux attach -t <dock>`). It is a window of its own, not a
pane inside the laptop's tmux, so the two tmux servers do not both read
the same keys. Every key goes over the network; over a home connection
this is barely noticed.

**Recovering.**

- The host restarts: `bay recover` on the host rebuilds its windows and
  resumes its agents, as on the laptop today. Someone must log in to the
  host's graphical session again for Loom's services.
- The host is lost: `bay backup` on the host copies its state to the same
  restic repository as the laptop, and `bay backup restore` puts it back
  on another computer.
- The laptop is closed or offline: the host's sessions keep working, and
  write their own items' records as usual. Writes to items the laptop owns
  wait in the host's queue until the laptop is back.
- An item moves back to the laptop: the same steps as moving it to a
  host, in the other direction.

## Docket's state on several computers

Mike's answer on 2026-12-14 (this item's q2): a service should manage
docket's state, and each computer should reach it. Items on each computer
must make progress while that computer is disconnected. He does not want
a two-way merge, and he would like shared state kept in one place,
without blocking on it when it is not on the local computer.

### Each item has one owner and a fixed id

Each item is owned by exactly one computer. The owner is the only
computer that writes the item's records. So two computers never change
one item, and there is nothing to merge.

- A new item is owned by the computer where it was created.
- An item that moves to another computer (stage 3) passes its ownership
  with it. The move needs both computers connected.

Each item also gets an id when it is created: a random string of 16
characters, made on the computer that creates it, such as
`k3vx2m7d4p8w1zrt`. Two computers that cannot reach each other can each
make ids, and the chance that two ids are the same is too small to
matter. The id never changes. The item keeps it when it is renamed and
when it moves to another computer.

The name stays what Mike and agents type. The id is what docket uses
underneath:

- The item's folder is `items/<id>/`. Docket finds an item's id from
  its name by reading every item's record when a command runs.
- Every place where one item refers to another uses the id: a child's
  parent, a hold on another item, a question another item points to.
- So renaming an item writes only that item's record. Today a rename
  also rewrites its parent's order and its children's parent, which are
  records another computer may own.
- A renamed item keeps its old names as other names. A command that
  gives an old name still finds the item, and docket says what it is
  called now.

An item is never named or addressed by its computer, because it can move.
A bay is: a bay stays on the computer where it was made, and moving an
item makes a new bay. So bay addresses gain a host part, and item names
do not.

### A service on each computer

Each computer runs a docket service. It does two things:

- It sends each change to an item it owns to every other computer. The
  other computers keep these items as a read-only copy, beside their own.
- It sends writes to items another computer owns to that computer, and
  applies the writes that other computers send for its own items.

The service moves changes over SSH on the tailnet, as the rest of the
design does. While a computer is disconnected, its outgoing changes and
writes wait in a queue. They are sent, in order, when it is connected
again.

`docket` reads its own items and the copies together. The docket view
shows, for each other computer, how old its copy is.

### One tree, with no owner for its shape

Mike asked (this item's q7) whether each computer needs its own root, and
a way to join the roots. It does not, if the shape of the tree is kept
in the children and not in the parents:

- A child records its parent. Its owner writes that, so a new item
  appears under its area on every computer as soon as its change
  arrives, whichever computer owns the area.
- A child records its own place among its siblings, as a sort key: a
  string that sorts between the keys of the two siblings it was put
  between. Moving an item up or down writes only that item. Today the
  parent keeps the order as a list, which only the parent's owner could
  change.
- A report to an area is kept in the reporting item, not in the area.
  The area's session reads the reports of the items beneath it.

So every computer builds the same tree from the items it knows. A
computer that is cut off still has the whole tree: its own items as they
are, and the others as they were when it last heard from them. The root
and each area are items like any other. Their own records (state,
history, questions) are owned by the computer where they were created,
and move with their session as any item does. No computer owns the shape
of the tree.

Two computers can move two siblings to the same place while cut off from
each other. Both get a valid key, and the order between the two is set
by their ids. Nothing is lost and nothing is merged.

### Writes to an item another computer owns

Some commands still write to an item the session does not own:

- answering a question (Mike on the laptop, for an item on the mini);
- `docket log`, `docket link`, `docket release` or `docket close` on
  another item.

These are sent to the owner and applied there. The sender is told that
the write is waiting for the owner. When the owner refuses a write (for
example, a second answer to a question already answered), the refusal
comes back to the sender. Each of these writes is about an item whose
own session runs on the owner. While the two computers are cut off, that
session goes on with work that does not need the write, as it does
while any answer is outstanding.

### Names that clash

A new name is checked against every item the computer knows: its own and
its copies. That check works while the computer is cut off. But two
computers that cannot reach each other can each give a new item the same
name. The clash shows when their changes meet.

The clash is settled by a rule that every computer applies the same way,
without asking any other computer:

- All computers have the same list of the participating computers, in
  order, such as `laptop`, then `mini`. A computer that joins is added at
  the end. The list changes only when a computer joins, which someone
  does by hand.
- Of the items that share a name, the one owned by the computer earliest
  in the list keeps the name.
- The owner of each other item renames it, by adding `-2`, `-3` and so
  on, and logs the rename in its history. Only that owner writes the
  item, as for any change. Until the rename arrives, a command that
  gives the shared name refuses, and lists the items by their id and
  computer.

Mike suggested a list like this in his answer to q6. The list decides
which computer gives way. It does not need any computer to be reachable.

`main-red-<repo>` claims depend on names. Today docket refuses a second
item with the same name, so only one session gets the claim. Across two
computers that cannot reach each other, no rule can keep that true
without stopping one of them. With the rule above, both sessions get a
claim while cut off. When their changes meet, the claim on the computer
earlier in the list keeps the name. The other session is told that its
claim was renamed, logs what it found on the claim that kept the name,
and stops work on the fix. This is an exception to the rule that only
one session works on a red main. It happens only while computers are cut
off from each other. Mike accepted it on 2026-12-28 (this item's q10).

Holds that name another item are checked against the items the computer
knows. A loop made by two computers at once is rare, and
`docket doctor` reports it.

## Rex or bay over SSH for reaching the mini

Rex (a terminal app and multiplexer, version 1.0.1, installed on the laptop
on 2026-12-14) can reach other computers that run its server. The docket
item `borrow-from-rex` tracks what bay and docket take from it. This
section compares Rex with plain SSH for each thing stage 1 needs. Sources:
Rex's own guide (`rex __internal skill`) and `rex hosts --help`. Nothing
was tried on a second computer.

| Need | Bay over SSH | Rex |
|---|---|---|
| Install on the mini | Nothing new: macOS has SSH | `rex server install ssh://HOST` supports only Linux today. On the mini, install the Rex app by hand. |
| Start an item's bay on the mini | `ssh mini bay start ...` | `rex -S mini run -- bay start ...` does the same. Bay must run on the mini either way, because the worktree and bay's record are there. No gain. |
| Mike sees and types into a session on the mini | A Ghostty window running `ssh -t mini tmux attach` | The Rex app on the laptop shows the mini's sessions as its own panes, without tmux inside tmux, and reconnects after a disconnect. This works only if the panes are Rex panes, that is, if bay uses Rex in place of tmux (`borrow-from-rex` option 2). With tmux panes, Rex shows only a terminal that runs `tmux attach`, the same as Ghostty. |
| Send a message to a session on the mini | `ssh mini bay docket tell ...`; bay on the mini delivers it | With Rex panes, `rex -S mini` can type into the pane, and `data.connect` streams its output as it changes, which could give the docket view the mini's marks without polling. With tmux panes, no gain. |
| Docket's service: send changes and queued writes | SSH, for example `rsync` or a command on the other computer | `rex cp` copies files the same way. No gain, and the service then depends on Rex being up. |
| Mike opens a Loom trial that runs on the mini | `ssh -L` for each port, set up by hand | `rex -S mini forward open <pane>` finds the port the pane's program listens on and forwards it. This works with any program in a Rex pane. A real gain at no cost to maintain. |
| Lend the laptop's SSH keys to the mini | `ssh -A` | `rex forward ssh-agent`. Equal. |

Not checked: whether Rex's server on macOS keeps running without a
graphical login (the mini needs one anyway, for Loom's services); Rex's
license; and whether its source is open.

**Recommendation.** Stage 1 reaches the mini with SSH for everything bay
and docket do: starting bays, messages, and docket's service. These
need bay on the mini in any case, and SSH adds no dependency. Bay keeps
"run a bay command on host X" in one place, so that Rex can replace SSH
there later without other changes.

Rex is used for Mike's side wherever it helps without new code: forwarding
the ports of trials, and, if `borrow-from-rex` makes Rex bay's pane
backend, seeing and typing into the mini's sessions from the Rex app.
That decision belongs to `borrow-from-rex`; stage 1 does not wait for it.
Until then, Mike opens a session on the mini with a Ghostty window that
runs `ssh -t mini tmux attach`.

## Proposed stages

1. **One host, items started there by hand.** Set up the host with
   mini-host's scripts. Install bay, docket and its service, and the load
   gate there. Build the docket service (in docket's repository): each
   computer owns its items, keeps a copy of the others, and queues writes
   for other computers. Before that, docket moves to fixed ids, keeps each
   child's parent and place in the child, and keeps reports in the
   reporting item. That change is useful on the laptop alone, and can
   land first. Add a `--host` option to `bay start` that starts the
   item's bay on the host. Mike attaches to it with an SSH window.
2. **Addresses with a host.** `bay who`, `bay peers` and `bay docket tell`
   accept a host part and deliver over SSH. The docket view shows items on
   a host, with their marks, and opens their windows.
3. **Moving an item.** A bay command pushes the item's branch, copies its
   conversation, starts its bay on the other computer, and closes the old
   one.
4. **Choosing a computer.** When no host is named, bay picks the computer
   with room, from each computer's load gate, as the item
   `any-login-runs-any-item` proposes for logins.

Mike approved building stage 1 once the mini exists (this item's q4,
2026-12-14). Stage 1 alone gives most of the memory gain. Stages 2 to 4 make it
convenient.

## Decisions

Mike chose the host on 2026-12-14 (this item's q1): the Mac mini that
mini-host q5 asks whether to buy, in Mike's own account there.

Asked of Mike in docket, on this item:

- Where docket's store lives. Answered: each computer owns its items'
  records (see "Docket's state on several computers"). The details are
  asked separately.
- How messages cross computers. Answered: bay over SSH (q3). A message to
  a computer that is not connected fails at once; it does not wait.
- Whether to build stage 1 when the host exists. Answered: yes (q4).
- How names stay unique across computers (q6), and which computer owns
  the areas and the root (q7). Mike answered both on 2026-12-17 with
  none of the options: each computer must work while cut off, names must
  survive a move, and no computer should be the main one. The design
  above follows his answers: fixed ids under names, a list of computers
  that settles name clashes, and a tree whose shape is kept in the
  children. Mike accepted that design on 2026-12-28 (q9). The fixed ids
  and the tree kept in the children are built first, on the laptop alone,
  as the docket item `item-ids-and-tree-in-children`. The list of
  computers that settles name clashes is built with the docket service in
  stage 1. Mike also accepted (q10) that two computers that are cut off
  may each claim a `main-red-<repo>` failure, as "Names that clash"
  describes. When stage 1 builds this, the instructions that tell agents
  how to claim a red main must say so.

Decided without asking: items that need a copy of real personal data stay
on the laptop. Loom items on a host use Loom's seeded test world. This is
the rule mini-host already states for the mini.

## Not measured

- How much work was never started because the laptop was slow.
- How the unattributed half of the CPU splits between short commands and
  the system's memory compression.
- How much load moving pytest to the test fleet removed.
- Whether an SSH login on a Mac mini can reach the graphical session's
  launchd jobs. mini-host's README lists this as its first test.
