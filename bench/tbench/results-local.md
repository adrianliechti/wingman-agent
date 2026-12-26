# Three Terminal-Bench tasks on the same model

26 December 2026 · [Per-task results](results-local.csv) · [Run locally](README.md#compare-the-current-checkout-with-claude-code-and-codex)

The [runtime follow-up](../acpflow/runtime-results.md#terminal-bench)
repeats the same three tasks after the scheduling, retry and edit fixes.

**Codex passed one task. Wingman and Claude Code each passed none.**
Wingman used 14.3% less total input than Claude Code and 15.7% less than
Codex. It took 16.3% and 12.5% longer respectively. The smaller starting
context did not translate into faster runs or higher scores on this sample.

| Client | Tasks | Checks | First input¹ | Total input | Uncached | Output | Requests | Agent time |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Wingman, unattended | 0/3 | 133/140 | 8,346 | 294,880 | 82,969 | 37,167 | 17 | 281.47 s |
| Claude Code 2.1.358 | 0/3 | 134/140 | 16,062 | 344,181 | 100,140 | 33,517 | 14 | 242.02 s |
| Codex 0.180.0 | 1/3 | 135/140 | 12,947 | 349,997 | 96,709 | 35,257 | 16 | 250.14 s |
| Wingman, with action reviews | 0/3 | 134/140 | 8,253 | 347,170 | 161,276 | 34,398 | 20 | 258.17 s |

¹ First input is the median first request including task and workspace.
Other columns are totals. Agent time includes generation and tool execution.
It excludes setup, installation and verification. Uncached input subtracts
cache reads only. Lower input can coexist with longer generation, more
output and additional tool rounds.

## What failed

| Task | Wingman | Claude Code | Codex | Wingman with reviews |
| --- | ---: | ---: | ---: | ---: |
| `session-window-debug` | 6/7 | 6/7 | **7/7** | 6/7 |
| `wal-recovery-ordering` | 95/97 | 96/97 | 96/97 | 96/97 |
| `bun-sourcemap-leak` | 32/36 | 32/36 | 32/36 | 32/36 |

The benchmark gives a task one point only when the entire verifier succeeds.
The check counts help locate failures. They are not partial benchmark points,
and the WAL task accounts for 97 of 140 checks.

- **Session windows.** Only Codex passed the idle-source watermark check.
- **WAL recovery.** The unattended Wingman solution failed two checks related
  to the durable prefix on the first run. For the other three solutions the
  same worker check failed intermittently. The pinned verifier first failed
  on repeat 5 for Claude Code, 8 for Codex and 2 for Wingman with reviews.
  The verifier requires up to ten successful repeats. The table shows the
  failed repeat, counting each check once.
- **Source maps.** All four attempts failed the same four variant checks
  for local paths, private constants and generated module text.

For a second check, we rebuilt the three unmodified verifier Dockerfiles
for ARM64 and replayed the saved application files in fresh containers
without network access. The copied files were checked byte for byte before
running each verifier. All 12 task scores and check counts matched the pinned
AMD64 images. The intermittent WAL check failed on repeats 2, 3 and 2
respectively. These results do not isolate the cause. No model was called
during replay.

## Approval settings matter

Harbor runs Claude Code and Codex with approval prompts bypassed. The
first Wingman run accepted ACP permission requests but still reviewed
actions before requesting permission. All three original results appear
in the last row. For the matched comparison the [local runner](runner/main.go)
enabled Wingman's existing unattended mode on a fresh disposable session.
The product default is unchanged.

The reviewed run included five low-effort helper requests on the same
Sonnet model, using 82,965 input tokens with no cache reads. This accounted
for 51.4% of uncached input in that run. An approval review is useful in a
user workspace. These disposable runs show its cost. The generated solutions
also varied, so the difference between rows cannot be attributed solely to
the approval setting.

## Scope and accounting

- Terminal-Bench 4.0.0, Harbor 0.25.0, Docker Desktop on Apple Silicon.
  We selected three CPU tasks before scoring. Each had one attempt per
  client and setting with 300 seconds of agent execution. The shared
  [instructions](instructions.md) and task checksums were identical. The
  sample is too small for a general ranking or leaderboard score.
- All clients used `claude-sonnet-5-6` through the same local gateway.
  Each primary request used medium effort. The Wingman Linux binary's
  SHA-256 prefix was `52041df599c1`. Task images were built from the dataset
  Dockerfiles for the host architecture. The primary scores use the
  dataset's pinned verifier images.
- A local usage recorder counted 67 completed requests over the four rows.
  Claude Code used Anthropic Messages. Its input total includes new tokens,
  cache creation and cache reads. Responses input already includes both
  cache categories. Wingman ACP v2 separates cache reads, cache writes and
  reasoning. We recombined those fields and checked the per-run numbers
  against the gateway. The runner now writes inclusive totals to Harbor.
- An emulated installer failure and Harbor's incompatible ACP v1 client
  prevented initial setups from reaching inference. We replaced only
  those setups. Every model attempt is retained, including zero rewards.
  See the [six-model coding comparison](../acpflow/tool-results.md) for
  the separate experiments with direct tools, hosted search and editing.
