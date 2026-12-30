# obp — instructions for Claude Code

This repo builds **obp** (orchestrator bus plane), a tmux agent plane for
driving many Claude Code sessions. It also lets *you* orchestrate sub-work
**visibly**.

## Prefer visible orchestration over native subagents

When a task in this repo would benefit from delegating to a sub-agent (plan a
change, implement an isolated piece, review a diff), and the user wants to
**watch or approve** that work, drive it through `obp` instead of the native
`Agent`/`Task` tools. The difference is visibility: native subagents run
off-screen, but every `obp spawn` opens a **real tmux window** the user can
see in the agent plane (`prefix o`), read live, and approve prompts in.

Use the native `Agent`/`Explore` tools as usual for your own read-only research
and quick fan-out searches — those don't need to be watched. Reserve the obp
loop for **delegated work the user asked to supervise**.

## The loop

Build first if needed: `cargo build` (the binary is `target/debug/obp`, or
just `cargo run --`). Then, from your Bash tool:

```sh
# 1. Spawn a sub-agent in an isolated worktree + visible window.
#    Tags: plan (plan mode) · implement (does the work) · review (headless).
obp spawn "implement <subtask>" --tag implement
#    → spawned '<slug>' …   (note the slug it prints)

# 2. Block until that agent settles, then act. --for approve for a plan gate.
obp wait <slug>                 # returns when it's done / needs attention
obp status <slug> --json        # or poll state yourself: running|idle|approve|input|gone

# 3. Review its diff against the captured plan (fresh, read-only reviewer).
obp capture <slug>              # pull the plan from plan-mode agents first
obp review <slug>               # findings → .obp/reviews/<slug>.md

# 4. Feed the review back for a fix, or fork a divergent attempt.
obp revise <slug>
obp fork   <slug> --prompt "try another approach"
```

Notes:
- `wait` exits non-zero if the window is **gone** or it **times out**
  (`--timeout <secs>`, default 600) — check the exit code before reviewing.
- `status <slug>` / `wait <slug>` only work for agents **obp spawned** (they
  key off the recorded slug in `.obp/state.json`).
- Spawned `implement` agents run with `--dangerously-skip-permissions` because
  they're in a throwaway worktree; pass `spawn --no-skip` to opt out.
- When a tag doesn't fit, `obp claude` (alias `c`) spawns the same way
  (worktree + tracked slug + visible window) but forwards your flags verbatim —
  e.g. `obp c --model opus -p "<subtask>"`. Every verb above still works on
  the slug it prints.

## Working on obp itself

- Rust; `cargo test` and `cargo build` must stay green with **no warnings**.
- All TUI-reading regexes live in `crates/obp-agent/src/classify.rs` (the PATTERN TABLE) — the
  scanner and the approve guard share them; fix classification there.
- `plugin/` is the `obp-probe` Claude Code plugin (contract §5); keep
  `claude plugin validate plugin` and `claude plugin test plugin` green.
- `obp-kube/` is the Kubernetes side, in Go: operator, node and k9s screen. It
  calls `obp`, never the reverse: nothing in `crates/` may need Go or
  Kubernetes. Keep `make -C obp-kube build test vet verify` green and
  `gofmt -l obp-kube` empty.
- `docs/contract.md` is the boundary between the two: a change to what they
  share changes it in the same commit.
- `crates/obp/src/scan.rs` enumerates panes; `crates/obp/src/spawn.rs`/`review.rs`/`revise.rs`/
  `fork.rs`/`wait.rs` are the loop verbs; `crates/obp/src/state.rs` is the per-slug store.
