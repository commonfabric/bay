# Area summaries - design

Written 2026-12-30 for the docket item `an-areas-status-page-opens`.
Status: proposed. Nothing here is built. Mike settled the points marked
(M) on 2026-12-30. The questions on that item settle the others, and this
text follows their recommendations.

## Problem

Docket is Mike's list of his work. An area is an item in it that manages
the items beneath it. Mike opens an area's status page to learn how the
whole area stands. The page does not tell him. It shows the first six
lines of a working list that the area's agent session keeps for itself,
then up to five questions, trials or major decisions from each item
beneath, then one line for each item. So he asks the area's session for a
summary instead.

## What the page shows

An area's page begins with a summary of the whole area. (M) The area's
session writes it. (M) It has four parts:

- **For**: what the area is for, in one sentence.
- **Now**: how the work is going, and anything that threatens the area's
  purpose.
- **Next**: what comes next.
- **Decisions**: what the area needs from Mike now or soon, the most
  important first. (M)

Every level gets the same length: at most 200 words. The command that
stores a summary refuses a longer one. A fixed length is what makes each
level leave out details that belong lower. The summary may say "visit
usage-control: it matters because ...". (M)

The page then has, in this order:

1. The name, the mark, and the lines about the session, as today.
2. On the desk's page, which covers all of Mike's work, one line that
   counts the open alerts.
3. **Summary**, whole, with when it was written. When it is out of date, a
   line says so and says what changed.
4. **Alerts**, on the desk's page.
5. **Decide**, **Acknowledge** and **Try**: the area's own entries and the
   raised ones (see "Raising an entry from beneath"), each in full.
6. One line that counts the entries beneath that are not raised, by the
   item to visit.
7. **From below** and the rest of the page, as today. The line for an area
   beneath begins with the "Now" part of its summary.

The page no longer shows the first lines of the State section. The whole
State stays further down. An area without a summary keeps today's page,
with a line that says that no summary is written yet.

## What a summary is written from

The session writes the summary from two things only (M):

- the summaries of the areas directly beneath;
- the area's own items: those with no other area between.

It does not read further down. (M) One command gives it exactly this:

    docket summary <area>

This prints the present summary, what changed since it was written, the
summaries of the areas directly beneath, and for each of the area's own
items its title, level, holds, what is left, the start of its State, and
its open questions, trials and major decisions. For an area beneath that
has no summary, it prints the start of that area's State. It ends with the
number of this reading, such as `7`. Then:

    docket summary <area> --write "<text>" --reading 7
    docket summary <area> --same --reading 7

`--same` says that the summary still holds. It makes the summary current
without new words, so the area above is not told of a change.

## Where it is stored

The text is a new first section of the area's record, `## Summary`, so
`docket show` prints it at the top. (M) The area's `item.json` gets a field
`summary`: when the text was written, when it was last confirmed, by which
session, and what the session was shown.

One program writes docket's files: the Python docket. The new command is
part of the Go program, like docket's other new commands. The Go program
works out the reading and whether a summary is out of date, and calls the
Python docket to store the result.

## When a summary is out of date

The field `summary` holds what the session was shown when it wrote. The
page compares that with the same facts now. Any difference makes the
summary out of date. (M) The line on the page names the differences:

    Written 3h ago. Out of date: router-settings-alert closed;
    usage-dashboard asked q9; 2 items have a newer State.

Comparing facts, and not counting events, has two effects. A question that
was asked and then withdrawn leaves the summary current. A change made
between the session's reading and its writing is not missed, because the
summary is compared with what was read.

When the summary of an area beneath is out of date, the page says so on
the same line. That alone does not make the area's own summary out of
date.

## When the area's session is started

When a summary is out of date and the area's session is not running, the
session is started to rewrite it. (M) A session that runs but is idle gets
a message instead. Both use the monitor's worker that reports items nobody
moves, and the command it uses to tell or start a session. That worker
handles one area every ten minutes.

Starting at every change would be too much. Replaying docket's log of the
last seven days gives about 129 rewrites a day in all areas together. A
session is large by the time it can write: seven recent sessions of areas
held between 99,000 and 146,000 tokens at their twelfth request. With at
most one start for an area every four hours, the replay gives about 23 a
day, five of them for the desk. The replay counts every rewrite as a change
for the area above, so `--same` lowers the number. It leaves out major
decisions, which raise it a little.

The rules:

- These changes start the session, at most once every four hours for each
  area: an item created, closed, reopened, moved or given another level; a
  question, trial or major decision opened or settled; new words in the
  summary of an area beneath.
- Other changes, such as a newer State, mark the summary out of date at
  once. They start the session only when the summary is 24 hours old.
- The lowest area goes first. An area waits while one beneath it is being
  rewritten, for at most one hour.
- `u` on the page asks for the rewrite now, whatever the four hours say.
  The page shows that it was asked for, and shows the new summary when it
  is there.
- An area that is not at the front, or that has no open item beneath it,
  starts no session. `docket set <area> --summary off` does the same for one
  area. It is off for `inbox`, which holds only items not yet filed.
- A start that brings no summary is not tried again before the four hours
  have passed.

## Raising an entry from beneath

A session raises a question, trial or major decision from beneath by naming
it in the "Decisions" part, such as `usage-dashboard q8`. Docket already
finds such names in a record, shows their state beside them, and tells the
session when Mike answers one. No other list is kept.

- The page shows each raised entry in full, in the order in which the
  summary names them. Enter goes to the page of its item. (M)
- An entry that is settled leaves "Decide". The summary shows its answer
  beside its name until the next rewrite.
- To raise an entry from further down, a session uses the names in the
  summary of the area directly beneath. An entry that no level between has
  raised does not reach it.
- An entry that is not raised is counted, never dropped:
  "Not raised: 3 questions in usage-control, 1 trial in tabs-on-screen."
- An entry opened after the summary was written is counted apart, since the
  session has not judged it: "Asked since the summary: usage-dashboard q9."

## Text for area-session.md

This is a change to the draft in the pull request bay#521, which Mike
approved on 2027-01-01 (`leads-keep-work-moving` q4). Nobody makes this
change in his file until he approves it too. In "Your record carries the role", the entry for State
becomes:

> - **Summary** is what Mike reads first on the area's page. See "Keep the
>   area's summary".
> - **State** is your own working list: the standing list of the area's
>   items. Rewrite it at each change.

The section "Keep the answer to 'what needs Mike here, and in what order'"
is replaced by:

> ### Keep the area's summary
>
> Mike opens the area's page to understand the whole area without asking
> you. Its summary does what a manager's report does: it says how the whole
> area is doing, not what each item did. (M)
>
> Run `docket summary <area>`. Write from what it prints and read nothing
> further down. (M) Use four parts, at most 200 words together:
>
> - **For**: what the area is for, in one sentence.
> - **Now**: how the work is going. Name what threatens the area's purpose
>   first. Leave out a detail that threatens nothing.
> - **Next**: what comes next, and when, if a date is known.
> - **Decisions**: what the area needs from Mike now or soon, in order.
>   Name the question, such as `usage-dashboard q8`, and say in one line
>   what it releases. Say "none" when there is none.
>
> Order the decisions by what matters most to the area's purpose. Among
> equals, put first what releases the most other work, then what takes him
> one word, then trials, then reading. (P)
>
> Name a question from beneath only when Mike should see it at this level.
> The page counts the others and says where they are. Always name one that
> stops the area's work, and a major decision that is an exception to a
> stated rule.
>
> When a lower area matters enough to visit, say so and say why. (M)
>
> Rewrite the summary when what it says is no longer true. (M) When docket
> says that it is out of date and it still holds, run
> `docket summary <area> --same`. Do not change words that are still true,
> because new words start the session of the area above.
>
> Sequencing is your decision, not a question for him: merge order, when to
> open a PR, and when to close an item after its merge. (M)

## Order of work

1. The `## Summary` section, the field, and the command. This changes
   stored data, so it gets an independent review.
2. The page.
3. Starting the session, and `u`. This builds on the monitor's worker, which
   starts an area's session for news and ends it after 30 idle minutes.
4. A trial for Mike on a private copy of his data, with real summaries.
5. The text for area-session.md, once Mike approves it.

`decisions-never-block-closing-an` adds a section with every open decision
at the end of the desk's page. That section stays as it is designed there.

## Considered and rejected

- **The page builds the summary from the records, without a session.** A
  program can count and list. It cannot say what matters.
- **A background model call writes the summary.** Mike chose the area's
  session, which also knows why things are as they are.
- **Every level reads everything beneath it.** The desk would read all
  items at each rewrite, and nobody would choose what to leave out.
- **A separate command that marks a question as raised.** The mark and the
  summary could then disagree about what matters.
- **Out of date after a fixed time.** A quiet area would be rewritten for
  nothing, and a busy one would be wrong until the time had passed.
- **Asking for a rewrite each time Mike opens a page.** Moving through the
  list opens a page for each row, so this would start many sessions.
