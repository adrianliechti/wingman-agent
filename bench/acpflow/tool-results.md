# Which tools to send with a coding request

26 December 2026 · [Case data](tool-results.csv) · [Input probes](tool-probes.csv) · [Discovery checks](tool-discovery.csv) · [Terminal-Bench sample](../tbench/results-local.md)

The [runtime follow-up](runtime-results.md) measures edit speed and tests the
same tool catalog with two versions of the instructions.

**Keep the same 17 built-in tools and one batch editor for every model.**
Use the model list to select the prompt. This gives a small model the same
editing and delegation capabilities as a frontier model. A model can ask
for help, consult chat history or use a connected server immediately.
No model-specific tool switches are needed.

The final build passed **36/36 coding cases** across six models and
**18/18 feature checks**. On 27 matched coding cases, Wingman, main and Codex all
passed. Wingman used 38.8% less input than main and 53.8% less than Codex.
Its median completion time was slower. The harder [Terminal-Bench
sample](../tbench/results-local.md) exposed remaining correctness issues.

| Group | Available tools in a Git workspace |
| --- | --- |
| Files and commands | `read`, `glob`, `grep`, `edit`, `delete`, `exec`, `exec_session` |
| Delegation | `agent`, `agent_wait`, `agent_output`, `agent_send`, `agent_stop`, `agent_apply` |
| Chat history | `chat_list`, `chat_read` |
| Interaction | `elicit`, `schedule` |

The seven-tool experiment included only the first row. The 12-tool experiment
added `elicit`, `code`, `fetch`, `search_web` and `lsp` to those seven. The
[earlier 21-tool pilot](input-results.md) had every row plus the last four of
those tools. The current agent has no built-in web search, URL fetch or LSP
call. Editor integration and automatic diagnostics after edits remain.
The Python code tool and its runtime live on the separate local branch
`feature/code-mode`.

Tool availability still follows permissions, mode, platform and host.
For example, applying a worker's branch requires a Git workspace.
MCP tools and a shared browser tab can add functions. The normal agent
exposes those tools directly. Read-only workers do not receive write-related
shell arguments. When the shell is unavailable, edit checks and scheduled
scripts that would require it are omitted.

## What the model receives

These measurements vary the tools and instructions in a fresh gateway request
with one fixed message. The table subtracts the cost of the message alone.
It excludes the task, workspace context, conversation history and tool output.
Compare columns within a row because tokenizers differ. A dash means unmeasured.

| Model | Effort | Main | Pilot | Direct | Search | Codex | Search vs direct |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Inkling Small | medium | 10,785 | 7,045 | 5,886 | 4,247 | 10,885 | −27.8% |
| Inkling Mini | high | — | — | 5,886 | 4,247 | — | −27.8% |
| Qwen4 35B A3B | high | — | — | 4,851 | 3,574 | — | −26.3% |
| GPT Terra | medium | — | — | 4,586 | 3,880 | — | −15.4% |
| GPT Sol | medium | 6,816 | 3,870 | 3,216 | 2,510 | 9,553 | −22.0% |
| Claude Sonnet | medium | 14,623 | 8,331 | 6,962 | 5,215 | 14,207 | −25.1% |

The serialized declarations shrank from 27,569 bytes on main to 16,447
in the 21-tool pilot and 13,347 with 17 tools. With the neutral message
removed, tools and instructions together cost 45.4% less on Inkling Small,
52.8% less on Sol and 52.4% less on Sonnet compared with main.

The search experiment sent the seven file and command tools plus `elicit`
directly. It marked the other nine tools and connected MCP functions for
deferred loading using the gateway's hosted `tool_search`. Once the model used
one member, later turns exposed that group while the call remained in history.
The partial variant also exposed `agent` and `chat_list` immediately. Both kept
the execution catalog and permission checks intact.

With a small catalog the shorter initial request can save work in tasks
that never use search. Tool search itself has a cost. The gateway can run
several inference steps inside one Responses request, so that request's
usage can already exceed the entire direct first call. Both experiments still
sent the schemas to the gateway. The client payload in bytes cannot predict
the provider's input count.

## Correctness, time and repeated input

The final build ran nine tasks per primary model. The same tasks from
the earlier runs supply the main and Codex baselines. The tasks cover three
code changes, three delegation workflows and three ways of asking for help.
The numbers below include workers, approval and completion checks, retries
and cache reads. Uncached input subtracts reads only. First action and elapsed
time are medians. All other numeric columns are totals.

| Model | Client | Pass | Input | Uncached | Output | Calls | Tool errors | First action | Elapsed |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Inkling Small | Main | 9/9 | 1,010,845 | 202,133 | 23,259 | 104 | 0 | 0.84 s | 11.60 s |
| Inkling Small | Direct | 9/9 | 687,073 | 164,705 | 25,635 | 107 | 1 | 1.06 s | 19.18 s |
| Inkling Small | Codex | 9/9 | 1,196,845 | 180,901 | 23,661 | 99 | 0 | 0.97 s | 11.40 s |
| GPT Sol | Main | 9/9 | 642,305 | 128,768 | 11,825 | 80 | 0 | 0.70 s | 19.91 s |
| GPT Sol | Direct | 9/9 | 354,307 | 85,967 | 12,729 | 74 | 0 | 0.63 s | 20.11 s |
| GPT Sol | Codex | 9/9 | 1,166,330 | 192,868 | 15,533 | 96 | 0 | 0.62 s | 16.27 s |
| Claude Sonnet | Main | 9/9 | 904,523 | 247,265 | 20,949 | 60 | 3 | 0.67 s | 19.99 s |
| Claude Sonnet | Direct | 9/9 | 523,762 | 160,643 | 21,689 | 60 | 0 | 1.66 s | 23.78 s |
| Claude Sonnet | Codex | 9/9 | 1,026,356 | 254,724 | 20,836 | 65 | 0 | 1.40 s | 18.28 s |

Over all 27 cases, total input fell from 2,557,673 on main to 1,565,142
on the current build. Codex used 3,389,531. Uncached input fell 28.9%
relative to main and 34.6% relative to Codex. Median elapsed times were
17.78 seconds on main, 20.30 on the current build and 16.44 on Codex.
Each of the three primary models launched three concurrent workers,
used two parallel worktrees and completed the context-fork check.

“Calls” counts model requests. “Tool errors” counts client-visible tool failures,
including those resolved before the end of the task. The primary rows come
from `project_rules`, `refactor_move`, `migrate_all`, `agent_fanout`,
`parallel_worktrees`, `fork_context`, `question_only`, `soft_request` and
`problem_report`. The full [21-tool comparison](input-results.md) also
includes a failed Codex/Sonnet mode transition outside this nine-task set.

The intent cases test whether the agent explains a question without editing,
acts on a tentative change request, and investigates a problem report.
All nine direct runs passed without tool errors. Inkling Small used 144,194
input tokens, Sol used 80,720 and Sonnet used 117,875.

### Direct tools or hosted search

All six models ran the same project-rules edit, refactor and three-worker
delegation task once per configuration. Each pair passed all three checks.
Here are totals and median time to a first visible action per model.

| Model | Direct input | Search input | Direct uncached | Search uncached | Direct action | Search action |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Inkling Small | 250,973 | 238,287 | 57,053 | 64,071 | 1.06 s | 0.85 s |
| Inkling Mini | 240,131 | 249,532 | 56,835 | 71,868 | 0.83 s | 0.79 s |
| Qwen4 35B A3B | 152,741 | 168,667 | 51,685 | 72,667 | 0.87 s | 0.86 s |
| GPT Terra | 147,907 | 140,596 | 33,620 | 44,973 | 1.40 s | 1.37 s |
| GPT Sol | 109,745 | 100,056 | 28,472 | 33,689 | 0.62 s | 0.54 s |
| Claude Sonnet | 189,165 | 172,163 | 50,814 | 62,648 | 1.66 s | 1.19 s |

Breaking out the two kinds of work explains why the totals differ.

| Tasks | Delivery | Pass | Input | Uncached | Output | Calls | Tool errors | First action | Elapsed |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Edits | Direct | 12/12 | 528,686 | 120,930 | 21,365 | 75 | 2 | 1.01 s | 14.61 s |
| Edits | Search | 12/12 | 436,569 | 101,259 | 22,487 | 75 | 1 | 0.82 s | 13.33 s |
| Delegation | Direct | 6/6 | 561,976 | 157,549 | 26,923 | 128 | 2 | 0.85 s | 20.12 s |
| Delegation | Search | 6/6 | 632,732 | 248,657 | 32,291 | 133 | 3 | 1.42 s | 22.95 s |
| Delegation | Partial | 6/6 | 656,474 | 193,935 | 30,875 | 148 | 15 | 1.19 s | 25.42 s |

- Search saved 17.4% of total input on the 12 edits. On delegation it used
  12.6% more total input and 57.8% more uncached input. Both launched three
  workers per model. All eight hosted lookups returned candidates.
- Across all 18 runs, search used 2.0% less total input but 25.7% more
  uncached input. Uncached input was lower with direct tools on every model
  across its three cases. Search had a slightly faster median first action
  (0.85 vs 0.92 seconds). The partial variant incurred 15 tool errors during
  delegation, versus two with direct tools and three with search.
- The median time to the first provider chunk was 0.69 seconds with direct
  tools and 0.61 with search. These are gateway measurements that include
  scheduling, network and generation. They cannot establish a local prefill
  speedup. Cache reuse, number of turns and output length can outweigh a
  smaller initial prompt during a longer coding session.

### Why caching changes the decision

Keep the built-in declarations stable. Tool search saves input before a
lookup. The experiment then changes the functions visible to the model,
which can prevent reuse of the prompt prefix. The gateway can also make
another inference to use a tool it just found.

| Matched work | Direct cache share | Search cache share | Direct uncached | Search uncached |
| --- | ---: | ---: | ---: | ---: |
| 12 ordinary edits | 77.1% | 76.8% | 120,930 | 101,259 |
| 6 delegations | 72.0% | 60.7% | 157,549 | 248,657 |
| All 18 | 74.5% | 67.3% | 278,479 | 349,916 |

The [request after the first delegation](tool-cache.csv) makes the difference
visible. In every pair of consecutive lead requests, the instructions and
prompt cache key stayed the same. With direct tools the declarations also
stayed the same. With hosted search the agent exposed the six delegation
tools together, reducing the deferred count from nine to three.

| Delivery | Models reporting cache reads | Cached input | Input | Cache share |
| --- | ---: | ---: | ---: | ---: |
| Direct | 6/6 | 37,914 | 44,273 | 85.6% |
| Search | 0/6 | 0 | 46,184 | 0.0% |
| Partial search | 1/6 | 1,024 | 46,293 | 2.2% |

These observations apply to this gateway and this implementation. They do
not prove that every form of search breaks caching. For long sessions, keep
frequently used tools stable. If MCP catalogs grow large, test search on
those functions separately and measure the first call after loading a tool.

## Can the agent still find the tools?

All six models found a different chat in the same project and read a
hidden handoff label, checked that no schedules existed, and
selected the correct tool from 12 similarly named MCP functions. The checks
required both the successful call and the correct answer. Each ran once per
model and delivery method. These are lead session usage totals and median
elapsed times, separate from the gateway-wide counts above.

| Check | Direct pass | Search pass | Direct input | Search input | Direct time | Search time |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Chat history | 6/6 | 6/6 | 120,298 | 143,914 | 3.68 s | 4.23 s |
| List schedules | 6/6 | 6/6 | 81,668 | 120,010 | 1.97 s | 2.57 s |
| Warehouse MCP | 6/6 | 6/6 | 88,281 | 101,159 | 2.06 s | 2.86 s |
| All three | 18/18 | 18/18 | 290,247 | 365,083 | 2.20 s | 3.15 s |

The slowest hosted schedule lookup took 27.88 seconds on Qwen. Even with
that outlier, the direct median was faster in all three groups. Twelve MCP
tools are a small catalog. This does not settle how to serve hundreds of
functions from multiple servers.

## Edit alternatives

The edit experiments kept the other tools from the 21-tool pilot constant.
The primary tasks required following project rules, moving and refactoring
a file, and migrating all callers. Each build ran once per task on Inkling
Small, Sol and Sonnet. The follow-up checked invoice logic, a multi-part
change and a concurrency bug on the same three models.

| Build | Pass | Input | Uncached | Calls | Tool errors | Follow-up pass | Follow-up input |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Batch editor, 21-tool pilot | 9/9 | 480,547 | 101,064 | 56 | 0 | 9/9 | 515,820 |
| Short edit keys | 9/9 | 397,555 | 97,669 | 48 | 1 | 9/9 | 599,769 |
| Required check | 9/9 | 424,637 | 96,581 | 51 | 0 | — | — |
| Per-file edit and write | 9/9 | 511,776 | 106,165 | 60 | 1 | — | — |
| Text patch | 9/9 | 436,213 | 98,258 | 53 | 1 | — | — |
| Seven tools | 9/9 | 329,930 | 74,953 | 57 | 1 | 9/9 | 400,851 |
| Twelve tools | 9/9 | 329,497 | 75,489 | 48 | 0 | — | — |
| Current 17 tools | 9/9 | 415,307 | 100,417 | 54 | 1 | — | — |
| Pi CLI | 9/9 | 166,944 | 41,153 | 56 | 0 | — | — |

Short keys such as `path`, `old` and `new` saved 17.3% input in the first
nine cases and used 16.3% more in the follow-up. Both variants passed.
A required check adds overhead when a change needs no command. Per-file
writes split a multi-file transaction. The patch variant added a text
format to learn.
This sample does not justify model-specific editors. Keep explicit field
names, exact replacements, moves and an optional validation command in
one call. The earlier [client comparison](input-results.md#lessons-from-the-other-clients)
covers the relevant Pi, VS Code and Codex design choices.

The smaller catalogs and Pi change more than the editor. Pi used four
built-in tools and a different prompt, and relied on the shell for all
changes in five of its nine trials. Its smaller input is useful context.
The seven- and twelve-tool experiments both remove delegation and history,
making those workflows unavailable. None is a drop-in substitute.

### Reading the data

The six model IDs and effort levels are in the CSV files. Each row represents
one execution. Small differences may reflect gateway load, varying reasoning
or prompt cache state. The four direct tool errors were a missing path, an
ambiguous replacement and two rejected commands from read-only workers.
The models recovered in all four cases. Cross-model sums describe this
workload only. No latency or quality ranking follows from a single attempt.

The case CSV adds the follow-up runs to the [pilot data](input-results.csv)
without duplicating the earlier baselines. `direct`, `search` and `partial`
are the three delivery variants. `short`, `confirm`, `split` and `patch` are
the four editor experiments in table order. `local`, `solo` and `pi` are the
seven-tool, twelve-tool and Pi runs. First action is the first visible ACP
message or tool start. First chunk comes from the earliest matching lead
inference span. Pi supplied neither event. A blank timing means unavailable.
The hosted signal counts searches visible in the Responses stream. The same
gateway request can include both discovery and the follow-up inference.
Raw task text, tool arguments, files and credentials are excluded.

## Reproduce the checks

See the [ACP runner](README.md) for setup. Build from the repository root and
set the gateway to a local instance that serves all six model IDs. The
following commands use real inference. Keep the output private.

```bash
umask 077
out=$(mktemp -d)
export GOWORK=off GOFLAGS=-buildvcs=false
go build -o "$out/wingman" ./cmd/wingman
go build -o "$out/acpflow" ./bench/acpflow
export WINGMAN_URL=http://127.0.0.1:4242
for m in inkling-2-small inkling-2-mini qwen4-35b-a3b gpt-6.1-terra gpt-6.2-sol claude-sonnet-5-6; do
  cases=project_rules,refactor_move,agent_fanout
  case "$m" in
    inkling-2-small|gpt-6.2-sol|claude-sonnet-5-6)
      cases="$cases,migrate_all,parallel_worktrees,fork_context,question_only,soft_request,problem_report" ;;
  esac
  effort=medium
  case "$m" in inkling-2-mini|qwen4-35b-a3b) effort=high ;; esac
  "$out/acpflow" -binary "$out/wingman" -agent wingman -model "$m" \
    -gateway "$WINGMAN_URL" -effort "$effort" -scenario "$cases" \
    -timeout 4m -report none -output "$out/$m"
done
export WINGMAN_LIVE_TOOL_MODELS=inkling-2-small@medium,inkling-2-mini@high,qwen4-35b-a3b@high,gpt-6.1-terra@medium,gpt-6.2-sol@medium,claude-sonnet-5-6@medium
go test -count=1 -run '^TestLiveToolDiscovery$' -v ./pkg/code/agent
```

The live discovery test uses temporary workspaces, generated answer keys
and an in-memory MCP server. It lists schedules in Plan mode, which prevents
mutations. The search implementation is isolated on `feature/tool-search`.
Its gateway needs to implement hosted function search.

For the input probes, send a normal Responses request containing just
“Reply with just OK. Do not call tools.” Repeat with the first lead tool
array and then with the same array plus the instructions. Use the model
and effort from the table, disable streaming and storage, and cap output
at 256 tokens. Subtract the neutral request from the last reading.
