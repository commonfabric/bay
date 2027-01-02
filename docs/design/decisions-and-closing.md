# Decisions and closing - design

Written 2026-12-30 for the docket item `decisions-never-block-closing-an`.
Status: approved by Mike on 2027-01-02, with the recommended option of each of
the four questions on that item. The text below follows those options.

## Problem

While an agent works on an item, it makes choices without Mike. Docket
records such a choice as a decision (`docket decided`), which Mike later
dismisses, to let it stand, or reverses.

Two things go wrong today.

- **Decisions disappear.** A closed item leaves the list as soon as its
  bays are closed. Its undismissed decisions leave with it. On 2026-12-30,
  105 closed items held 1,016 decisions that nobody dismissed. Three of
  them were marked major.
- **Costly choices are recorded like cheap ones.** A choice that is hard
  to reverse can be recorded as a decision, so the item can close, and the
  work can ship, before Mike reads it.

Asking Mike about every choice would fix both, but closing would then wait
on him for things that do not matter.

## Two kinds of choice

**A choice that needs Mike's word** is one that is costly or impossible to
reverse after the work ships, or that changes something he approved:

- a change to a design he approved;
- a storage layout, or a move of stored data;
- deleting or dropping something;
- anything visible outside this machine;
- an exception to a stated rule.

The agent asks it as a question, with a recommendation. When the agent is
confident, it gives the question the weight minor and keeps working on the
recommendation. The step that cannot be undone waits for the answer: the
merge, the data move, the deletion or the message sent.

**A choice for his information** is cheap to reverse, even after the item
closes. The agent records it with `docket decided`. It never blocks
closing.

## When an item can close

1. Every open question and every open trial blocks an agent's close,
   whatever its weight. This is the rule docket has today.
2. A decision never blocks a close, whatever its weight.
3. Mike can close an item in the list with questions open. The list shows
   them first and withdraws them as "ignored at close". This is also as
   today.

Weight does not enter rule 1. By the definitions above, a choice whose
answer closing need not wait for is a decision, so an agent that finds a
question blocking a close for no good reason has asked the wrong kind. It
withdraws the question and records a decision.

## A closed item stays in the list until its decisions are dismissed

An item that closes with undismissed decisions keeps its row, in its place
in the tree, at every level setting and without pressing `c`:

    ■ model-combinations  12-30 finished +4

- `■` is the mark a closed item has now. `+4` is the number of undismissed
  decisions. It is drawn in the color of something to read, not dim.
- The row does not count as needing Mike. `r`, which goes to the next row
  that needs him, does not stop on it.
- A closed item that also has a bay left shows the half-closed mark `⊡`,
  the reason, and the same `+4`.
- An area is shown while a closed item beneath it is shown.
- When the last decision is dismissed, the row leaves the list. For 14 days
  `c` still lists it, as now.

The page of such an item shows its decisions whole, with their keys. Under
its title it says "Closed. It stays in the list until its 4 decisions are
dismissed or reversed", in place of "Nothing of it is left".

This applies to every way of closing: finished, dropped, and dropped at a
review. `docket close` prints how many decisions keep the item in the list.

### Items closed before this is built

`docket close` writes a field on the item, `decisions: "wait"`, when it
closes with undismissed decisions. Both programs keep a closed item listed
only when it has that field and an undismissed decision. `docket reopen`
removes the field.

Items closed earlier have no such field, so they do not return to the list.
Their decisions stay in their records, and none is marked dismissed. At
install, `docket relist --since 2026-12-30` sets the field on the items closed
since the day Mike asked for this. The desk's page counts the rest in one line,
and `docket questions --closed` lists them.

### Reversing a decision of a closed item

Reversing a decision asks for work, and a closed item has nobody to do it.
So `docket reverse` on a closed item also reopens it, at the front. A closed
item has no open item beneath it, so each closed item above it is reopened
too, as `docket reopen` also does. The page's notice names them all. The area's session, which follows the items beneath
it, hears of both.

## The desk's page gathers every decision

The page for the whole tree gets a last section, "Decided without you, in
every item". It holds each undismissed decision that is not major, of every
open item at every level and of every closed item in the list.

- Decisions are grouped by item. Closed items come first, because nothing
  else will bring Mike back to them. Then come open items, in the order of
  the tree. Within an item the oldest is first.
- Each decision is shown whole: what was decided, why, and its keys.
- The section is last, so that it pushes nothing else down. On 2026-12-30
  it would hold 197 decisions from 42 open items.
- A line under "Acknowledge" near the top gives the count, and the key `A`
  moves to the section's first decision.

Major decisions stay under "Acknowledge", and now include those of closed
items in the list. The limit of five entries from each area does not apply
to the new section. The pages of the other areas do not change.

## One key dismisses all of an item's decisions

On a status page, `D` on a decision dismisses every decision of that
decision's item that the page shows. `d` still dismisses one.

- The page passes the ids it shows: `docket dismiss <item> d2 d4 d5`. It
  does not use `--all`, so a decision recorded after the page was drawn is
  not dismissed unread. If one of the ids was settled elsewhere, docket
  refuses the whole command, the page is drawn again, and a notice says so.
- `D` leaves out major decisions, which take `d` one at a time. The notice
  says how many are left.
- There is no confirmation. The notice names the ids that were dismissed,
  and `docket show` still prints them.
- `D` does nothing in the list, because the list does not show what the
  decisions say.

## No new major decisions

A choice that deserves the weight major needs Mike's word, so it is a
question. `docket decided --weight major` is refused, and so is a decision
whose text begins "EXCEPTION TO A STATED RULE". `docket weigh` refuses to
raise a decision to major. The refusal says to use
`docket ask --weight minor` instead. Major decisions that exist stay as
they are until Mike settles them.

This replaces Mike's ruling of 2026-12-01, under which an agent with high
confidence may decide an exception to a stated rule and flag it for him to
acknowledge. Mike confirmed that in question 3 on the item.

## Draft text for the agent instructions

Mike approved this text, and said that the item's session applies it once
the programs are installed.

### docket.md, "Questions for Mike go in docket"

Replace the bullet that begins "`--weight minor`" with:

> - `--weight minor`: you have a confident recommendation, and you go on
>   working with it, so the answer only overrides it. Before you ask,
>   check that the choice needs his word at all: see "Ask or decide".

Add after the list of weights:

> ### Ask or decide
>
> A choice needs Mike's word when it is costly or impossible to reverse
> after the work ships, or when it changes something he approved:
>
> - a change to a design he approved;
> - a storage layout, or a move of stored data;
> - deleting or dropping something;
> - anything visible outside this machine;
> - an exception to a stated rule.
>
> Ask it with `docket ask` and give your recommendation. When you are
> confident, add `--weight minor` and keep working on the recommendation.
> Do not take the step that cannot be undone, such as the merge, the data
> move or the deletion, until he answers. The item does not close until he
> answers.
>
> Every other choice is yours. When it is questionable, record it with
> `docket decided`. It never blocks closing: a closed item stays in his
> list until he has dismissed its decisions. Do not hold an item open for
> him to read them, and do not ask him to.
>
> When you cannot tell which kind a choice is, ask yourself what it would
> cost to reverse it a month after the item closes. If the answer is one
> small PR, record a decision.

### docket.md, "How an item's work proceeds"

In step 2, replace "Do not ask Mike during this step. Make the ordinary
decisions of implementation yourself. Record each questionable decision as
a "decided without you" entry: what you decided and why." with:

> Make the ordinary decisions of implementation yourself, and record each
> questionable one as a "decided without you" entry: what you decided and
> why. Ask Mike during this step only about a choice that needs his word,
> as "Ask or decide" says.

In step 6, after "no open question", add:

> Undismissed decisions do not hold the close.

### area-session.md, "Answer what an item's session cannot"

Replace the paragraph that begins "An exception to a stated rule may be
decided" with:

> An exception to a stated rule is asked, not decided, whatever your
> confidence. When confidence is high, ask it with `--weight minor`, so
> that work goes on while it waits. A design decision about what something
> may touch is his. (M)

In "Land the work, watch main, close items", replace "Log the closing on
both items, and leave its open decisions for Mike." with:

> Log the closing on both items. Its undismissed decisions do not hold the
> close; docket keeps the item in his list until he dismisses them.

## Building it

Two changes, in this order. Each works without the other. The text for the
agent instructions goes in with the first, because docket then refuses what
the present text tells agents to do.

1. **docket**: the field, the message at close, reopening on a reversal,
   the refusals, and `docket questions` counting and listing the decisions
   of closed items.
2. **bay**: the row, the closed item's page, the desk's section, and the
   keys `D` and `A`, with the guides.

Mike tries the bay change before it lands, because it changes what he sees
and the keys he presses.
