# Area sessions - design

Captured 2026-12-02 for the docket item `each-area-can-have-a`. Mike
approved the direction that day. This document records the design. The
role an area's session follows is drafted beside it, in
`area-session-role.md`.

## Problem

Mike wants to use each docket area to discuss and manage the items beneath
it, through an agent session attached to the area. He does not want to pay
for a session in an area he is not attending to, and he does not want to
find no session when he expects one. Items need a way to tell their area
that something needs it ("ready for review", "stalled") that is not lost
while the area has no session.

## The parts

1. **A command that tells an area's session something.** It delivers a
   line to the session when one is running, and otherwise starts a new
   session with the line as its first request. It never closes a session.
   Everything below that starts or reaches an area's session goes through
   this one command.
2. **An input line on the area's status page**, which runs that command
   with what Mike types.
3. **Reports**: a new file docket keeps on an area. Items add to it; the
   area's session reads it and marks each report handled.
4. **A per-area setting**, off by default, that starts the session when a
   report arrives.
5. **A first instruction** for an area's session. (A new one for an
   item's session is in a separate pull request.)

## 1. Telling an area's session

    bay docket tell [--from mike|docket|agent] [--id <id>] <area> "<text>"

The area's session is the Claude Code session in the area's primary bay.
Docket already allows an area to have a primary bay, and `bay start`
already works on an area.

A message to an area never closes a session. `tell` does one of two
things:

- **When Claude runs in a pane of the bay's windows, `tell` types the
  line into it.** The panes are found by asking tmux for every pane of
  each window that holds a surface bay records, so a Claude in a surface
  of any type, or in a pane split by hand that bay does not record, is
  found. A window of the bay that holds no recorded surface is not
  searched, because bay keeps no other record of which windows belong to
  a bay. When several panes run Claude, the one in the surface named
  `agent` is the area's session. Otherwise `tell` is an error that names
  the panes.
- **When no pane runs Claude, `tell` starts a session** with the area's
  first instruction and the line: an agent surface in the bay, or a new
  bay through `bay start` when the area has none.

The desk is the same: `tell` types into the desk's window when it exists,
and otherwise runs `docket desk --no-switch` with `$DOCKET_DESK_COMMAND`
(or `claude`), the first instruction and the line.

`tell` refuses, and starts nothing, when it cannot know whether the area
has a session:

- `bay` cannot read the dock's tmux session;
- a surface bay records has no live pane, as after tmux restarts and
  before bay recovers;
- an agent surface runs a program that is not Claude.

An old session is told like any other. The page shows how long ago it
was last active. A session that has grown too long to be worth waking is
closed by hand (for example with `bay surface close`), after which `t`
starts a new one. Replacing a session automatically was built and then
removed. Three independent reviews each found new ways for it to close a
live session or give a message twice. Each fault came from closing a
session on what its screen showed, across steps that can be interrupted.
A key on the page that replaces a session, with Mike watching, could be
added later. It is left out here, because closing by hand already does
this.

After starting a session, `tell` waits up to 90 seconds for the area's
session, found afresh, to hold the first instruction as a whole message.
A whole message is the value of a `content` or `text` field in its
conversation file, so that a short text is not found inside a longer
one. The last look is after the 90 seconds have passed. When the session
does not show the message, nothing is closed. The outcome says the
message may not have arrived, and asks for a look at the session before
sending it again.

`tell` exits 0 only when exactly one session holds the line: it was typed
and left the input box, or a new session holds it. Every other outcome
exits non-zero with the reason.

**Typing.** Typing uses one function, `typeInto` in
`internal/cli/docket_tell.go`. The status page's line about an answered
question uses it too. It types nothing into a pane in tmux's copy mode, a
session showing a prompt in place of its input box, an input box holding
typed text (dim suggestion text counts as empty), or input in any vim
mode but insert mode. It sends the text after `--`, so a leading dash is
text, and escapes a final `;`, which tmux would take as the end of its
command. After typing, `tell` checks that the line left the input box.

**What a message may hold.** `tell` refuses a line that begins with `/` or
`!`, which Claude Code would run as a command, and a line with a control
character or a line break. It refuses a line longer than the limit `bay
start` puts on a first instruction, and checks the whole first
instruction with `bay start`'s check.

**Who a message is from.** `--from` is `mike`, `docket` or `agent`. The
status page passes `mike`. Docket's report hook passes `docket`. Anything
else defaults to `agent`. Only a message from `mike` is presented to a new
session as Mike's message. A notice from docket is presented as a notice,
and an agent's message as one Mike did not write.

**Exactly once.** Messages to one area are given one at a time, under a
lock file in bay's data folder (`area-tell/<area>.lock`). `--id` names a
message. It is checked against every message in the area's log, not only
the last one. A rerun of a message that was given, or that may have
arrived, prints its outcome and gives nothing. A rerun of a message that
was not given gives it again, with the rerun's text. Before typing or
starting, `tell` writes down what it is about to do in the area's log.
When a run is stopped part-way, the next run for the area settles every
such message first, from the area's session as found afresh:

- after typing began: when the area's session is still the same
  conversation, it looks there for the message, and types it only when
  it is not there. When the area's session is another one now, or cannot
  be read, it types nothing and reports that the message may not have
  arrived;
- after a start began: when a session now holds the first instruction,
  the message was given. When a session runs without it, nothing is typed,
  and the message is reported as possibly not arrived. When none runs,
  the start is made again;
- an unfinished message sent more than ten minutes ago is never typed or
  started. It is recorded as not given when no attempt was written for
  it, and as possibly arrived when one was.

The page starts that run itself when it sees that the process giving a
message has ended part-way.

**The outcome is kept.** `tell` adds a line to `area-tell/<area>.log` for
each change to a message: its id, text, sender, time, and how far it got
or what came of it. A message's state is the last line for its id, so an
outcome stays until a later outcome for the same id replaces it. Each run
drops the messages sent more than a day ago, by rewriting the log under
the area's lock. A line cut short by a killed writer is skipped, and a
half-written file whose writer has ended is removed by the next run.

**Which dock.** `bay start` on an area with no bay needs a dock. `tell`
uses the dock that holds the most bays of open items beneath the area. If
no item beneath it has a bay, it uses the default dock. An area whose
work is not in any repository still gets a worktree. That costs one
`git worktree add`, which is fast.

**Typing into a session.** Docket's rule says a docket command never types
an answer into a session. `tell` types a line that Mike himself wrote to
that session, the fixed line about reports below, or a line another
session sends with `--from agent`. A new session's first instruction
names which of these it was given. `tell` never types an answer to one of
the session's questions. The rule is kept, and this
is recorded as a decision for Mike to see.

## 2. The input line

Removed on 2026-12-07. Mike found no use for typing to an area's session
from its page: he talks to a session in its own window. The page keeps its
session lines. `bay docket tell` stays, for reports and for use from a
shell.

On the status page of an area and of the desk, `t` (tell) opens a typed
line labelled `to the session:`. `m` and `M` are not used, because they
set marks in the list, and `M` works while the keyboard is in the right
pane. `t` is free in both the list and the page. The page's key help
lists it. It uses the page's existing typed-line mode (the mode `a` uses
to answer a question). Esc abandons the line. A rebuild of the page, every
two seconds, keeps it.

Enter starts `bay docket tell --from mike --id <id>` in a process of its
own, in a new session group. The page does not wait for it. The view
restarts a page when another row is chosen, and the process outlives
that.

Just under the page's mark line, the page shows one line for the session,
one line for the last message when there was one, and, when there are
any, one line for reports:

    area session: working
    area session: waiting, active 4m ago
    no area session; t starts one
    message of 10:42: being given
    message of 10:42: told the session in bay/b12
    message of 10:42 not given: its input box holds typed text; t types it again
    message of 10:42 may not have arrived: ...
    message of 10:42: the process giving it stopped part-way; whether it arrived is being checked
    earlier message of 10:30 not given: ...; t types it again
    2 other messages of the last day not delivered; they are in ...
    3 reports

The message lines come from the area's log. The page shows the last
message sent. Until the log names the page's message, the page shows it
as being given. When the log says a message is being given but its
process is gone, the page starts `tell` again with the same id, which
settles it as above. `t` offers again the last message typed on the page
that was not given: the line starts with its text, and what is sent from
it is given under that message's id, in its place. A message that may
have arrived is never offered again. The page counts the other messages
of the last day that were not delivered, and names the log that lists
them. A line longer than the page is wrapped. A key press clears the page's
notice, but not these lines.

The page looks for the session in the background, at most every ten
seconds, so that `bay who`, `ps` and `lsof` never hold up a key press.

These are the `PageSource.Session` lines that the status page already
prints. The session working on `an-area-s-status-page` owns the page's
layout. This item fills those lines from its own file,
`internal/cli/docket_areasession.go`, and touches `pageview.go` only to
add the `message` mode on `t`.

## 3. Reports

### Commands (docket)

    docket report <item> "<text>"            # the item's session tells its area
    docket reports <area> [--all] [--json]   # unhandled reports; --all includes handled
    docket handled <area> <id> "<what was done>"

`report` stores the report on the nearest area above the item. An item
directly under the root reports to the root, which the desk reads. Giving
an area as `<item>` stores the report on the area above that area. This is
how an area's session raises something to the area above it.

### Layout

One new file per area that has received a report:

    items/<area>/reports.jsonl

It is only ever added to, like `sessions.jsonl`. Each line is one event:

    {"event": "report", "id": "r3", "at": 1764670000, "text": "...",
     "from": "<item>", "bay": "<dock/bay or empty>", "session": "<id or empty>"}
    {"event": "handled", "id": "r3", "at": 1764671000, "text": "<what was done>",
     "bay": "...", "session": "..."}

A report is unhandled until a `handled` line with its id follows it. Ids
are `r1`, `r2`, and so on, numbered in that file. Docket has no lock of
its own today. It appends to `sessions.jsonl` with one write to a file
opened for appending, which keeps every line but cannot number them.
`report` and `handled` therefore open `reports.jsonl` for appending and
hold an exclusive `flock` on it while they read the last id and write.
This way two reports written at the same moment cannot share an id, and
a report cannot be handled twice. `handled` refuses an id that is not an
unhandled report. Both commands rewrite docket's `changed` file, so a
view that shows the count refreshes.

Renaming an area moves its folder, and the file moves with it. A report
names the item it came from by the name the item had then. `docket
reports` shows the item's current name, using the existing aliases.
`docket doctor` reports a line it cannot read. It does not stop at that
line, as for `sessions.jsonl`.

**An older docket** lists the items folder by subfolder and reads only
`item.json` and `record.md`, so it does not see `reports.jsonl`. It
neither reads nor removes it. **An older bay view** does not read the file
either, so it shows no count.

### The count on the page and in the list

The view reads `reports.jsonl` for each area whose page or row it shows.
It counts the reports that are not handled. The area's page shows "3
reports". The list does not change in this item: adding a mark to an
area's row belongs to the layout work on `an-area-s-status-page`.

## 4. Starting a session when a report arrives

    docket set <area> --start-on-report on|off      # off by default

The setting is a field, `start_on_report`, in the area's `item.json`. An
older docket keeps fields it does not know when it rewrites the file.
When the setting is on, `docket report` runs, after writing the report:

    bay docket tell --from docket <area> "You have new reports: run docket reports <area>."

It runs this in the background and does not wait for it. A failure to
start the session does not fail the report: the report is stored either
way, and the failure is logged on the area's History.

## 5. First instructions

**An area's session** (when `bay start` or `tell` starts a session on an
area):

> You are the session of the docket area X. Read
> ~/.config/agent-instructions/area-session.md and follow it. Run `docket
> show X` and `docket reports X` (a docket without the reports command has
> no reports to show), and start from the area's record. Then answer
> Mike's message, which he typed on the area's status page: <the line>

A notice from docket ends "Then act on this notice from docket: <the
line>". A message from another session ends "Then answer this message,
which another session sent and Mike did not write: <the line>". With no
message it ends "Then say in a few lines where the area stands and what
waits on Mike."

`docket reports` is on docket's `area-reports` branch. The instruction
says what to do when docket lacks it, so a session started before that
branch lands is not stopped by it.

When the role file is missing, `tell` refuses and says where the draft
is. A session with no role would not know its job. `bay start` on an area
without the file gives it an item's first instruction and says so.

A session started with `--role` (a second session on an item) keeps its
own first instruction: read the record, leave State and Handoff to the
primary session, and wait.

**An item's session.** Its first instruction treats all work as a design
discussion and tells the session to ask first. The proposed replacement
("say where it stands, then continue the work; ask Mike only for a design
decision the record does not settle, a trial, or a problem that blocks
the work") is in a separate pull request, so that Mike can rule on it on
its own.

## Order of work

1. First instructions (part 5). The area's is in the same pull request
   as `tell`; the item's is in a pull request of its own.
2. Reports in docket (parts 3 and 4), on a branch in the docket repository.
   The docket area's session has it reviewed independently, because it
   writes stored data.
3. `bay docket tell` and the page's input line and lines (parts 1 and 2),
   on a branch based on 64b9bd8 from `area-status-page`.
4. One trial for Mike: in a build he runs, open an area with no session,
   press `t`, type a message, and see a session start and answer. Type again within
   the hour and see the same session get it.

## Decided, for Mike to see

- An area's session is the Claude Code session in a pane of its bay's
  windows, so that bay's existing facts give its state. The alternative,
  a folder in docket's state directory like the reviews desk uses, would
  need new tracking of its own.
- A message never closes a session (d13, decided by the docket area's
  session). An old session is told. Closing it is done by hand.
- `tell` types Mike's own line into a running session. This does not
  break the rule that docket never types an answer into a session.
