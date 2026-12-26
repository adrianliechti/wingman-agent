# Coding accuracy and runtime

26 December 2026 · [Coding runs](runtime-results.csv) · [Edit timings](edit-timings.csv) · [Tool selection](tool-results.md)

**Keep the lean instructions and the same 17 tools on all models.** The
longer instructions added 524 bytes, increased total input by 11.3% and
solved no extra tasks. The runtime changes fixed specific edit and recovery
bugs. The live runs do not establish an overall speedup.

The baseline here is the 17-tool snapshot `60f2377c`. The [earlier comparison
against main](tool-results.md) used `eecd7705` and 27 matched cases. The
38.8% reduction in input relative to main belongs to that earlier change.

## Coding tasks

| Build | Passed | Median | Sum of prompt times | Requests | Input | Uncached | Output |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Baseline | 18/18 | 18.95 s | 382.72 s | 100 | 737,283 | 165,385 | 32,307 |
| Longer instructions | 18/18 | 20.21 s | 368.93 s | 108 | 820,497 | 181,299 | 33,925 |
| Final | 18/18 | 20.75 s | 426.96 s | 109 | 795,006 | 188,516 | 34,424 |

| Median of six tasks | Baseline | Longer instructions | Final |
| --- | ---: | ---: | ---: |
| Inkling Small | 15.78 s | 22.44 s | 13.20 s |
| Sonnet 5.6 | 23.88 s | 17.85 s | 23.32 s |
| Sol | 18.95 s | 17.27 s | 20.98 s |

One run per model and task gives little precision. The longest final run
was Inkling on `refactor_move` at 71.73 s. Its ten lead requests took
68.13 s. Across all final runs, lead requests were in flight for 315.09 of
426.96 s (73.8%). This includes generation, network time and any tool
work overlapping a response. The time between requests also varies. In
`question_only` and `problem_report`, running the fixture's tests before
a fix can take 16 s because the broken retry loop sleeps after every attempt.

The gateway restarted during Sol's `soft_request`. The agent recovered
from two HTTP 502 responses and passed in 30.89 s. The table retains that
attempt. A separate repeat took 19.99 s with five successful requests.
Substituting that repeat would give a 20.30 s median and 416.06 s total.

### How to read the comparison

- **Baseline** is agent commit `60f2377c`. **Longer** added guidance on
  avoiding unnecessary slow tests and writing independent checks, plus
  the scheduling and retry changes. The two builds alternated order
  within each model and task pair. This compares builds, so the prompt's
  effect cannot be isolated from the runtime changes.
- **Final** restored the baseline instructions and added the edit fixes.
  This batch ran separately after the gateway fix. The last case crossed
  the gateway restart. The [replay](#gateway-replay) covers both versions.
- The [ACP runner](README.md) used fresh workspaces for `question_only`,
  `problem_report`, `refactor_move`, `migrate_all`, `soft_request` and
  `project_rules`. Each lead request used medium effort. Input and request
  totals include auxiliary calls, including Inkling's low-effort calls.
  Uncached input subtracts cache reads. Prompt time excludes session setup
  and the external grader. The lead HTTP intervals were disjoint within
  each run. Tool errors count individual failed calls even when the agent
  recovered. The final run had one rejected attempt to create a file that
  already contained text. No file was overwritten.

## Gateway replay

The [original pilot](input-results.md#failures-and-interpretation) hit HTTP 400
when Codex changed from Plan to Build on Sonnet. The gateway forwarded a
developer update before the environment and user messages. Moving the
update after both messages made the request valid.

| Codex on Sonnet 5.6, medium | Plan and implementation | HTTP 200 | Prompt time |
| --- | --- | ---: | ---: |
| Isolated gateway with initial fix | Passed | 7/7 | 33.97 s |
| Local gateway after first restart | Passed | 5/5 | 26.47 s |
| Local gateway with revised ordering | Passed | 5/5 | 25.20 s |

The revised Anthropic adapter preserves separate updates in order. Text
and any associated effort change follow the user messages. A standalone
effort change can stay in place. Turn-scoped reminders keep their expiry.
The live tests covered both text alone and text followed by effort.
Additional checks confirmed that Sonnet applied two separate instructions,
retained both on replay and respected both across an effort update.
Tool calls replayed successfully with and without streaming. A temporary
instruction expired on the next user message. The gateway changes were
tested in the separate Wingman repository.
The CSV excludes setup attempts that made zero model requests.

The [gateway timings](gateway-ordering.csv) compare the original Wingman
gateway at `732f3016`, the initial fix and the revision. The revision
added about 0.02–0.03 ms to the local median relative to the original.
The main benefit is accepting the turn and preserving each update.

| Request size | Original | Initial fix | Revised ordering |
| --- | ---: | ---: | ---: |
| 17,680 bytes | 0.807 ms | 0.834 ms | 0.822 ms |
| 137,680 bytes | 1.320 ms | 1.400 ms | 1.347 ms |

These are loopback round trips to a stub Anthropic provider. Six rounds
cycled through all build orders. The 2,520 requests included 17 tool
schemas, two developer updates and equal numbers of text and tool
responses. Each request checked the upstream roles and both instruction
blocks. The stub accepted all orderings to isolate local processing time.
Only the live replays above test actual provider acceptance.

## Terminal-Bench

The same [three pinned tasks](../tbench/results-local.md) ran once per build
on Sonnet 5.6, medium effort. The comparison clients and baseline come
from the original sample. [Per-task data](../tbench/results-runtime.csv)
includes the two experimental prompts and the final build.

| Build | Tasks | Checks | Input | Requests | Agent time |
| --- | ---: | ---: | ---: | ---: | ---: |
| Wingman baseline | 0/3 | 133/140 | 294,880 | 17 | 281.47 s |
| Wingman with longer instructions | 0/3 | 134/140 | 325,609 | 17 | 270.06 s |
| Wingman final | 0/3 | 132/140 | 307,357 | 15 | 252.42 s |
| Claude Code 2.1.358 | 0/3 | 134/140 | 344,181 | 14 | 242.02 s |
| Codex 0.180.0 | 1/3 | 135/140 | 349,997 | 16 | 250.14 s |

The final build passed 4/7 session-window checks, 96/97 WAL checks and
32/36 source-map checks. It missed session cleanup and idle-source
handling, a WAL worker case and four source-map variants. Each task
requires every check. The shorter total agent time on this sample came
with fewer checks passed. Three attempts per build across three different
tasks give little evidence about typical performance.

An earlier verification prompt also scored 0/3. The host slept during
that run, so the CSV leaves its times blank and counts three interrupted
requests separately within usage totals. For the longer and final builds,
gateway usage, ACP and Harbor matched on every task.

## Local runtime checks

The edit matcher now uses the same rule to find and replace text. For
example, when a straight quote matches a curly quote, `replace_all` can no
longer silently include a line with a different dash or remove trailing
spaces. Byte offsets are recorded only where normalization shortens text.
Ambiguity errors include the first two line numbers.

| Edit on a 432 KiB file | Baseline | Final | Baseline allocation | Final allocation |
| --- | ---: | ---: | ---: | ---: |
| Exact match | 0.248 ms | 0.140 ms | 440 KiB | 440 KiB |
| Smart quotes | 7.708 ms | 0.745 ms | 28.20 MiB | 0.86 MiB |
| Dash variant | 14.980 ms | 0.491 ms | 72.40 MiB | 0.86 MiB |
| Ambiguous | 198.69 µs | 0.22 µs | 216 B | 240 B |
| Missing text | 25.435 ms | 3.600 ms | 52.72 MiB | 2.34 MiB |

Each cell is the median of six Go benchmark samples on an Apple M4 with
Go 1.27.5 and `GOMAXPROCS=2`. The two binaries used the same fixture and
alternated order. The ambiguous case has thousands of matches near one
another, so stopping after establishing ambiguity helps unusually much.
The benchmark measures in-memory edits, excluding disk I/O and model time.

The scheduler test uses a simulated clock. Three independent reads take
5 s, 1 s and 4 s. With two slots the following write started at 9 s before
the fix and 5 s after it. Results still arrive in call order. A scripted
ACP stream also verifies that a dropped connection during an invisible
tool preview can be retried without repeating an already completed call.
Visible text or reasoning still prevents a transparent retry.

Run the local checks from the repository root.

```sh
GOMAXPROCS=2 go test -buildvcs=false -run '^$' -bench '^BenchmarkEditMatch$' \
  -benchmem -benchtime=175ms -count=6 ./pkg/harness/tool/fs
go test -buildvcs=false -race ./pkg/harness ./pkg/harness/tool/fs ./pkg/acp/server
```
