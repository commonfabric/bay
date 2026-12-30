# Combinations of models: two designs

Written 2026-12-22 for the docket item model-combinations. Mike chose
Design A on 2026-12-28 (q1 to q4). Step 1 of its build is in the same PR as
this document.

## Purpose

Mike wants to choose which combination of models does a piece of work. His
example is a docket item that Gemini Neon, running in Antigravity (`agy`),
directs, and that GPT-6.3-Astra, running in Codex, implements.

## Words

- **Lead**: the one session that owns an item, keeps its record and talks to
  Mike. This is the existing rule of one lead for each item.
- **Helper**: an agent that the lead gives work to.
- **Round**: one run of a helper without a tmux pane. It gets a written brief,
  works, and ends with a result. Bay has these today
  (`bay agent codex --headless`).
- **Combination**: a lead's model, and the model of the helper for each role.
  The roles are `implement` and `review`.

## What works today

Tested on this machine on 2026-12-22, once each, with `agy` 1.6.1 and
Codex 0.178.0:

- Neon in `agy` started Astra 6.3 with `codex exec` and read the reply.
- Neon started a read-only Astra 6.3 round with bay's own command, waited for
  it, and got the path of the result.
- A second message to the same Codex conversation kept the context of the
  first. Bay's rounds do not offer this yet.

Tested on 2026-12-28 with step 1 built, on a throwaway repository with one
function to rewrite: Neon wrote the brief, Astra committed the change in its
clone, and Neon checked and merged it.

Tested the same day in a tmux pane, with `bay start --agent neon-astra`: Neon
got its instruction, made a branch and wrote a brief. Antigravity then asked
permission to run `bay agent --headless`, and the test ended there. Without a
pane it had not asked.

Not tested: any real piece of work, or a round started from a lead's pane.

In that trial `agy` ran Neon's first bay command in a
sandbox, and the round failed because it could not read the load gate's
settings. The lead is therefore told to run bay outside any sandbox.

Gaps in bay that both designs meet:

- A round takes a program and `--model`, not a named agent with a fixed model.
- With no program named, a round always runs Codex.
- Every round starts with no memory of the round before it.
- Only Codex can implement in a round. Codex and Claude can review.
  Antigravity cannot run in a round, so in Design A it can only be the lead.
- Bay records which conversation started a round only when Claude started it.

## Evidence

People build this pairing. A search found several small published plugins in
which Gemini directs Codex, one of them with exactly these two models. It
found no measurement of the pairing against either model alone.

For combinations in general, the evidence is mixed:

- Saving cost has moderate support: a strong model that plans for a cheaper
  one comes close to the strong model alone.
- Better results than one strong model alone have weak support. Several
  studies found no gain or a loss.
- Review by a different model has the best support, and it depends on the
  direction. In one study of 116 tasks, Claude reviewing Codex's work raised
  success from 71.6% to 89.7%, and Codex reviewing Claude's work lowered it
  from 91.4% to 82.8% (arxiv.org/abs/2607.21656).

So a combination is a choice for Mike to try. It is not a new default, and bay
should record enough to judge it.

Antigravity also offers "Orchestrator (Neon)", which pairs a planning model
with an executing model. Google's list of executing models has no GPT model,
so it does not provide this combination.

## Design A: the lead directs, and bay supplies the helpers (decided, q1)

### Naming and storage

Bay's config already lets a person name an agent that has a fixed model. A
combination is such an agent with one new field, `helpers`:

```toml
[agents.astra]
extends = "codex"
launch_args = ["-m", "gpt-6.3-astra"]

[agents.neon-astra]
extends = "antigravity"
launch_args = ["--model", "gemini-4-neon-high"]
helpers = { implement = ["astra"] }
```

Every place that takes an agent's name then takes a combination. Bay already
records the agent's name on its pane and uses it on recovery, so the
combination survives a restart with no new stored field.

### The example, from start to finish

1. Mike runs `bay start <item> --agent neon-astra`.
2. Bay opens Neon in the item's bay. Its first instruction is the usual one,
   to take over the item, plus a paragraph that bay writes from `helpers`: who
   the implementer is, how to start a round, and what a brief must contain.
3. Neon reads the record, plans, and writes a brief for the first piece.
4. Neon runs `bay agent --headless --role implement --brief brief.md`. It does
   not name a model. Bay takes Astra from the combination.
5. Astra works in a private clone and commits. Bay brings the commits back as
   a branch, such as `implement/r12`.
6. Neon reads the diff, runs the tests, and merges the branch into the item's
   branch or sends a correction, which the same helper does in a further
   round (step 2 of the build).
7. Neon removes the round's clone (`bay agent remove-clone r12`) and its
   branch. The work is not done until every round is cleaned up.
8. Neon pushes, opens the PR and keeps the item's record, as any lead does.

Neon's own reading of the diff is the review by a different model. A
combination can also name a `review` helper for a third opinion.

### One action

Any session can use a named agent for one round:
`bay agent astra --headless --role implement --brief brief.md`. This needs no
combination, and works from a Claude session.

### What Mike sees and can stop

- He talks to Neon in its pane.
- Rounds show beneath the item in the docket list, as they do today, with the
  helper's model added.
- `bay agent stop r12` ends a round. To change its direction, he tells Neon.

### What the lead may edit (decided, q2)

The lead hands out the implementation. It may make small edits itself: a merge
conflict, a comment, or a fix of a few lines for a failing check. The
instruction that bay adds says this.

### What enforces it

A round that names no agent, started in the lead's bay, gets the
combination's helper. A round that names the bay from outside it goes to
Codex. The division of work is an instruction: the lead could still write
code itself. The rounds and commits show whether it did.

### Quota and logins (decided, q3)

- Bay chooses among logins of the same program as it does now.
- What happens when a model's quota runs out is the user's choice, made for
  each model where the combination is defined. A role's helpers are a list,
  in order of preference. The lead has its own `fallback_agents`.
- A fallback replaces a model, not the combination. The agent that takes the
  lead's place directs the lead's helpers. A helper's own `fallback_agents`
  are tried right after that helper.
- With no fallback given, bay does not replace a model: the lead's program
  stays, and a round is refused with the reset time. `bay quota plan` and
  `bay sf move` follow the lead's own list too.
- Bay reads quota for each login, not for each model, and only Codex can
  implement in a round. So a fallback for the implementer helps only when
  another program can implement, which is not built.
- Work on both sides spends quota: Neon's on Antigravity, Astra's on Codex.

### What is recorded

For each item: the combination, its number of rounds, their time and tokens,
how many corrected an earlier round, how many ended with no result, and the
PR. `bay agent ls --by-item` prints it. Bay cannot tell whether a lead threw
away commits that a round made, so those rounds are not marked. The lead's own
time and tokens are not counted. This allows a comparison over many items. It cannot prove that
one combination is better, because the items differ.

### Build steps

1. Named agents in rounds, the `helpers` field, the added instruction, the
   model in the list, the starting conversation of an `agy` or Codex lead, and
   the fallbacks. This is enough to try the example on a real item.
2. Corrections: `bay agent --headless --continue r12 --brief fix.md`. It is a
   new round, with its own number and clone, in the same conversation. A
   round's record is written once and its clone can be removed, so neither is
   used again. The paused item
   headless-agents owns follow-ups and waits for bay's messages between
   agents. A correction from the lead that started the round does not need
   those messages, so this part can be built first.
3. The record of rounds, time and tokens for each item.

## Design B: bay runs the loop (not chosen)

Mike runs a command such as `bay run <item> --plan plan.md --agent neon-astra`.
A bay program, not a model, moves the work through fixed stages: Neon turns
the plan into briefs, Astra implements, bay runs the repository's checks, Neon
reviews, and Astra corrects, for at most three passes. Bay then stops and
reports.

Compared with Design A:

- **For**: the stages always happen in order, neither model can skip one, and
  runs are easier to compare.
- **Against**: it needs a way to run Antigravity in rounds, a list of checks
  for each repository, saved state for a loop that is interrupted, and rules
  for when to stop. Work that does not fit the stages, such as a design or an
  investigation, cannot use it. It also repeats what the stage-loop skill
  does.

Design B can be added on top of Design A later, since it uses the same named
helpers and corrections. If trials show that leads skip steps, that is the
reason to add it.

## Considered and rejected

- A separate `[combinations]` section in the config: a second kind of name
  for the same places that take an agent's name today.
- The helper in its own pane, with the lead typing into it: bay cannot tell
  reliably when a turn ends, and typed text can answer an open prompt.
- Codex as a tool server inside `agy`: bay could not show or stop the work.
