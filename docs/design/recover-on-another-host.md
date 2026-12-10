# Bringing docket and bay back up on another machine: options

Written 2026-12-07 for the docket item `recover-on-another-host`, as a
comparison for choosing a direction. Option A was chosen, and is built as
`bay backup` and `bay backup restore` (see "How option A is built" at the
end).

## What this machine holds today

Measured on 2026-12-07 on the MacBook Pro (10 cores, 32 GB memory, disk 89%
full).

| Kind | Where | Size | Lost if the machine dies? |
|------|-------|------|---------------------------|
| Docket's items, history and questions | `~/.local/share/docket` | 6 MB, 240 items | Yes. There is no copy anywhere else. |
| Bay's config | `~/.config/bay` | 20 KB | Yes, but it is short and could be rewritten by hand. |
| Bay's record of docks, bays and panes | `~/.local/share/bay` (`manifest.json`, `archive.json`, hourly backups) | 48 MB | Yes. The hourly backups sit on the same disk. |
| Worktrees | `~/projects/<dock>-worktrees/bN` | 241 folders; `~/projects` is 192 GB in all | Committed and pushed work survives on GitHub. Everything else in them is lost. |
| Work that is not pushed, in open bays | the worktrees of the 71 bays bay has open | 5 bays with uncommitted changes, 5 with commits on no remote | Yes. |
| Work that is not pushed, in all worktree folders | all 241 folders | 27 with uncommitted changes, 103 with commits on no remote | Mostly old folders whose work was squash-merged. Some of it may matter. |
| Claude Code conversations | `~/.claude/projects` | 2.6 GB | Yes. Without them, an agent cannot resume its conversation. |
| Codex conversations | `~/.codex/sessions` | 8.0 GB | Yes. |
| tmux windows and panes | the running tmux server | none on disk | Yes, but bay's record already describes them (see below). |
| Logins and keys | macOS keychain, `~/.ssh` | small | Yes. They must be set up again by hand on any new machine, and should be. |

## What bay can already rebuild

`bay recover` exists today for the case where tmux restarts, such as after a
reboot. It reads bay's record and, for each open bay, makes the tmux windows
and panes again and starts each agent again with its resume arguments, so the
agent continues its conversation. Bay's record already holds, for each agent
pane, the program, the login folder, the conversation id and the path of the
conversation file.

`bay recover` skips a bay whose worktree folder is missing
(`internal/engine/recover.go`, where it checks the folder exists and
continues to the next bay). So on a new machine with only the record copied,
it would rebuild nothing.

Claude Code files each conversation under a folder named after the absolute
path of the worktree. A conversation can be resumed on another machine only if
the worktree is at the same path there, which means the same home folder
(`/Users/mike`). Bay's record holds absolute paths too. So every option below
assumes the new machine uses the same user name and the same folder layout.

## What no option can bring back

- Running programs: a test in progress, a development server, an agent's turn
  that was half done. An agent resumes from the last thing its conversation
  file recorded.
- Files that git ignores, such as installed packages and build output. Bay's
  prepare steps can rebuild these, at the cost of time on first use.
- Local copies of real data that are kept out of git on purpose. These would
  need their own decision about whether they may be copied at all.
- Anything written after the last copy was taken.

## Option A: a portable copy, and a restore command

A background job copies the state off the machine on a schedule. A new
`bay backup restore` command puts it back on a fresh machine.

**What goes into the copy**

- Docket's state folder and bay's config and data folders, whole.
- For each open bay, the work that is not on GitHub: the commits on no remote,
  as a git bundle (one file holding those commits), and the uncommitted
  changes, including new files that git does not ignore.
- The Claude Code and Codex conversation files. The copy can be limited to the
  conversations that bay and docket record for open bays and items, which is
  much smaller than the 10.6 GB in all.

**Where it lives.** An encrypted backup store, such as `restic` writing to a
cloud bucket or to another machine on the tailnet. The store keeps only what
changed since the last copy, so hourly copies stay small after the first one.
Conversation files and uncommitted files can contain secrets that a tool
printed or that sit in an untracked file. For that reason the copy should go to
encrypted storage that only Mike can read, and not to a GitHub repository. The
key for the store would live in the keychain, and Mike would also need to keep
it somewhere outside this machine, or the copy cannot be opened.

**How often.** Hourly by default, matching bay's existing hourly record
backups. The copy of docket's and bay's state takes seconds. The copy of
worktree changes needs a `git` call per open bay, which is about 71 calls.

**Restoring.** On the new machine, Mike installs the tools, logs in to GitHub,
Claude and Codex, and runs `bay backup restore`. For each open bay it would:

1. clone the dock's repository if it is missing;
2. make the worktree at its recorded path, at its recorded commit;
3. apply the bay's bundle and uncommitted changes;
4. run the dock's prepare steps;
5. put the conversation files back in place.

Then the existing `bay recover` rebuilds the tmux windows and resumes the
agents.

**Cost to build.** A few days of agent work: the copy job, `bay backup restore`, and
a test that restores into an empty home folder. The tmux rebuild already
exists.

**Cost to run.** Tens of GB of storage at most, which is a few dollars a month
in a cloud bucket, or free on a machine Mike already has.

**What it changes about daily use.** Nothing that Mike sees. The copy job
runs in the background, under the load gate.

**What it does not give.** Recovery takes hours, not minutes: buying or
preparing a machine, logging in, and cloning 192 GB of repositories and
prepare output. Up to an hour of work can be lost.

## Option B: a second machine that keeps a live copy

The same copy as option A, but taken every few minutes to a second Mac (a Mac
mini, for example) that has the repositories cloned and the tools installed
already. The second machine stays idle until it is needed. When it is needed,
Mike runs `bay backup restore` there and works from it.

**What it adds over A.** Recovery in minutes, because the repositories,
packages and logins are already in place. The loss window shrinks to a few
minutes.

**Cost to build.** Option A, plus keeping the second machine's clones and
installed tools current. The copy must go one way only. If two machines ran
bay against the same files at once, their records would conflict, so the
standby must never run bay until restore is called.

**Cost to run.** A second Mac (roughly $600 to $1,400 once), its power, and
a little of Mike's time to keep it updated.

**What it changes about daily use.** Nothing, until it is used.

## Option C: run the sessions on a remote machine

The tmux server, bay, docket and the agents all run on a remote machine. Mike's
laptop becomes a terminal: Ghostty opens `ssh <host>` and attaches to tmux
there. If the laptop dies, nothing is lost. Mike picks up another laptop and
connects.

The remote machine could be a cloud Linux machine, a cloud Mac (AWS rents
these by the day, at about $470 a month), or a Mac mini Mike owns at home or
in a hosting centre. This option still needs option A's copy, because the
remote machine is now the one machine that matters. A cloud machine's disk
snapshots cover part of that.

**What changes about daily use.** These are the parts of today's setup that
assume everything runs on the laptop:

- **Ghostty and bay's terminal windows.** Bay opens a Ghostty window per dock
  on the machine it runs on. With bay remote, that step would have to run on
  the laptop and open a window that connects over ssh. This is new code.
- **The docket view.** It runs inside tmux, so it works over ssh as it is.
- **The load gate.** It would measure the remote machine, which is what
  matters there. The laptop would no longer be shared between Mike's own
  programs and the agents, so the gate would rarely hold.
- **Hooks and notifications.** Claude Code's hooks would run on the remote
  machine. Anything that shows a macOS notification or plays a sound on the
  laptop would need a way back to the laptop.
- **The editor.** `default_editor = "code"` would need VS Code's remote
  editing over ssh.
- **Browser work.** Agents that drive Chrome on the laptop (Claude in Chrome)
  could not reach it from a remote machine. Browser tests would run in a
  browser on the remote machine, which Mike cannot watch without extra setup.
- **macOS-only tools.** On a Linux machine, anything that relies on macOS
  (the keychain, `launchctl`, memory-pressure readings in the load gate,
  `pbcopy`) would need a Linux equivalent. On a remote Mac these keep working.
- **Delay.** Every key press goes over the network. Over a home connection to
  a nearby cloud region this is barely noticed. On poor hotel or train
  connections it is.

**Cost to build.** Weeks rather than days: setting up the machine, moving the
terminal-window code to the laptop side, routing notifications back, and
fixing whatever else assumes a local Mac.

**Cost to run.** $100 to $500 a month for a machine at least as large as this
laptop (10 cores, 32 GB), depending on Linux or Mac and on whether it runs
around the clock.

**A remote-session product instead of ssh and tmux.** Claude Code's own
remote sessions run in a provider's cloud and are reached from a browser or
phone. They do not run bay's tmux layout, the docket view, the load gate or
these hooks, so adopting them would mean replacing bay's way of working,
not moving it.

## Comparison

| | A: portable copy | B: second machine | C: remote host |
|--|--|--|--|
| Recovers docket and bay state | yes | yes | nothing to recover; still needs A's copy |
| Recovers work that is not pushed | up to the last hourly copy | up to the last copy, minutes old | nothing lost if the laptop dies |
| Rebuilds bays, worktrees and tmux | yes, with `bay backup restore` | yes, and faster | not needed |
| Resumes agent conversations | yes, if the home path is the same | yes | not needed |
| Time to be working again | hours | minutes | minutes, on any laptop |
| Cost to build | days | days, plus upkeep | weeks |
| Cost to run | a few dollars a month | a Mac once, plus upkeep | $100 to $500 a month |
| Change to daily use | none | none | large: terminal windows, notifications, editor, browser work |

## Recommendation

Build option A first. It covers what is actually lost today: docket's state,
bay's record, the conversations, and the uncommitted and unpushed work in the
open bays. It costs a few days and changes nothing about daily use. Both
other options need the same copy and the same `bay backup restore` command, so
none of the work is wasted if Mike later chooses B or C.

Decide on B or C later, with A in place. B is worth it if hours without a
working machine is too long. C is worth it if Mike wants to work from any
machine, not only to recover from losing one. Its changes to the terminal
windows, notifications and browser work make it a separate project.

## How option A is built

- `bay backup` writes into `backup-work/` in bay's data folder a record
  of each open bay's work, and copies of bay's config folder, bay's data
  folder and docket's state folder. Bay's data folder is copied while
  bay's record's lock is held, and docket's folder while docket's lock is
  held, so that no change that spans several files is copied half made.
  Restic then copies that folder and the conversation files of open bays,
  and the folder is removed. The monitor starts the copy as a detached
  program every `interval_minutes`, at low CPU and disk priority. When
  `[backup] gate` names a command, such as `load-gate --check`, the
  monitor runs it first and makes the copy only when it exits 0. A copy is
  stopped after `timeout_minutes`.
- A bay's work is recorded without changing its checkout or its
  repository. Bay copies the index to a temporary file, runs `git add -A`
  against the copy, and writes a commit of the resulting tree whose parent
  is HEAD. Git writes these objects to a temporary object folder, which
  reads the repository's own objects as an alternate. The commit takes
  HEAD's dates and a fixed author, so a checkout that has not changed
  gives the same commit each hour. The objects of that commit that the
  default branch of the dock's origin does not reach are written to a pack
  file with `git pack-objects`. Other remote-tracking refs are not used,
  because a branch can be deleted or rewritten on the remote while its
  local ref stays: after a pull request is merged, for example. The
  default branch is assumed not to be rewritten.
- A file that cannot be read is left out with a warning, and the copy is
  still made. Restic reports this with exit code 3.
- Restic finds each copy's predecessor through `--parent`, because the
  list of paths changes as bays open and close. For the same reason,
  `restic forget` groups snapshots by tag, not by host and paths.
- `bay backup restore` finds the snapshot once, among those tagged `bay`.
  It holds the backup lock throughout, so that no scheduled copy is made
  mid-restore, and does not start the monitor. It reads the record from
  that snapshot first, and refuses when the home folder differs. It then
  refuses, unless `--force`, when a file here that the copy would write
  over changed after the copy began. "Began" is the time in the copy's
  record, taken before the state folders are copied, not the snapshot's
  time, which is when restic started. Bay's and docket's folders are moved
  into place under their owners' locks. Where one side holds a file and
  the other a folder at the same path, restore stops rather than delete
  either. It restores
  the snapshot into a folder in bay's data folder and moves the files into
  place. For each bay it loads the pack, adds the worktree at the snapshot
  commit, resets the index to HEAD so the changes show as unstaged,
  switches back to the branch, clears the record of prepare steps, and
  starts them. It exits with an error when a bay could not be made again.
- A scheduled copy that fails raises a docket alert, which the next copy
  made clears. An alert cleared by hand is raised again at the next
  failure. A copy held by the gate is recorded in the status, and raises
  the same alert once no copy has been made for three intervals. `bay doctor` warns when the last copy failed, had warnings,
  or is old.
- Measured on 2026-12-07 with `bay backup --dry-run`, before the change to
  copy every commit not on the default branch: recording the work of 74
  bays took 20 seconds and wrote 6.9 MB of packs. A first copy reads
  3.8 GB in all.

Known gaps:

- Local branches other than the one a bay has checked out are not copied
  when they are on no remote.
- A new file that git does not ignore is copied whatever its size.
- Commits in submodules, and files stored with Git LFS, are not copied.
  Clean filters, such as Git LFS's, still run when a bay's work is
  recorded.
- The work of bays in a dock with no origin is not copied; a warning
  says so. Restore could not clone such a dock.
- A checkout already present when restoring is left as it is, and may
  not match the copy.
- Files written after the last copy are lost.
