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
   line to the session when one is running and was active recently, and
   otherwise starts a new session with the line as its first request.
   Everything below that starts or reaches an area's session goes through
   this one command.
2. **An input line on the area's status page**, which runs that command
   with what Mike types.
3. **Reports**: a new file docket keeps on an area. Items add to it; the
   area's session reads it and marks each report handled.
4. **A per-area setting**, off by default, that starts the session when a
   report arrives.
5. **New first instructions** for an item's session and for an area's
   session.

## 1. Telling an area's session

    bay docket tell <area> "<text>"

The area's session is the Claude Code session in the area's primary bay,
in a surface of any type: `bay who` finds Claude by its process, and in
Mike's record 34 of 81 Claude sessions run in surfaces of type `shell`.
Docket already
allows an area to have a primary bay, and `bay start` already works on an
area. Using a bay means the page gets the session's state from facts bay
already keeps: whether the bay exists, whether its agent waits for input,
and the bay's last activity.

The command acts on the first case that applies:

| The area's session | What `tell` does |
|---|---|
| Cannot be known: `bay who` fails; a Claude process runs but cannot be read (no messaging socket); a surface's pane is not live, as after tmux restarts; or an agent surface runs a program that is not Claude | Refuses and starts nothing. |
| Is working (its agent does not wait for input) | Types the line into it. The session reads it at its next turn. |
| Waits for input, and was last active less than 60 minutes ago | Types the line into it. |
| Waits for input, was last active 60 minutes ago or more, and is quiet (below) | Replaces it (below). |
| Waits for input, was last active 60 minutes ago or more, and is not known to be quiet | Types the line into it, and says why it was not replaced. |
| Has a bay in which no pane runs Claude | Starts an agent in that bay. |
| Has no bay | Runs `bay start <area>` with the area's first instruction and the line. |

`tell` exits 0 only when exactly one session holds the line: it was typed
and left the input box, or a new session runs and its conversation holds
it. Every other outcome exits non-zero with the reason.

**One session per area.** An area has one session at a time. A new
session is kept only once the old one is closed. When anything stops the
old one from being closed, the new one is closed instead, and then the
old one is told. A message reaches the old session only after the new
one is closed, so two sessions never both hold it.

**Typing.** Typing uses one function, `typeInto` in
`internal/cli/docket_tell.go`. The status page's line about an answered
question uses it too. It types nothing into a pane in tmux's copy mode, a
session showing a prompt in place of its input box, an input box holding
typed text (dim suggestion text counts as empty), or input in any vim
mode but insert mode. It sends the text after `--`, so a leading dash is text,
and escapes a final `;`, which tmux would take as the end of its command.
After typing, `tell` checks that the line left the input box.

**What a message may hold.** `tell` refuses a line that begins with `/` or
`!`, which Claude Code would run as a command, and a line with a control
character or a line break. It refuses a line longer than the limit `bay
start` puts on a first instruction, and checks the whole first
instruction with `bay start`'s check. The same rules apply to a typed
line and to a first instruction.

**Who a message is from.** `--from` is `mike`, `docket` or `agent`. The
status page passes `mike`. Docket's report hook passes `docket`. Anything
else defaults to `agent`. Only a message from `mike` is presented to a new
session as Mike's message. A notice from docket is presented as a notice,
and an agent's message as one Mike did not write.

**Quiet.** Sixty minutes idle is not enough to close a session. An area's
session can sit idle for over an hour while its reviewers and merge
scripts run in the background, and a stopped session can hold unsent text
or a question on screen. A session is closed only when every one of these
can be read and holds:

- its bay's lifecycle state is not `judging` or `trying`;
- its conversation id and login are known, from `bay who`;
- Claude Code's process file for its pane
  (`~/.claude*/sessions/<pid>.json`, matched on the pane in its `tmux`
  field, for a process that is running) names the same conversation and
  has `status` `idle`. The status is `shell` while background commands
  run and `busy` while the agent works;
- its pane is not in tmux's copy mode;
- its screen shows an input box with no typed text (a dim suggestion is
  not typed text), so no question or prompt is open;
- every part of its footer, split at ` · ` and at wide gaps, is on a list
  of parts known to mean that nothing runs beside the conversation.

The footer check lists what is allowed, not what is forbidden, so it
fails closed. A part it does not know, such as a monitor, a newer
wording, or a count cut short in a narrow pane, keeps the session. The
list was read on 2026-12-02 from the footers of every Claude Code pane on
Mike's machine (Claude Code 2.1.334, in auto mode): the mode line with or
without `-- INSERT --` and its key hint, `PR #N`, `← N agents`, `? for
shortcuts`, and the update notice. "← N agents" counts the sessions on the
machine that can be messaged and appears in nearly every pane, so it says
nothing about this session's work. What it showed for work: "N shells",
"N background tasks" (background commands, subagents and scheduled
wakeups together: one command and one wakeup showed "2 background
tasks"), and a list of subagents under the footer (`⏺ main`, `◯
<agent> ...`). The list is conservative: a session is kept whenever its
footer shows something not seen on a quiet session. A later Claude Code
whose quiet footer reads differently is never replaced until the list
learns its wording.

When any of these cannot be read, the session is told and kept.

**Replacing a session is one transaction.** The old session is never
closed, and nothing is recorded as ended, until the new session is shown
to run and to hold the message. The steps:

1. Check the old session is quiet. If not, tell it, and stop.
2. Add an agent surface to the bay, as a split of the bay's window, so no
   tmux client changes window, with the first instruction and the
   message.
3. Wait, up to 90 seconds, until the new surface's pane has a running
   Claude process (its process file names the pane and its pid exists)
   whose conversation file holds the first instruction as a whole
   message: the value of a `content` or `text` field, so that a short
   text is not found inside a longer one. The last look is after the 90
   seconds have passed, so a wait that was itself held up, as a stopped
   process is, still sees a session that started meanwhile.
4. Check again that the old session is quiet, since a wakeup, a peer's
   message or Mike may have started it working during the wait.
5. Record the old conversation with `docket session <area> end`, with a
   15-second limit.
6. Close the old surface without force, so a bay left empty gets bay's
   grace period. `SurfaceClose` does not report a failure to kill the
   pane, so `tell` then checks the pane is gone. If the close fails,
   record `start` again, so the sessions list shows the conversation as
   running.
7. Give the new surface the old one's name, so the area's session is
   found by the same name.

When step 3, 4, 5 or 6 fails, the new session is closed, its conversation
is recorded as ended so that it can be resumed, and then the old session
is told. When the new session cannot be closed, the old one is not told,
because the new one may hold the message, and `tell` exits non-zero.

Text that someone types into the old session after step 4 and before step
6 (at most the 15 seconds of the record, normally under a second) is
closed with the old session and is lost.

**A run stopped part-way is continued.** `tell` writes each step to the
area's outcome file before it takes the step, and also before it types
into a session. A later run for the same area, holding the area's lock,
knows the earlier run has ended. Before it gives its own message, it
continues the earlier attempt from the step written:

- before typing: it looks in the session's conversation for the message,
  and types it only when it is not there;
- starting: it looks for the surface or bay the start made, by comparing
  the bay's surfaces with the list written before the start. When there
  is none, it gives the message from the top;
- from any later step: it carries on from that step.

The status page starts this run itself when it sees that the process
giving a message has ended part-way, and shows "the process giving it
stopped part-way; it is being continued". A message is never offered
again while an attempt to give it is unfinished.

**One message at a time.** Messages to one area are given one at a time,
under a lock file in bay's data folder (`area-tell/<area>.lock`). A second
message waits, then finds the session the first one left, which is recent,
and types into it. So a second `t` or a rerun never starts a second
session. `--id` names a message: a rerun with an id that is already done
prints its outcome and gives nothing.

**The outcome is kept.** `tell` writes the progress and outcome of the
last message to each area in `area-tell/<area>.json`: its text, who it is
from, when, the process giving it, the step reached, and what came of it.
The last message from the page that was not given is kept in
`area-tell/<area>.unsent.json` until a later message from the page is
given, so that a failed message is still offered after another one
finishes. The page reads both files, so a page started later, or after
the page that sent the message was ended, still shows them. The three
files of an area are small and are kept; a half-written file whose
writer has ended is removed by the next run.

**Which dock.** `bay start` on an area with no bay needs a dock. `tell`
uses the dock that holds the most bays of open items beneath the area. If
no item beneath it has a bay, it uses the default dock. An area whose
work is not in any repository still gets a worktree. That costs one
`git worktree add`, which is fast.

**The desk.** The desk is the session of the root item. It is started by
`docket desk` in its own tmux window, not in a bay. `tell` types into the
desk when its window exists, however long ago it was active. It never
replaces the desk: the desk is Mike's own session, and a replacement could
not keep the old desk running while checking the new one, because `docket
desk` starts nothing while a desk window exists. When the desk's window
does not exist, `tell` runs `docket desk --no-switch` with
`$DOCKET_DESK_COMMAND` (or `claude`), the first instruction and the line,
and waits for it as in step 3. A desk that does not show the message in
that time is closed, so that a later message is not typed into a desk
that may hold this one.

**Typing into a session.** Docket's rule says a docket command never types
an answer into a session. `tell` types a line that Mike himself wrote to
that session, the fixed line about reports below, or a line another
session sends with `--from agent`. A new session's first instruction
names which of these it was given. `tell` never types an answer to one of
the session's questions. The rule is kept, and this
is recorded as a decision for Mike to see.

## 2. The input line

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
    area session: waiting, active 2h ago; t may start a new one
    no area session; t starts one
    message of 10:42: being given
    message of 10:42: told the session in bay/b12
    message of 10:42 not given: its input box holds typed text; t types it again
    message of 10:42: the process giving it stopped part-way; it is being continued
    earlier message of 10:30 not given: ...; t types it again
    3 reports

The message lines come from the files `tell` writes. Until the outcome
file names the page's message, the page shows it as being given. When the
file says the message is being given but its process is gone, the page
starts `tell` again with the same id, which continues it. When a message
typed on the page was not given, `t` starts the line with its text, so it
is not lost. A line longer than the page is wrapped. A key press clears the page's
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

- An area's session is an agent in a bay, so that bay's existing facts
  give its state. The alternative, a folder in docket's state directory
  like the reviews desk uses, would need new tracking of its own.
- "Recent" means active in the last 60 minutes.
- The desk is told, never replaced.
- An area has one session at a time. When the old session cannot be
  closed, the new one is closed and the old one is told.
- `tell` types Mike's own line into a running session. This does not
  break the rule that docket never types an answer into a session.
