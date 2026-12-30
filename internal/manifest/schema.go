package manifest

// schemaJSON is record/schema.json: what each file of the record holds and
// what each field means. bay doctor checks the record's files against the
// fields it names.
const schemaJSON = `{
  "format": 1,
  "about": "Bay's record of its docks and bays. Each file is JSON and is replaced whole when it changes. Every file has \"format\", the version of this layout. Times are unix seconds.",
  "files": {
    "whole.json": {
      "about": "The order of the docks, and what belongs to no one dock.",
      "fields": {
        "id": "the record's id, which each of its files in docket's items gives",
        "items": "docket's items folder, relative to this folder; absent while no bay's file is there",
        "docks": "the names of the open docks, in order",
        "describe_status": "the health of the summarizer that writes bays' descriptions: last_success_at, consecutive_failures, failing_since, last_failure_at, last_error"
      }
    },
    "docks/<dock>/dock.json": {
      "about": "One open dock: a git checkout, its tmux session and its terminal window.",
      "fields": {
        "name": "the dock's name, and its tmux session's name",
        "path": "the git checkout the dock owns",
        "worktree_dir": "the folder for the dock's bays' worktrees; empty for <path>-worktrees",
        "agent": "the agent a new bay starts, a key of the config's agents",
        "agent_args": "extra arguments for each agent, by agent",
        "terminal": "the terminal program that shows the dock: command, bundle_id",
        "trust_prompt_dismissed": "true once the agent's folder-trust prompt was answered for the dock",
        "panes": "the dock's own panes, such as its editor; each as in a bay file",
        "windows": "the tmux windows of the dock's own panes; as in a bay file",
        "bays": "the ids of the dock's open bays, in order; each has a file in bays/, or in its item's folder",
        "closed_panes": "panes closed in the last hour, newest last, that bay undo-close can bring back: closed_at, kind, surface"
      }
    },
    "docks/<dock>/bays/<id>.json": {
      "about": "One open bay that has no docket item: a unit of work, usually one branch and pull request, in its own worktree.",
      "fields": {
        "id": "the bay's id, such as b1123; it never changes",
        "name": "the bay's label; empty until one is set",
        "type": "worktree, external or home",
        "path": "the bay's folder",
        "description": "a short label shown in lists",
        "description_source": "who wrote the description: empty for a person, auto for the summarizer",
        "item": "the item the bay works on, when docket has no item of that name",
        "item_since": "when item was set",
        "role": "the bay's job in its item; empty for the item's primary bay",
        "state": "the lifecycle word the bay's agent set, such as pr or ci",
        "worktree": "for a worktree bay: branch, pr (its number), merged (true once the branch is in the default branch)",
        "pending_close_at": "when the bay closes by itself unless a pane is added first; 0 for never",
        "close_blocked": "why bay could not close the bay, when known",
        "closing_since": "when the cleanup of a closed item began to remove the bay",
        "removing_since": "when the removal of the bay's worktree began",
        "kept": "in a closed bay: the worktree was kept",
        "kept_holds": "in a closed bay: what the kept worktree held that is nowhere else",
        "saved": "in a closed bay: the git ref in the dock's repository that keeps the files the worktree had when it was removed, for 30 days",
        "left": "the Claude conversations that went on under another login: id, login (its folder), file, since (when the pane it left had itself taken the conversation over), left_at, resume (the shell command that resumes it)",
        "panes": "the bay's panes, in order: id (unique in the bay), name, type (agent, shell, cmd or editor), backend (tmux-pane or gui-app), agent (a key of the config's agents), account (the login the agent runs under; empty for its default), command (for a cmd pane), conversation (in a closed bay: the agent conversation that ran in it; in an open bay: the one an older bay recorded, which closing the bay keeps when the list of what runs in each pane does not name the pane), carried_on (for a pane whose conversation goes on in another pane, until bay closes it: conversation, surface (that pane's id), name and state (what it gave that pane), file, size and sha256 (of what was copied), pid and listed (the process that held it, and when that was seen), left_open (why bay does not close it), moved (true when the other pane has the work, from a handoff file, and not the conversation), working (true when the session of a Claude was not known to be idle when its work was moved: bay closes the pane when its turn ends)), carried_at (when the pane took a conversation or work over from another pane), carried_limit (when Claude wrote the usage-limit notice for which the conversation was last carried on), state (the lifecycle word its agent set), app (for a gui-app pane: command, bundle_id)",
        "windows": "the bay's tmux windows: group (the window's number in the bay) and layout, a tree of the window's panes. Each node is pane (a pane id), dir (h or v: how the pane was split from the node above it), from (only at the top of a tree: the pane it was split from, if not in this window) and splits (the panes split from it, in order)"
      }
    },
    "items/<item>/tabs/<dock>-<id>.json": {
      "about": "One open bay that works on a docket item, in the item's folder in docket's items (whole.json says where they are). The folder it is in says which item the bay works on. Bay writes this file, under the locks of this folder; docket only reads it.",
      "like": "docks/<dock>/bays/<id>.json",
      "fields": {
        "dock": "the bay's dock",
        "record": "the id of the bay record the file belongs to, as whole.json gives it; bay leaves a file of another record alone"
      }
    },
    "docks/<dock>/state.json": {
      "about": "What holds only while the dock's programs run, or speeds bay up. Bay finds it again or works without it.",
      "fields": {
        "session_id": "the id bay gave the dock's tmux session; another id means the tmux server started again",
        "terminal_pid": "the process id of the dock's terminal program",
        "panes": "the tmux ids of the dock's own panes, by pane id: pane_id, window_id, app_pid",
        "bays": "by bay id: item_folder (the folder in docket's items where the bay's file was last written, so that a read need not look at every item), last_focused (a pane id), last_active, pr_checked_at (when bay last asked GitHub for the branch's pull request), description_summarized_at, description_input_hash and description_stable_streak (the summarizer's back-off), prepare (the state of each prepare step), pending_surfaces (panes waiting for prepare steps), panes (tmux ids by pane id)"
      }
    },
    "docks/<dock>/closed.json": {
      "about": "The dock's closed bays, oldest first, in the form manifest.json gave them. A dock that is closed keeps this file.",
      "fields": {
        "bays": "each closed bay, as manifest.json held it, with order (its place among the closed bays of the dock) once bays' files are in docket's items; from then on, only those that have no item in docket"
      }
    },
    "items/<item>/tabs/closed.json": {
      "about": "The item's closed bays, oldest first, in the item's folder in docket's items. Bay writes this file; docket only reads it.",
      "fields": {
        "bays": "each closed bay, as in the closed.json of a dock, without item, and with dock (the bay's dock) and record (the id of the bay record it belongs to); bay leaves one of another record alone"
      }
    },
    "changed": {
      "about": "An empty file whose change time is that of the last change to the record."
    },
    "locks/": {
      "about": "Empty files that bay locks: all.lock (a change to the whole record runs alone), items.lock (a change under a rule that spans docks), closed.lock (a change to closed bays), open-<dock>.lock and closed-<dock>.lock (a change to one dock)."
    }
  }
}
`
