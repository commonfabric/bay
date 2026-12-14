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

- Docket's store stays in one place. Sessions on a host read and write it
  by running `docket` on the laptop over SSH.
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
| Docket's store: items, records, questions, reports | `~/.local/share/docket`, plain files, written by every session | One store. Hosts run `docket` on the laptop over SSH. See the decision below. |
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

The recommendation is the first way. It needs no new service. It reuses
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
- The laptop is closed or offline: the host's sessions keep working. Their
  `docket` commands fail until the laptop is back (if the store stays on
  the laptop). An agent should then report the failure and retry at its
  next change of state.
- An item moves back to the laptop: the same steps as moving it to a
  host, in the other direction.

## Proposed stages

1. **One host, items started there by hand.** Set up the host with
   mini-host's scripts. Install bay, docket's forwarding script and the
   load gate there. Add a `--host` option to `bay start` that starts the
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

Stage 1 alone gives most of the memory gain. Stages 2 to 4 make it
convenient.

## Decisions

Mike chose the host on 2026-12-14 (this item's q1): the Mac mini that
mini-host q5 asks whether to buy, in Mike's own account there.

Asked of Mike in docket, on this item:

- Where docket's store lives.
- How messages cross computers.
- Whether to build stage 1 when the host exists.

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
