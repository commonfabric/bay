# Main areas in the docket list - design

Written 2027-01-01 for the docket item `reconsider-the-hotlist-manage-mikes`.
Status: approved by Mike on 2027-01-02, and built except for the parts that
need area summaries (step 4). (M) marks what Mike settled on 2027-01-01: the section holds the areas he chooses, in his order; each row
shows what needs him there and whether something changed since he last
looked; the reminders go.

## Problem

Docket is Mike's list of his work. An area is an item in it that manages
the items beneath it. Mike moves between a few areas and manages his
attention inside each one. The list does not help him choose the next area.

Its first section, the hotlist, shows rows pinned with `*` and then
reminders: items where an agent finished its turn and Mike has not replied.
The longest wait comes first, so the rows he keeps passing over stay at the
top. Many reminders are for items he never wrote to, and most ask nothing
of him.

## The section

`main areas` replaces `hotlist`. In a list 40 columns wide:

    ⌄ main areas
      1 payments            3! for you •
      2 search              1 for you
      3 benchmarks          •

- A row has the area's place, its name, what needs Mike there, and a dot
  when something changed since he last looked.
- The rows are in Mike's order. (M) Nothing moves or adds a row by itself.
- There are at most nine rows, as with pins today.
- A row with nothing for Mike and no change shows only its name.
- When the name does not fit, the name is cut, not the count or the dot.
- The row leaves out the other marks that the area's row in the tree has,
  such as the numbers of working and waiting items. They stay in the tree.
- Folded, the section is one row with the total: `› main areas (3) 4! for you •`.
  An entry beneath two of the areas counts once in it.
- With no rows, the section is not shown, as today.

`*` still accepts any item, not only an area, because some work at the top
of the tree is a single item. The same rules apply to its row.

## What needs Mike there

The number counts single entries, not items:

- open questions that are not minor;
- open trials;
- major decisions made without him that he has not acknowledged.

`!` follows the number when one of them stops all work on its item.

The entries counted are those of the area and of every front item beneath it.
Once an area has a summary (`area-summaries.md`), the number follows the
area's page. It counts the area's own entries, the entries that its session
raises in the summary, and those asked since the summary was written. An entry
that the session did not raise is counted on the page, not in the row. The row
and the page then agree, and a busy area shows only what its session judged
worth his attention.

An agent that stopped without asking anything is not counted. The `▶` mark in
the tree still shows it, and after four hours docket reports the item to
the session of the area above.

When both an area and an area beneath it are in the section, an entry can
count in both rows.

## What changed since he last looked

The dot shows when at least one of these is newer than Mike's last look at
the area:

- an entry for him, of the kinds above, that is still open;
- an item beneath the area that was closed, unless Mike closed it from the
  list;
- the words of the area's summary, once there are summaries.

Other changes, such as a new State or an agent's reply, do not show it. They
happen all day, so a dot for them would always be on.

**What counts as a look.** Mike looks at an area while the right side shows
the area's page or its session, from either of its rows. The look counts once
it has been shown for five seconds, so passing over a row does not clear its
dot. Each key he then presses in the view moves the time of the look forward.
After a minute without a key, the next key begins a new look, which counts
after five seconds again. A change that arrives while he is away from the
keyboard therefore still shows the dot, also when his first key goes to
another area.

**On the page.** The area's page gets one line under its title:

    Since you last looked, yesterday 16:10: asked search-index q4; closed
    query-cache, slow-start.

It names at most five and counts the rest. It stays until the right side
shows something else. Without it, the dot would say that something changed and
not what.

An area that he has never looked at has no dot and no line. The times are kept
by item id in `items/_root/looked.json` in docket's folder. Only the view
writes it.

## Keys

| Key | What it does | Change |
|---|---|---|
| `*` | Add the row under the cursor to the end of main areas, or take it off | The name only |
| `1` to `9`, Option+1 to Option+9 | Go to that main area, from the list or from the right side | None |
| `[`, `]` | On a main area, move it up or down. On the section's own row, move the section | None |
| `n`, `p` | Next or previous main area, when the cursor is on one | None |
| `o` | Go between a main area and its row in the tree | None |
| `Space` | Fold or unfold the section, on its own row | None |
| `s` | On a main area, show its session in place of its page, until the cursor leaves the row | The start is the page |
| `d` | Nothing. It dismissed a reminder | Removed |

A main area opens on its status page, also when the area has a session. In the
tree, such an area opens on its session, as today. The page is where the
summary and the decisions are, and Mike goes to a main area to learn how it
stands.

So the usual round is: Option+1, read the page, answer what it asks, Option+2.

## What goes

- The reminders, their `↺` marks in the section and in the tree, the
  `+N more` row, and the key `d`.
- `items/_root/reminders-dismissed.json` is no longer read. It is left in
  place.
- The code that only reminders use: the rule in
  `internal/docket/reminders.go`, and the parts of `internal/activity` that
  record seen typing and the ends of agents' turns. The age marks use the rest
  of that package and do not change.

The pins stay in `items/_root/hotlist.json`, and the section's place in
`hotlist-place.json`. The file names do not change, so an older build can
still read them and no data moves. The order of restarting after a crash
reads the same file and keeps its rule.

## Order of work

1. The section, the count, the page as the first view, and the removal of the
   reminders. This does not wait for the area summaries.
2. The time of the last look, the dot, and the line on the page.
3. A trial for Mike, with the areas he chooses.
4. When area summaries are built: the count follows what a summary raises, and
   new words in a summary show the dot.

Each step updates `docs/human-guide.md`, `internal/cli/agent-guide.md` and
the `?` screen.

## Considered and rejected

- **The areas with the most waiting come first.** Rows would move while Mike
  works, and the digits would change meaning.
- **Docket chooses the areas from where Mike types.** It would bring back a
  list that fills itself, which is what he found not useful.
- **The `▶` count of the tree.** It counts items, and includes agents that
  stopped and asked nothing.
- **A second line in each row with the first decision of the summary.** In 40
  columns it would be cut after a few words, and the section would be twice as
  tall. The page shows the decision whole.
- **A count of the changes in place of a dot.** The number would compete with
  the number of entries for him, and the page names the changes.
- **Keep the reminders for conversations he typed in.** Mike chose to remove
  them. An item that nobody moves is reported to its area's session.
