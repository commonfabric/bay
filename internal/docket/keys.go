package docket

// KeysHelp lists every key of the docket view.
const KeysHelp = `In the list:
  j, k            move down or up one row; the right side shows it, and
                  for an area shows the area's own bay, or else the
                  area's status page
  n, p            with no search set, move to the next or previous row
                  with the same parent, passing over everything inside
                  the rows they skip, folded or not. Areas count as
                  siblings, and so do the headless rounds of one item
                  and the rows of the hotlist. At the first or last
                  sibling the cursor stays, and a notice says so. With
                  a search set, go to the next or previous match
  J, K            move down or up ten rows
  r               move to the next row that needs you (▶), from the last
                  row to the first. On an item that lists its bays, the
                  stop is the row of the bay that waits. An area or the
                  desk is a stop when it needs you on its own account
  Z               move to the next item that shows an age (▁▃▅▇), or
                  folded area with one in it, from the last row to
                  the first
  g, G            go to the first or last row
  Enter           move to the right side, also from an area. On a
                  headless round's row (r12 ...) that is the round's
                  page, where o opens a finished Codex round's
                  conversation in a pane of its bay
  Space           fold or unfold the area under the cursor
  u               unfold every area; u again puts the folds back
  /               search names and titles of items and areas in the
                  levels shown, folded areas included. The cursor moves to
                  the first match as you type, and the right side
                  stays as it is. Enter
                  keeps the search, shows the cursor's row and sets n and
                  p to go between matches; Esc returns the cursor and the
                  folds. A match in a folded area unfolds it. The line
                  at the foot shows /text 2 of 5, and how many
                  more matches the levels not shown hold. n and p wrap at
                  the ends and say so. Matches are highlighted. Esc
                  clears the search
  F               filter the list by name, title or bay in the levels
                  shown; an area that matches lists all its items. The
                  right side stays as it is while you type. Enter keeps
                  the filter and shows the cursor's row. Esc clears the
                  filter and returns the cursor to the row the right side
                  shows
  *               pin the row under the cursor at the end of the
                  hotlist's pinned rows, or take it off. At most nine.
                  The row stays in its area, which shows its number as
                  *1. Pinning an item takes away its reminder. The
                  cursor stays where it is; after taking off the row it
                  is on in the hotlist, it goes to the row that takes its
                  place, or the one above when it was the last, or to the
                  hotlist's own row
  1 to 9          go to that pinned row of the hotlist, unfolding the
                  hotlist when it is folded
  d               on a row with a reminder (↺), dismiss the reminder
                  until an agent's turn in the item's bay ends again
  Enter, Space    on the hotlist's own row, fold or unfold the hotlist;
                  on its "+N more" row, list every reminder, or only the
                  first three. They fold back to three when the cursor
                  leaves them
  o               on a row of the hotlist, go to the same row in its
                  area, brought into the list as ' does, with the area
                  itself unfolded so that its items are listed below.
                  On a row in an area that is in the hotlist, go to its
                  row in the hotlist. '' goes back. While the cursor
                  is on either row, the other has a dim background
  [, ]            on a pinned row, move it up or down. On the
                  hotlist's own row, move the hotlist past the row
                  above or below it at the top of the tree. Elsewhere,
                  move the item up or down among the shown items under
                  the same parent, with docket set --before or --after
  m, then a letter   mark the row under the cursor with that letter; on
                  the row that has the mark, take it off. m and a digit
                  is refused: only * changes the hotlist
  ', then a letter   go to the row with that mark. A row that is not in
                  the list is brought in: its areas are unfolded, its
                  level is shown, and the filter is cleared, as needed
  ', then a digit    go to that row of the hotlist, as the digit does
  ''              go back to the row the last ' left
                  A mark is forgotten when its item is closed or deleted.
  >, <            > pauses a front item, and makes a paused item an
                  idea; < brings an item on any other level to the
                  front
  x               close the item or area under the cursor: then f for
                  finished, or d and a reason for dropped. Its bays are
                  named first, and are closed a minute later once each
                  is clean and merged (for dropped, pushed is enough)
                  and no session in it works. F and D close the item
                  and keep the bays. Not done while open items are
                  under it at any depth. With questions or trials open,
                  the right side lists them and y withdraws them as
                  ignored. On a half-closed item (⊡), finish closing
                  it: the list first names what would be lost. An open
                  area is listed at its level whatever is beneath it;
                  one with no open items is marked empty and can be
                  closed. Option-W closes one tab
  S               start a session for the item or area under the cursor:
                  a bay with an agent that begins from the item's
                  record. y starts it in the dock the prompt names, Tab
                  names the next dock. With no dock to offer, Tab
                  chooses one first. When the last closed bay left a
                  branch that is not merged, m starts on main and b on
                  the branch, in place of y. Refused, with the reason, on a
                  closed item and on the desk. On an item that has a
                  primary bay, S asks for a second session: type its
                  role (Tab offers one) and press Enter. Then y starts
                  it, e edits its opening in a popup, Tab names
                  the next dock and any other key cancels. The list goes
                  on working while the bay is made. Its window is then
                  shown on the right if the cursor is still on the row;
                  after a second session the right side shows its tab.
                  An item whose last bay was closed can be started
                  again
  i               make an item: type what the work is and press Enter.
                  Tab chooses between work with an agent on it, a note,
                  an idea and an area, Shift-Tab the place in the tree,
                  and Option-o the agent
  C               carry on a session that is out of quota under another
                  login: a copy of its conversation opens in a new
                  pane beside it. Answer Claude's question there:
                  "Copy to ... and continue", then "Continue". It
                  takes the first such session in the item's bays
  a               show more levels: front, then front + paused +
                  back, then every level, ideas and shelved too; the
                  line at the foot shows (fb) or (fbs) when it is
                  more than front
  w               show only the items with a running agent session
                  or headless round, at every level, in folded areas
                  too, with the areas they are in; w again shows all.
                  The line at the foot shows (running). A session
                  that starts or ends shows within half a minute. The
                  item under the cursor stays until you leave it
  s               switch the right side between each row's window and
                  its status page: the row's mark beside its state in
                  words, the picture, what needs you, what is in
                  progress, what is left and what finished recently.
                  The choice stays as you move through the list. A row
                  with no window, such as an area without a bay,
                  always shows its status page. The desk's page is
                  the page for the whole tree and begins with the
                  alerts
  c               list, in their places, the items closed in the last 14
                  days, or stop listing them. The levels are not
                  changed, and / and F look in what is listed
  R               on a closed or half-closed item: reopen it
  N               on a closed or half-closed item: type a line to make
                  a follow-up beside it, linked to it
  b               collapse the list to a narrow strip
  =               give the list its first width again
  click on a tab  in the header of tabs, above the right side: show
                  that bay of the item. The row of an item with more
                  than one bay shows the bay that was shown last
  click           go to the row; on the ⌄ or › before an area's name
                  or before the word hotlist, fold or unfold it and
                  leave the cursor where it is, or on the area when the
                  cursor's row is folded away; on « at the bottom,
                  collapse the list; anywhere on the collapsed list,
                  expand it
  double click    on an area's name or the word hotlist, go to the row
                  and fold or unfold it; on the hotlist's "+N more"
                  row, list every reminder, or only the first three
  drag            on the line between the panes, change the list's
                  width; a double click there gives the first width.
                  The width is kept for the next start of the view
  wheel           scroll the list; the cursor stays on its row
  , .             go back, or forward, through the rows that jumps left,
                  as Ctrl-o and Ctrl-i do in vim. A jump
                  is a move by -, !, ', a digit, o, r, Z, or a search. The
                  list keeps the last thirty rows, each once. '' still
                  switches between the last two rows
  -               go to the row's parent: from a bay's or a
                  headless round's row to its item,
                  from an item or area to the item or area it is under,
                  and from a row at the top of the tree to the desk. A
                  parent that is not in the list is brought in, as ' brings
                  a row in. '' goes back to the row you left
  !               go to the desk's row and show the status page for the
                  whole tree, whatever the right side was showing. !
                  again returns the cursor to the row it left and the
                  right side to what it showed; '' returns too
  ?               show this help
  Q               leave the view; it keeps running. q does nothing
                  but say so

From either side:
The small letters h, j, k and l change what is shown, and the keyboard
stays on the side where it is. The capitals move the keyboard between the
panes on the screen.
  Option-j, Option-k   go to the next or previous row, as j and k do
  Option-h, Option-l   go to the item's previous or next tab; from a
                       status page, to the tab shown last. The first and
                       the last tab are ends, and a notice says so
  Option-H, Option-L   move the keyboard to the list, or to the right
                       side
  Option-J, Option-K   move the keyboard to the pane below or above on
                       the right side
  Option-r             move to the next row that needs you, as r does
  Option-g, Option-/   move to the list and start a search, as / does
  Option-c             make an item, as i does
  Bay's other Option keys (Option-s, -a, -o and so on) act on the bay
  shown on the right. Option-p, bay's command palette, is not in the
  view: it shows a notice.
  Option-N, Option-P   do what n and p do
  Option-Space         fold or unfold the area under the cursor
  Option-?             switch between the window and the status page,
                       as s does
  Option--             go to the row's parent, as - does
  Option-, Option-.    go back, or forward, through the jumps, as , and .
                       do
  Option-!             go to the status page for the whole tree, or back
                       from it, as ! does
  Option-B             collapse or expand the list
  Option-', a letter   go to a mark, or with a digit to that row of the
                       hotlist; Option-' then ' goes back
  Option-M, a letter   mark the row the right side shows
  Option-1 to Option-9 go to that row of the hotlist
  Option-d             move between the list and the right side
  Option-D             leave the view, as Q does

Option-j, -k, -h, -l, -r, -N, -P, Option-Space and the mark keys work while
the list is collapsed or the right side is zoomed, and the row's name is
then shown on the bottom row of the terminal.
What a key has to tell you is shown there too, for three seconds, from
either side, and the next key acts at once. The list's one line at the
foot reads ? help, and says the levels, a filter or a search only when
they are not the default. Its right end repeats the desk's alerts and
problems when there are any, and the number of rows that need you.
Every other key, including the tmux prefix, goes to the window on the
right.

On a status page:
  j, k            choose the next or previous entry: a question, a
                  trial, a decision made without you, an alert, or an
                  idea or paused item under Review; with no entry to
                  move to, scroll one line. Keys typed while docket
                  runs are dropped, so none acts on the entry that
                  takes the place of one that left the page
  Space, g, G     scroll down a screen, to the top, to the end; the
                  wheel scrolls too
  d               on a decision made without you: dismiss it, which lets
                  it stand (docket dismiss)
  r               on a decision: type what to do instead and reverse it
                  (docket reverse). On a trial: type what to change
                  (docket answer). Esc gives up the line
  a               on a question: type your answer under it (docket
                  answer). Esc gives up the line
  y               on a trial: accept it (docket answer ... accepted). On
                  a question: accept its recommendation, which the bar
                  shows
                  After an answer or a reversal, the view types one line
                  into the session of the bay the entry came from,
                  or of the item's bay when the entry records none
                  and the item has one, telling it to read the answer in docket. It types
                  nothing when that session's input box holds text you
                  typed, or when it waits on a prompt; the bar says so
  c               on an alert: type what fixed it and clear the alert
                  (docket clear)
  p               under Review: promote the item to the front (docket
                  promote)
  l               under Review: keep it; it is due again in 28 days
                  (docket keep)
  x               under Review: type why and drop it (docket drop). An
                  item with bays is closed in the list instead, as x
                  there does, and the keyboard moves to the list: it
                  names the bays and what closing them loses, and
                  offers to keep them
  y               under Review: do what is recommended; a drop of an
                  item with bays goes to the list as x does
  Enter           on another item's entry, as on an area's page, go to
                  that item and show its status page; '' comes back. On
                  the page's own item's entry, go to the item and show
                  its window; on an alert, the item that owns the fix;
                  with no entry, the page's own item
  ''              go back to the row the last jump left
  o               show the item's whole record; o again returns
  s               show the row's window again
  !               go to the status page for the whole tree, or back from
                  it to the row and the page or window you left`
