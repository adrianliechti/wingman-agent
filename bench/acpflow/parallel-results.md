# When to use parallel workers

26 December 2026 · macOS on Apple Silicon · [24 individual runs](parallel-results.csv)

For this pair of small Go fixes, **use one agent for speed**. Both clients
finished faster alone. When the work needs two agents, Wingman completed
both parallel scenarios faster and used less uncached input. The main benefit
of worktrees is that each worker can edit and test a different version of the
same file while the user keeps working in the original checkout.

## Results

Every row passed 3 of 3 trials. Times are median prompt seconds with the
observed range. Requests and tokens are per-run medians across the lead and
all workers. Input includes cache reads.

| Layout | Agent | Seconds (range) | Requests | Input | Uncached input | Output |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Separate packages, solo | Wingman | 13.71 (13.52–15.36) | 6 | 54,009 | 9,990 | 731 |
| Separate packages, solo | Codex | 12.36 (12.32–24.40) | 5 | 56,392 | 12,499 | 768 |
| Shared checkout, two workers | Wingman | 18.90 (18.72–20.05) | 20 | 132,161 | 21,838 | 1,531 |
| Shared checkout, two workers | Codex | 26.12 (26.06–33.26) | 18 | 216,481 | 38,404 | 2,437 |
| Same file, solo | Wingman | 13.24 (11.73–13.53) | 7 | 61,955 | 9,617 | 694 |
| Same file, solo | Codex | 12.08 (11.37–12.47) | 5 | 55,889 | 12,258 | 765 |
| Separate worktrees, two workers | Wingman | 23.78 (19.75–25.73) | 22 | 178,413 | 24,149 | 1,983 |
| Separate worktrees, two workers | Codex | 39.58 (37.48–52.09) | 28 | 363,054 | 42,193 | 3,991 |

- **Shared checkout.** Wingman's median was 28% shorter with 43% less
  uncached input, despite two more model requests at the median.
- **Separate worktrees.** Wingman's median was 40% shorter with 43% less
  uncached input and 50% fewer output tokens. Wingman used its built-in
  isolation, previewed each patch and applied both in every run. Codex used
  its shell tool. All three first attempts to create linked worktrees failed
  at the sandbox boundary, and all three retries succeeded. The timing
  includes those retries.
- **Delegation overhead.** Compared with Wingman's own solo controls, sharing
  took 1.38× the time and 2.19× the uncached input. Isolating took 1.80× the
  time and 2.51× the uncached input. Longer tasks could change that balance.
  This experiment does not establish the break-even point or dollar cost.

## What was compared

The Wingman CLI was built locally on the worktree branch with go-git
`v6.0.0-beta.2`. The other client was installed `codex-cli 0.180.0` via
Wingman's ACP gateway backend. The source comparison with the separate
Codex checkout was independent. These timings include the clients' own
prompts, tools, model calls, command approvals and coordination.

Both clients used the same local Wingman gateway. All 343 recorded inference
requests specified `gpt-6.2-sol` and `medium` effort and returned HTTP 200
with usage. The recorder sees the client side of the gateway. Wingman's
provider adapters translate client-executed specialized tools into functions,
including on the OpenAI path. These data measure that shared deployment.
They cannot establish the provider's final wire schema, the underlying model
revision, or performance against a direct provider connection.

Each run started with a fresh repository and isolated Wingman or Codex
session data. Three rounds rotated scenario order and alternated which
client went first. Trials ran sequentially. Every parallel trial showed
two tool-using worker conversations with overlapping model requests.
Solo trials showed none. Overlap measures inference in flight and does
not imply simultaneous CPU use.

The [fixture and independent verifier](scenarios_parallel.go) check both
repairs, 968 shipping/discount combinations, unchanged tests, original
branch history, the unstaged base rate, distinct staged and working notes,
and an untracked draft. Prompt time excludes client initialization, session
creation and the external verifier. Agent-run tests are included. Each
column is summarized separately, so subtracting two median columns can
differ from the median difference. With three trials per cell, varying
cache hits, and one fixture, treat the observed gaps as local results.

## Local worktree overhead

A separate test on the same Apple M4 used a disposable copy of Wingman at
`97483cbb` with 1,794 tracked files, an unstaged README edit and an untracked
draft. The isolated worker added one line to the README. Each measurement
includes the three operations below and excludes model calls, builds and tests.

| Implementation | Create | Collect | Apply | Total (range) |
| --- | ---: | ---: | ---: | ---: |
| Earlier branch with Git 2.54.0 | 300 ms | 379 ms | 177 ms | 0.86 s (0.63–0.96) |
| Embedded go-git v6 beta 2, empty `PATH` | 921 ms | 173 ms | 4.5 ms | 1.12 s (1.07–1.94) |

The embedded implementation made checkout creation slower. Applying a
patch now reads only the affected destination files. The table shows
independent medians over 11 iterations after one warm-up. These were
separate runs at different times with other code changes between them.
The difference cannot be attributed to the Git library alone.

To measure the current implementation without calling a model, run the
[Go benchmark](../../pkg/worktree/benchmark_test.go) from a local checkout.
It clones the current commit into a temporary directory and checks the
result on every iteration. Go reports per-operation means for each run.

```sh
go test -run '^$' -bench '^BenchmarkAgentWorktree$' -benchtime=1x -count=5 ./pkg/worktree
```

## Reproduce the order

Run this Bash snippet from the repository root with the gateway and installed
Codex CLI available. The 24 trials make real inference requests. Keep the raw
result directory private. The linked CSV contains only aggregate counters
and timings for each trial.

```bash
out=$(mktemp -d)
mkdir "$out/runs"
go build -buildvcs=false -o "$out/wingman" ./cmd/wingman
go build -buildvcs=false -o "$out/acpflow" ./bench/acpflow
cases=(parallel_worktrees parallel_packages solo_packages solo_rules)
for round in 1 2 3; do
  for offset in 0 1 2 3; do
    i=$(( (round - 1 + offset) % 4 ))
    task=${cases[$i]}
    agents=(wingman codex)
    if (( (i + round) % 2 == 0 )); then agents=(codex wingman); fi
    for agent in "${agents[@]}"; do
      TMPDIR="$out" "$out/acpflow" -binary "$out/wingman" \
        -gateway http://127.0.0.1:4242 -agent "$agent" -scenario "$task" \
        -model gpt-6.2-sol -effort medium -timeout 4m -report none \
        -output "$out/runs/$agent-$task-$round.json" > "$out/$agent-$task-$round.log"
    done
  done
done
"$out/acpflow" -summary "$out/runs"
```
