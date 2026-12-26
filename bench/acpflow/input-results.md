# Shorter prompts and descriptions with 21 tools

26 December 2026 · macOS on Apple Silicon · [Individual runs](input-results.csv)

This first experiment held the lead tool set constant. The
[follow-up](tool-results.md) covers the current 17 tools, editing alternatives,
tool search and six models. The 87-case results below apply to the 21-tool
pilot only.

Shorter instructions, tool definitions and role-specific parameters passed
87 of 87 Wingman cases. On the 26 shared
tasks that all nine combinations passed, it used 28.3% less total input than main
and 36.6% less than Codex, summed over the three models. After subtracting cache
reads, the reductions were 28.2% and 28.9%. Token counts across providers use
different tokenizers, so use the same-model rows below for decisions.

With the compact client on these 26 tasks, Sol used the least input, both total
and uncached. Sonnet made the fewest model requests. Inkling Small had the
shortest median prompt time at 12.29 seconds. Compact had the smallest first
request in 78 of 78 matched comparisons. Choose Sol for a small starting context
or Sonnet to reduce the number of calls. This sample does not establish a quality
ranking.

## Same work, same model

The comparison uses one run per task at medium effort. “Main” is Wingman at
`eecd7705`. “Compact” is the 21-tool pilot. “Codex” is the installed CLI `0.180.0`,
through the same Wingman gateway. On the 27 shared tasks, main passed 81/81,
compact 81/81 and Codex 80/81. The first table includes failures. First input and
prompt seconds are medians. The other usage columns are totals. Total input
includes cache reads.

| Model | Build | Passed | First | Requests | Total input | Uncached | Output | Tool errors | Seconds |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Sol | Main | 27/27 | 7,864 | 201 | 1,747,085 | 341,181 | 37,819 | 0 | 16.31 |
| Sol | Compact | 27/27 | 4,820 | 196 | 1,239,947 | 260,578 | 42,350 | 1 | 19.21 |
| Sol | Codex | 27/27 | 9,986 | 222 | 2,714,266 | 458,066 | 43,312 | 0 | 18.48 |
| Sonnet | Main | 27/27 | 16,309 | 135 | 2,218,463 | 628,986 | 57,004 | 3 | 14.20 |
| Sonnet | Compact | 27/27 | 9,847 | 137 | 1,502,821 | 437,117 | 60,101 | 0 | 19.76 |
| Sonnet | Codex | 26/27 | 14,852 | 145 | 2,324,506 | 608,282 | 53,288 | 0 | 15.64 |
| Inkling Small | Main | 27/27 | 12,038 | 267 | 2,879,120 | 512,374 | 62,938 | 6 | 12.43 |
| Inkling Small | Compact | 27/27 | 8,171 | 278 | 2,158,335 | 371,175 | 61,465 | 3 | 12.74 |
| Inkling Small | Codex | 27/27 | 11,455 | 215 | 2,659,265 | 426,929 | 51,600 | 0 | 9.34 |

### Tasks passed by all nine combinations

Excluding `plan_then_build` leaves 26 tasks per build and model. This removes
failed attempts from every side. The first three numbers in each row are total
input tokens. “Below main” counts tasks where compact consumed less input than
main.

| Model | Main | Compact | Codex | vs main | vs Codex | Uncached vs main | Uncached vs Codex | Below main |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Sol | 1,656,765 | 1,170,740 | 2,560,308 | −29.3% | −54.3% | −24.5% | −43.8% | 24/26 |
| Sonnet | 2,122,725 | 1,441,069 | 2,279,045 | −32.1% | −36.8% | −30.5% | −28.9% | 24/26 |
| Inkling Small | 2,768,289 | 2,085,692 | 2,569,087 | −24.7% | −18.8% | −27.8% | −12.8% | 21/26 |

Across those tasks, compact made 588 requests and produced 153,750 tokens,
compared with 579 requests and 145,452 tokens on main and 560 requests and
139,652 tokens on Codex. A smaller request does not guarantee fewer calls, faster
results or a lower bill. The runs shared a machine with other work, cache state
varied and no provider price assumptions were made.

### Full Wingman suite

These totals add `mode_switch` and `unattended`. They require session controls
specific to Wingman. Each pair reads main → compact. Each model ran 29 tasks,
including two mode cases.

| Model | Passed (29) | Modes (2) | Requests | Input | Change | Uncached | Change |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Sol | 29 → 29 | 2 → 2 | 212 → 209 | 1,849,206 → 1,326,022 | −28.3% | 362,004 → 277,657 | −23.3% |
| Sonnet | 29 → 29 | 2 → 2 | 145 → 147 | 2,405,027 → 1,627,288 | −32.3% | 670,840 → 466,811 | −30.4% |
| Inkling Small | 29 → 29 | 2 → 2 | 285 → 298 | 3,067,350 → 2,316,227 | −24.5% | 544,316 → 396,715 | −27.1% |

## Where the input went

These are gateway input tokens attributable to the tools and instructions on
their own. They exclude the task, repository context, tool results and
conversation history. They include provider-specific formatting. Each comparison
holds the model and the short user message fixed.

| Model | Main | Compact | Codex | vs main | vs Codex |
| --- | ---: | ---: | ---: | ---: | ---: |
| Sol | 6,816 | 3,870 | 9,553 | −43.2% | −59.5% |
| Sonnet | 14,623 | 8,331 | 14,207 | −43.0% | −41.4% |
| Inkling Small | 10,785 | 7,045 | 10,885 | −34.7% | −35.3% |

The default macOS lead schema without descriptions is identical across the two Wingman builds. Arrows show
main → compact. Codex uses a different set of tools, so only the combined
cost of its tools and the extra cost of its instructions are comparable.

| Model | Schema | Parameter text | Tool text | Instructions | Codex tools | Codex instructions |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Sol | 1,087 | 1,495 → 683 | 2,416 → 1,050 | 1,818 → 1,050 | 3,392 | 6,161 |
| Sonnet | 3,563 | 2,711 → 1,334 | 3,917 → 1,887 | 4,432 → 1,547 | 5,947 | 8,260 |
| Inkling Small | 3,469 | 2,235 → 1,137 | 2,751 → 1,232 | 2,330 → 1,207 | 4,762 | 6,123 |

- The lead kept all **21** default tools. After removing description strings
  recursively, the two macOS declarations matched exactly, including argument
  names, types, enums, required fields, defaults and bounds. Schema structure
  accounted for 7,470 bytes. Parameter descriptions fell from 8,338 to 3,824
  bytes and top-level descriptions from 11,761 to 5,153. The sum of the
  serialized tool objects, excluding array delimiters, fell from **27,569 to 16,447 bytes** (40.3%).
- The largest byte savings were `code` (1,510), `lsp` (1,255), `exec` (1,242)
  and `fetch` (1,147). The runtime prompt covers shared guidance. Each
  argument gets its own constraints.
  Sol and the fallback now use shorter prompts. Sonnet 5.6 now
  uses the same compact Claude template as 5.5.
- Unavailable options are hidden. Examples include scheduled scripts when
  disabled, PTY mode on Windows and permission or stdin controls for
  read-only workers. Lead definitions stay stable across mode switches.
  Execution guards still validate each call, including calls inside `code`.

### What still costs tokens

Adding one group at a time to the compact catalog gave the following marginal
token counts. The grouping follows the order shown, so provider formatting and
shared overhead can affect attribution. The group totals reproduce the tools-only
measurements.

| Group | Count | Sol | Sonnet | Inkling Small |
| --- | ---: | ---: | ---: | ---: |
| File tools + LSP | 6 | 856 | 2,210 | 1,758 |
| Shell | 2 | 632 | 1,368 | 1,133 |
| Agents | 6 | 549 | 1,367 | 1,274 |
| Web | 2 | 305 | 661 | 585 |
| Chat, questions, schedules | 4 | 355 | 922 | 879 |
| Code | 1 | 123 | 256 | 209 |

Across 87 Wingman tasks, compact lead agents never directly called 10 of the 21
tools, accounting for 5,555 bytes. The Go fixtures do not exercise everyday needs
like searching the web or scheduling work. File operations and shell access were
common even in short tasks. Keep both. For the next optimization, focus on
combining a final edit with verification when appropriate. Shortening a field
name by a few tokens has little value if the model needs another round trip to
recover from an unclear parameter.

### Smaller catalogs for limited sessions

These pilot probes measured net input with fewer tools. Changes are relative
to the compact default. All benchmark tasks in this study kept that default.

| Model | Compact | Web off | Change | Web and shell off | Change |
| --- | ---: | ---: | ---: | ---: | ---: |
| Sol | 3,870 | 3,512 | −9.3% | 2,745 | −29.1% |
| Sonnet | 8,331 | 7,585 | −9.0% | 5,972 | −28.3% |
| Inkling Small | 7,045 | 6,402 | −9.1% | 5,064 | −28.1% |

The last column also omitted the shell, losing local builds and tests.
The current 17-tool set keeps the shell. The built-in agent no longer
registers web search, fetch, the LSP tool or code mode.

### How this compares with Codex

The local `codex-rs` checkout (`2c3aa99b28`) supports multiple ways to offer
shell and code tools in `core/src/tools/router.rs` and
`core/src/tools/handlers/shell_spec.rs`. The installed client sent Sol two
namespaces with five callable entries through `additional_tools`. Sonnet and
Inkling received seven top-level declarations, including namespaces, with
thirteen callable entries. Wingman sent 21 flat functions. The sibling Wingman
backend (`732f3016`) translates specialized tools into functions in
`pkg/provider/tools/adapter.go`. The recorder sees the client side. Counting
top-level tools misses nested definitions and the cost of provider formatting.

With Sol, compact used fewer tokens for both tools and instructions. On Sonnet
and Inkling, Codex’s tool declarations cost less. Wingman’s shorter instructions
more than offset that difference in the controlled probes. These measurements
describe the installed clients on the local gateway. They do not measure direct
provider clients.

### Lessons from the other clients

- **Pi** builds its rules from the selected tools and suppresses duplicates.
  The local checkout (`8af3093bee`, version `1.12.0`) defines a coding
  set of `read`, `bash`, `edit` and `write` and a read-only set of `read`,
  `grep`, `find` and `ls`. See `packages/coding-agent/src/core/system-prompt.ts`
  and `tools/index.ts` in that directory. Its edit tool groups non-overlapping
  replacements by file. It sends discovery and moves through the shell.
  Wingman can search and move large files without an external utility.
- **VS Code** (`4b2e229d9e`) selects definitions by endpoint in
  `extensions/copilot/src/extension/tools/vscode-node/toolsService.ts`.
  Its `common/editToolLearningService.ts` also uses declared support, model
  family and prior results to select edit tools for extension-contributed
  models. Measure each model separately before adopting an edit interface.
- **Codex** conditions shell parameters on platform and capabilities.
  Its `utils/output-truncation` keeps the beginning and end when cutting a
  long result. Wingman already keeps both ends, keeps recent results during
  compression and exposes the saved result when it truncates a tool response.
  See [context compression](../../pkg/harness/context_compression.go).

VS Code also has experimental output compression under
`src/vs/workbench/contrib/chat/browser/tools/toolResultCompressorService.ts`.
The recorded requests allow a check for identical large results.
Of 761 distinct text tool results in the 87 compact runs, only one read
repeated at least 1,024 UTF-16 units of identical content for the same
arguments within the same request history. No large `exec`, `grep` or `glob`
result matched. The duplicated read contributed 5,680 of 1,540,832 result
bytes across all subsequent inputs, at most 0.37% before replacement text.
This sample gives little reason to risk stale results by caching commands.
Larger repositories and verbose builds may behave differently.

## Did the behavior change?

A model can request several tools at once. Across all 29 Wingman tasks,
the table counts direct calls and lead responses requesting two or more
tools. It excludes operations inside a wrapper. Each pair reads main → compact.

| Model | Lead tool calls | Batched responses | Lead requests | All requests |
| --- | ---: | ---: | ---: | ---: |
| Sol | 213 → 287 | 35 → 67 | 173 → 176 | 212 → 209 |
| Sonnet | 121 → 154 | 24 → 40 | 116 → 121 | 145 → 147 |
| Inkling Small | 194 → 193 | 19 → 18 | 200 → 202 | 285 → 298 |

The shorter prompt did not always save input over a whole task. In `migrate_all`,
Inkling used 12 requests including helpers, up from seven. Extra discovery and
verification calls raised total input from 83,113 to 113,507 even as uncached
input fell from 16,553 to 14,179. In `adopt_refs`, Sol ran a formatter during an
intermediate edit. The next edit hit the file freshness guard, so Sol reread the
file and recovered.

In `agent_fanout` all three models used three concurrent workers on both Wingman
builds. Each read-only worker’s 12 declarations fell from 17,262 to 7,962 bytes.
The intermediate catalog still cost 9,969 bytes. Omitting unusable shell controls
accounts for the last 2,007 bytes. Read-only workers previously rejected `code`
even for a read. A regression test now exercises a real script that can read a
file but cannot use a shell write.

An exploratory prompt without enough guidance on filenames led Inkling to combine
files and guess paths in `project_rules`. It used 14 requests including helpers.
The first compact run with filename guidance used seven. This observation
informed the wording. It is a single example with other differences between
builds.

### Repeated cases

The small project-instructions task and the three-worker task each got two
further rounds to check variation. Each triplet shows per-run medians in main /
compact / Codex order. Changes compare median total input. The tables above use
round one only. [Extra rounds](input-repeats.csv) are separate.

| Case | Model | Passed of 9 | Requests | Input | Uncached | vs main | vs Codex |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `project_rules` | Sol | 9 | 4 / 5 / 8 | 33,889 / 29,312 / 90,802 | 9,291 / 7,166 / 12,308 | −13.5% | −67.7% |
| `project_rules` | Sonnet | 9 | 3 / 4 / 4 | 51,795 / 43,055 / 64,653 | 18,229 / 12,010 / 17,063 | −16.9% | −33.4% |
| `project_rules` | Inkling Small | 9 | 8 / 8 / 9 | 93,265 / 65,819 / 118,246 | 16,465 / 12,735 / 6,630 | −29.4% | −44.3% |
| `agent_fanout` | Sol | 9 | 25 / 26 / 21 | 149,802 / 110,728 / 250,158 | 27,838 / 21,422 / 49,651 | −26.1% | −55.7% |
| `agent_fanout` | Sonnet | 9 | 20 / 17 / 17 | 218,552 / 128,799 / 246,398 | 50,493 / 35,763 / 63,242 | −41.1% | −47.7% |
| `agent_fanout` | Inkling Small | 9 | 31 / 37 / 21 | 231,597 / 199,329 / 229,527 | 43,437 / 35,097 / 29,995 | −13.9% | −13.2% |

All 36 additional runs passed. Compact used less median total input than both
alternatives in each of the six model and task pairs. Inkling occasionally took
more steps. On the three-worker task its median was 37 requests with compact, 31
with main and 21 with Codex. On both Inkling tasks Codex read more from cache
relative to total input and used fewer uncached tokens than compact. Three trials
show variability but give little precision.

### Failures and interpretation

Codex on Sonnet received HTTP 400 on the implementation turn of
`plan_then_build`. A developer update arrived between the assistant reply and two
user items. The gateway mapped it to a system message at a position Sonnet
rejected. Moving that text after the user items in an isolated gateway build let
the same case pass (6 requests, 111,669 input and 24,181 uncached tokens). The
original failure remains in the results. The local gateway was unchanged
during this pilot. A [follow-up run](runtime-results.md#gateway-replay)
tested the fix after the gateway restarted.

In a separate Inkling experiment, an extra 65 bytes of instructions emphasized
the existing `edit.check` parameter. On eight cases, total input fell 12.2%. On
six new cases it rose 7.9% even though uncached input fell 9.7%. Only three of 14
lead edits used the field across both sets. All 14 cases passed. The shorter
version stayed in the build. The experiment is excluded from the primary and
repeat results.

Of 1,878 gateway requests across 255 primary runs, 1 returned a non-200 status
and 1 lacked usage. Requests with no usage contribute zero to token totals. Every
first lead request specified the selected model and medium effort. The recorder
also captured 82 plain-text helper requests (68,976 input tokens) for approvals
or completion checks. The helpers used low effort, with 81 on `inkling-2-small` and 1 on `gpt-6-luna`.
All other requests used the selected model and effort.

Tool failures are inferred from client-visible outputs. A successful wrapper may
contain a failed shell command. Passing measures the scenario’s file, test and
answer checks. Worker counts are based on distinct non-lead conversations making
tool calls. Overlap means model requests overlapped in time.

## Method and reproduction

The runner started each task in a fresh disposable repository with isolated agent
state. Tasks ran sequentially, with model and build order rotated as the batches
allowed. The primary comparison uses one attempt per case and configuration, with
no best-of selection. Exploratory builds were excluded. After the last changes to
Plan guidance and read-only workers, affected cases were rerun. The 42 retained
earlier runs had no Plan or worker context and used the same lead instructions
and declarations.

The same runner collected the requests for every build. They were reanalyzed
using the updated recorder logic to include plain-text helpers, all system and
developer messages and the earliest lead request by start time. An independent
parse checked usage against each gateway response. Tool bytes use the original
request lengths because the older JSONL writer escaped characters such as `<` and
`&`. The updated writer preserves them. Each CSV excludes prompts, responses,
paths and tool arguments. It includes helper, worker and failed-request counts so
each total can be checked.

For the controlled measurements, start with the first `project_rules` request for
each model and client. Send a fresh Responses request at medium effort with
`store=false`, `stream=false` and `max_output_tokens=256`. Use the same single
user message “Reply with just OK. Do not call tools.” The neutral requests cost
16, 23 and 25 tokens for Sol, Sonnet and Inkling respectively. Add the tool
definitions stripped of description strings, then parameter text, tool text and
top-level instructions in sequence. Preserve actual properties named
`description`. For Codex, retain its tool namespaces and developer messages in
order. Subtract consecutive usage readings for each increment. No tools execute
in the probes.

The [runner guide](README.md) covers prerequisites. With the baseline
checked out at `/tmp/wingman-base`, these commands compare the current
checkout against it and Codex. The current catalog has changed since
the pilot. The commands make live model requests.

```bash
umask 077
out=$(mktemp -d)
export GOFLAGS=-buildvcs=false GOWORK=off
(cd /tmp/wingman-base && go build -o "$out/main" ./cmd/wingman)
go build -o "$out/current" ./cmd/wingman
go build -o "$out/acpflow" ./bench/acpflow
for model in gpt-6.2-sol claude-sonnet-5-6 inkling-2-small; do
  for build in main current codex; do
    agent=wingman
    binary=$build
    cases=suite
    if [ "$build" = codex ]; then
      agent=codex
      binary=main
      cases=shared
    fi
    "$out/acpflow" -binary "$out/$binary" -agent "$agent" -model "$model" \
      -scenario "$cases" -gateway http://127.0.0.1:4242 -effort medium \
      -timeout 4m -report none -output "$out/$model/$build"
  done
  "$out/acpflow" -summary "$out/$model/main,$out/$model/current,$out/$model/codex"
done
```

Use `-scenario project_rules,agent_fanout -repeat 3` in separate output
directories for the two repeated cases. Each suite exits nonzero if a case
fails. Keep raw JSON, request logs and telemetry private.
