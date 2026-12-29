# Model prompts

This package builds the instructions used by Wingman's built-in agent. Choose
a model with `/model`; its matching prompt variant is selected automatically.
Project guidance comes from `AGENTS.md` or `CLAUDE.md`, and reusable workflows
come from skills. See [customization](../../../README.md#customize-your-workflow).

## Working on templates

- **Templates.** Model-specific instructions live in
  `models/<variant>/mode_agent.txt`. Only Claude and GPT models have
  variants; every other model uses the fallback, `mode_agent.txt`. Plan and
  unattended mode have shared templates.
- **Routing** uses the longest normalized model-name prefix. The
  [model catalog](../../model/model.go) can set `AgentPrompt` to share a
  template across models. A matching directory takes precedence. Prefix
  routing gives a new minor version an
  older sibling's prompt without any error, so `routing_test.go` lists the
  directory every Claude and GPT catalog model must use; a new catalog model
  fails that test until its routing is decided.
- **Composition.** The lead agent uses `BuildBaseInstructions` for the
  model template and shared sections. `section_runtime.txt` covers workspace
  preservation, authorization, evidence, file tools and shell behavior.
  Delegation, code intelligence and web research have their own sections.
- **Tool guidance** follows the configured tools in `SectionData.ToolNames`.
  Built-in tools cover local coding, delegation, chat history, questions
  and scheduling. Shared browser tabs and MCP tools come from the host
  or workspace. `DisableShell` disables shell commands and `DisableBrowserAutomation`
  disables tab sharing. The lead agent keeps its base instructions
  and tool schemas stable across mode switches. The harness enforces the
  active restrictions at execution time.
- **File scope.** The session passes the same `fileReadRoots` to the file
  tools and to the prompt. With the default empty list, `read`, `grep`, and
  `glob` reach ordinary files outside the workspace and refuse credential
  stores; a host can confine them to the workspace and its own roots.
  File-tool writes stay in the workspace and the writable roots listed in the
  environment. A session with a shell is told to use it for a change outside
  them. List the roots once when the shell has the same writable directories.
  A shell-only role or a linked checkout with extra Git directories gets
  its own explicit list.
- **`edit` and `delete`** have separate argument schemas and share one
  transaction for validation, undo metadata, and rollback. The lead agent's
  `edit` also takes `delete` entries and a `check` command that runs after
  the edits ([measured](#edit-takes-a-check-command-and-deletions)). The
  runtime section names both only when the tool on offer takes them.
- **Session context.** `BuildSessionContextSections` supplies project
  instructions, skills, memory, the environment, the Git branch or operation
  and any Plan or unattended restrictions. The harness can update individual
  sections during a session.
- **Subagents.** `BuildAgentContext` gives a child role the shared guidance
  for its own filtered tools, the project and environment context, and the
  active mode restrictions. It opens with `section_subagent.txt`, which says
  who reads the result and that the workspace is shared. Children receive no
  delegation instructions. The context is saved with the durable child
  specification at launch.

Keep shared rules in the shared sections: do not copy them into a model
template, and do not assume a tool from the model ID. Use Wingman's tool names
and argument formats. Approval handling, session continuation, and background
commands follow Wingman's runtime behavior.

## Source references

Variants adapt serialized CLI requests, including runtime instructions that do
not appear in a model catalog. Preserve model-specific behavior, but translate
tool contracts, identity, authorization, and mode handling to Wingman.
Captures and prompt tests establish provenance and compatibility. They do not
show that a prompt improves model behavior; the measurements further down do.

| CLI | Version | Executable SHA-256 | Captured | Templates |
| --- | --- | --- | --- | --- |
| Codex | `0.163.0` | `8813367285524ac798dd96d1b071aea30d58708c7226fd236cd275cf1cfdee31` | 2026-10-16 | GPT through GPT-6.1 Sol |
| Codex | `0.167.0` | `030316ecfbb41f4e7946e584b0063ef333b7a36cd312ba349f2f6869e39b62cc` | 2026-11-10 | GPT-6.1 Terra |
| Codex | `0.169.0` | `739cda86e15d30a6e2b40cf8dcbbfb988aaf48b305b27065573bb8e9fd41d002` | 2026-11-18 | GPT-6.2 Sol and Astra, nine earlier GPT models checked |
| Claude Code | `2.1.301` | `1f04c69e1c24e4d0a716a863af0aad8fc64d49a499334c29701f073700276b99` | 2026-10-16 | Claude, first adaptation |
| Claude Code | `2.1.319` | `1f53587e92dee8e089fa349188a4cda64fa34ace6e7b0ca2ee278ddaa3cc2ebd` | 2026-11-10 | Claude, second comparison; Fable 5.2 added |
| Codex | `0.171.0` | `fc8d77cf7585aded2b9bc487dad29c4ee2f066123e4e76dd3b17653a8322ce42` | 2026-11-22 | GPT-6 templates re-adapted from the unchanged catalog text |
| Claude Code | `2.1.330` | `f7c5093b9dd6560d08af28bc27b123fb55091deae3180ac39df199522da86815` | 2026-11-22 | Claude, including Fable 5.2's finishing and memory guidance |
| Codex | `0.175.0` | `6cfdeff82cf52e5495ccb87d4a319c212f8e1f547c80eb085fba5845598a28b8` | 2026-12-10 | GPT startup prompts compared with 0.171.0 |
| Claude Code | `2.1.340` | `20acc3551e32efebaca0a3baba9902a3215545fe0b50fa692de593b3fb31b91f` | 2026-12-10 | All 17 Claude models in Wingman's catalog and the Mythos 5.2 variant compared with 2.1.330 |

The comparison on 2026-12-10 covered 18 published Claude model IDs and 12 GPT
model IDs. On 2026-12-13 the catalog was cut to the GPT models in Codex's live
model list and to Claude 5.5 and Fable 5.2.

### GPT, from Codex

The templates adapt the base instructions of the Codex model catalog, and the
captured requests carried exactly the catalog's text. All 12 GPT base texts
matched across Codex 0.171.0 and 0.175.0. The external Codex launcher passes
each model its complete upstream entry.

- **Shared templates.** GPT-6.2 Sol and Astra have one upstream base prompt
  (SHA-256 `aa47d2dee261594c4944241b646088730d74d87afa4da8d2da0554540a5e7623`)
  and route to `models/gpt-6-2`. GPT-6.1 Terra entered the catalog in
  `126a0ee92e` with a text byte-identical to GPT-6 Astra's and uses the Astra
  template.
- **GPT-6.3 Astra** has a shorter base prompt. `models/gpt-6-3-astra` adapts
  its guidance on writing, task completion, and user steering to Wingman's
  tools. [Codex model catalog](https://github.com/openai/codex/blob/main/codex-rs/models-manager/models.json)
- **GPT-6.2** keeps the captured clauses on scope, persistence, permission,
  and routine decisions in a shorter template, with compact writing, coding,
  and frontend guidance.
- **GPT-6 and 6.1** templates shorten the common instructions on progress
  updates, compaction, formatting, and shell use. They keep their own
  permission, writing, and testing guidance, including Luna's testing rule.
- **Mode text is left out.** The catalog adds a preference for acting on
  reasonable assumptions when Default mode is explicitly selected for GPT-6.2
  or GPT-6.1 Terra, and 0.175.0 no longer sends the collaboration-mode block
  on a fresh `codex exec` turn. The startup prompts do not carry that
  sentence. [Codex 0.175.0 catalog](https://github.com/openai/codex/blob/rust-v0.175.0/codex-rs/models-manager/models.json) · [Mode selection in Codex](https://github.com/openai/codex/blob/rust-v0.175.0/codex-rs/core/src/context/world_state/collaboration_mode.rs)
- **GPT-5.6** Sol, Terra, and Luna use the general `models/gpt` template. The
  GPT-5.5, 5.4, 5.2, and 5.1 templates were removed with their catalog
  entries on 2026-12-13.

`TestGPT6TemplatesCarryUpstreamAutonomyGuidance` keeps the sentences that
decide between working and handing back a proposal in each GPT-6 template.

How the catalog text maps to a template:

| Catalog text | Template |
| --- | --- |
| Codex identity | Wingman identity and the security paragraphs |
| `commentary` and `final` channels | progress updates and the final answer |
| `request_user_input_async`, `send_user_message_async` | `elicit`, which blocks, so the advice to keep working while a question is open is dropped |
| `exec_command` and its `cmd` argument | `exec` and `command` |
| Markdown file links with absolute targets | `file_path:line_number` |
| auto-review rejection | Wingman's automatic review |
| worktrees and draft pull requests as examples of autonomous progress | reading beyond the workspace, edits, builds, tests, and merge conflicts; the shared runtime leaves commits, branches, and publishing to explicit authorization |

Wingman's shared sections cover skills, search and shell usage. The GPT
templates keep the sentence on naming the instruction that made the agent
pause. They omit the Codex plugin and `functions.exec` batching rules, font
list, image-generation advice, Mermaid and interactive visuals.
The templates before GPT-6.2 keep Wingman's short
`Destructive actions` section and its two rules on long-running commands.

VS Code Copilot's agent prompts
(`extensions/copilot/src/extension/prompts/node/agent` at `817607ae52b`) were
read for model hints on 2026-11-22. Nothing was copied: what they say about
implementing instead of proposing, the captures already say. What Copilot has
and Wingman does not is placement. It repeats a short "keep going until the
request is resolved" reminder next to every user message for the GPT and
hidden models.

### Claude, from Claude Code

Each model's top-level `system` text was byte-identical in Claude Code 2.1.330
and 2.1.340. Claude Code sends the newer models a short prompt by default.
Anthropic reported that reduction, over 80% for models such as Opus 5 and
Fable 5, in its [July 24 report](https://claude.dev/blog/the-new-rules-of-context-engineering-for-claude-5-generation-models/)
and referred back to it in its [December 8 article](https://claude.dev/blog/unhobbling-agent-harnesses/).

Sizes on 2.1.340 with the full prompt forced and with the model's own
default, in UTF-8 bytes of the joined top-level system text. Tool schemas,
message history, and separately delivered session context are not counted.
[Claude Code prompt selection](https://code.claude.com/docs/en/env-vars)

| Model | Forced full | Default | Default selection |
| --- | ---: | ---: | --- |
| Opus 5.5 | 15,576 | 5,025 | Short |
| Fable 5.2 | 20,102 | 9,551 | Short, with finishing and memory guidance |
| Haiku 5.5 | 18,152 | 7,601 | Short, with guidance on finishing work and asking questions |

- **Templates.** Sonnet 5.5, Sonnet 5.6 and Opus 5.5 share `models/claude-lean`. Fable
  5.2 is the lean prompt plus its own sections, and Mythos 5.2 has its own
  variant. Haiku 5.5 keeps its own longer structure, and every other Claude
  model uses the general `claude` template. The templates for Opus 5, Opus
  4.8, and Fable and Mythos 5 and 5.1 were removed with their catalog entries
  on 2026-12-13.
- **All Claude templates** open with "an agent working with the user toward
  their goals, using your own judgment along the way" and carry the paragraph
  on keeping what the agent learns about the user and the project out of
  requests to outside services. They keep Claude Code's bullets on declined
  calls and hooks, with one added clause: a declined action is not routed
  through another tool.
- **Fable 5.2** adds, in the capture's wording, a `Finishing work` section
  against ending a turn while requested work is still owed, a `Memory, notes
  and feedback` section on what is worth saving and on re-examining old
  cautions, a note that its training limited a narrow set of capabilities
  such as accelerator kernel optimization, where it should trust
  documentation over its preconceptions, and the rule against unrequested
  planning documents. It also says that `edit` works without a prior `read`
  when the text is already known. GPT-6.2 Sol and Inkling 2 Small needed more
  requests with that note ([measured](#aligned-with-codex-and-claude-code)).
- **Removed:** the sentence on matching the surrounding code's comment
  density, naming, and idiom, which no request has carried since 2.1.319. The
  general template no longer treats reminder tags in tool output as trusted
  instructions.

**Not adapted:**

- The paragraph on default pronouns and the one on recreating existing games.
  They are vendor content policy, and `TestAgentPromptPolicy` keeps that kind
  of text out.
- The harness bullet on mid-conversation system turns and the bullet on
  `<pasted_content>` tags. They describe Claude Code's delivery mechanisms;
  the templates keep Wingman's session-context sentence.
- The "operating autonomously" paragraph. It appears because the capture runs
  non-interactively and belongs to the shared unattended mode.
- The dedicated-tool and parallel-call bullet. The shared runtime names the
  file tools and explains how to combine edits and checks.
- The model descriptions that name Fable 5.2, 5.1, and 5 with a link. The
  templates keep the neutral Fable and Mythos distinction.
- The fork guidance.

### Fallback

Every model that is not Claude or GPT uses the fallback: Inkling, Gemini,
Qwen, Nemotron, GLM, Kimi, Grok, DeepSeek, Mistral. The former Qwen,
GLM, Kimi, MiniMax, and Grok templates were paraphrases, not vendor captures:
Qwen from Qwen Code, the others from VS Code Copilot's per-vendor prompts.
Their sources hold no model-version-specific instructions. Qwen Code (0.25.2)
varies only few-shot tool-call examples by model, Copilot applies its GLM
prompt only to GLM 4.6 and 4.7, and NVIDIA publishes no coding-agent prompt
for Nemotron.

The fallback keeps the behavior-changing rules those templates shared: real
tool calls instead of prose, no invented paths or APIs, no placeholders or
omission markers in files, efficient reads, and a stop-and-reassess rule for
repeated failures (from Copilot's Kimi and xAI prompts and Qwen Code's loop
detector). It reuses earlier observations for follow-up questions, as Qwen
Code's 2026-10-04 change does. From GPT-6.1 Sol it takes shell quoting and
destructive-target checks; personality, writing style, and update cadence
stay GPT-specific. Formatting habits such as GLM 4.x's capitalized MUST rules
were not kept.

Its rules on acting, asking, and stopping condense guidance from the captured
prompts. Before 2026-11-22 it told the model to answer requests to "diagnose"
without changing files and to "investigate read-only" while a goal was
unclear, and Gemini 4 Carbon answered a reported test failure plus "can you
take a look?" with a diagnosis and an offer to fix it.

| Rule | Source |
| --- | --- |
| Assume the work is wanted unless the user asks for a plan, asks a question, or is weighing options; "can you…" and "let's…" are requests to act | Copilot's GPT prompts and the GPT-6.1 Sol catalog text |
| Answer a question about why, how, or what a change would take without changing files, even when the fix looks small | Claude Code, Haiku 5.5 and Fable 5.1; the last clause was added after Qwen 3.8 Max and Mistral Large 4 fixed a bug they had only been asked about |
| Prefer a stated assumption over a question; ask first only when the most likely reading cannot be named or the task depends on something only the user has | Codex default mode and Claude Code, Haiku 5.5 |
| Errors and a tool that refuses a path are obstacles to work through with another tool or source; hand back only for a deliberate blocker | Claude Code, Fable 5.2 |
| Before ending a turn on a change request, check that the last paragraph is not a plan, an offer, or a promise | Claude Code, Fable and Mythos 5.1 |

Before it reverts an edit or saves a preference, the fallback asks the model
to identify the user message that calls for it. Inkling had reverted a
requested edit and saved a preference the user never expressed.

Gemini has no variant either. A former template adapted requests captured
from Antigravity CLI 1.4.0 (Homebrew build `5281842794987520`, SHA-256
`a4502aaf310b2fd6eb657fcfec2fcc31a690fbbd0c2d14c8eefbb556409024ce`,
2026-10-16). It was a Wingman rewrite rather than a close adaptation and had
become mostly a subset of the fallback. The captures gave no reason for a
variant: after normalizing temporary paths and conversation IDs, the two Pro
prompts match and the two Flash prompts match. Pro adds a dedicated-tool
preference, which the shared runtime covers, and a literal thought-prefix
instruction, a private output protocol that Wingman does not use. The two Pro
selections reach one request model with different thinking budgets, which is
request configuration, not prompt routing. No Gemini 4 or signed-in
account-provider prompt was captured.

### Shared across families

- **Runtime contract.** Every variant and the fallback receive the same
  shared runtime sections. Templates do not restate rules those cover, such
  as commit limits, preserving user changes, and claims about checks;
  `TestTemplatesLeaveRuntimeRulesToSharedSection` checks this for the
  fallback and generic GPT templates. The GPT-5.x, generic GPT, and general
  Claude templates keep their own emphasis on batching independent tool
  calls. The Claude variants and the fallback treat session-context updates
  as state.
- **Delegation** is one policy, independent of model and effort. Codex's
  captured runtime restricts unsolicited delegation, and its source
  (`codex-rs/core/src/session/multi_agents.rs` at `b9775a0d57`) shows that as
  runtime policy chosen by configuration and reasoning effort, not a model
  trait. Wingman follows Claude Code's guidance on when to launch an agent
  and leans the way Codex's runtime does: delegate when the user, the
  project, or a skill asks for it, or when independent work clearly pays for
  a fresh context, and otherwise do the work directly. From Codex's
  delegation guidance at `1885417cd4` it takes three rules: keep urgent work
  that blocks the next step, give each editing agent ownership of files or a
  responsibility, and review a child's edits and load-bearing claims. The
  child context adds that the workspace is shared and that the result goes
  to the launching agent. The earlier default, delegate bounded independent
  work when useful, doubled GPT-6.1 Terra's requests on tasks it chose to
  split ([measured](#aligned-with-codex-and-claude-code)).
- **Plan mode** follows the same delegation policy, restricted to read-only
  roles. It forbids builds and tests, which is intentionally stricter than
  Codex's allowance for checks that do not mutate repository files.
- **Not imported from any vendor:** skills, permission mechanisms, token
  budgets, environment data, and marketing copy. Neither are vendor limits
  on what the agent may create, such as rules about copyrighted material or
  recreating existing games: Wingman does not restrict that, and
  `TestAgentPromptPolicy` rejects the wording when a refreshed capture brings
  it in.

### Reproducing the captures

`scripts/capture-code-prompts.py` points each CLI's API provider at a
localhost mock with dummy credentials and returns synthetic text without tool
calls. Both CLIs run in temporary workspaces with telemetry disabled. The mock
never forwards requests, and request headers are not saved.

- **Codex** uses a [custom Responses provider](https://developers.openai.com/siwc/token-sharing-open-source/codex-app-server#using-codex-app-server),
  the catalog selected by `--codex-catalog` (by default the CLI's bundled
  metadata), and flags that exclude user configuration and rules. The script
  reads the base prompt and tool schemas from top-level `instructions` and
  `tools` or, in the newer request format, from the first developer message
  and the `additional_tools` input items. A run for which the CLI reports
  fallback metadata is marked unsuccessful.
- **Claude Code** uses [`ANTHROPIC_BASE_URL` and a temporary `CLAUDE_CONFIG_DIR`](https://code.claude.com/docs/en/env-vars),
  safe mode, and an empty MCP configuration. It builds a request for any
  model ID, so the IDs were checked against Anthropic's
  [model status table](https://platform.claude.com/docs/en/about-claude/model-deprecations#model-status),
  including retired entries such as Sonnet 4.5. By default it chooses the
  prompt for the model; `--claude-system-prompt full` or `short` forces one,
  and `source.json` records the selection. Since 2.1.330 the environment,
  deferred-tool, agent-type, and skill listings arrive as a `system`-role
  entry in `messages`, which the script extracts as developer text. The base
  text and `base_sha256` cover only the top-level `system`, which holds no
  per-run paths.

From the repository root (Python standard library and the CLI required):

```bash
python3 scripts/capture-code-prompts.py codex --codex-catalog pkg/external/codex/models.json \
  --model gpt-6.3-astra --model gpt-6.2-sol --model gpt-6.2-astra \
  --model gpt-6.1-sol --model gpt-6.1-terra --model gpt-6-astra \
  --model gpt-6-sol --model gpt-6-luna --model gpt-5.6-sol \
  --model gpt-5.6-terra --model gpt-5.6-luna

python3 scripts/capture-code-prompts.py claude \
  --model claude-sonnet-5-5 --model claude-haiku-5-5 --model claude-opus-5-5 \
  --model claude-fable-5-2 --model claude-mythos-5-2
```

The printed directory contains executable provenance, per-run manifests with
`base_bytes` and `base_sha256`, request JSON, extracted base, system, and
developer text, tool schemas, and CLI logs. `--output` accepts a new directory
and `--binary` selects a specific installed executable. Isolation flags are
version-specific; inspect CLI errors when a future release changes them. Raw
captures stay outside the repository because they include transient paths and
CLI-specific context.

`scripts/capture-agy-prompt.py` does the same for Antigravity through the
CLI's Gemini API-key provider and its documented
[`GOOGLE_GEMINI_BASE_URL` override](https://www.antigravity.google/docs/install?tab=cli).
It needs `agy` and no real API key; `--mode plan` captures planning mode. The
captures also hold a short title-generation request, which is not the coding
agent's system prompt.

```bash
python3 scripts/capture-agy-prompt.py \
  --model gemini-4-carbon --model gemini-4-neon --model gemini-4-hydrogen
```

## Measured on 2026-11-22

Each change ran through the [ACP benchmark](../../../bench/acpflow/README.md)
and the gateway against the build before it. Cells are passed runs out of
runs.

### Paths outside the workspace

Asked to work with a checkout next to the workspace, GPT-6.2 Sol at low
effort answered that the path was outside the allowed roots and asked for a
copy of the files:

| Build | `adopt_sibling` | `edit_sibling` |
| --- | --- | --- |
| Before | 1/5 | 0/5 |
| Re-adapted GPT-6.2 template only | 3/5 | 1/5 |
| Environment line on paths outside the file-tool roots only | 5/5 | 5/5 |
| Both | 5/5 | 5/5 |
| Codex CLI with the same model | 2/2 | 2/2 |

These counts come from a source-text verifier that accepted a retry comment
or a changed client file while the retry behavior stayed the same; the
current verifier exercises the running client. GPT-6.1 Terra went from 1/3 to
3/3 on `edit_sibling`. A first wording of the line moved Fable 5.2 from the
file tools to `cat` inside the workspace, which is why it ends with "Inside
them, keep using the file tools". Inside the workspace the re-adapted
templates showed no regression and no gain.

Later that day the file tools were opened for reading. With no read roots,
`read`, `grep`, and `glob` reach any path except the credential stores, as
the shell sandbox and Codex's `workspace-write` mode do, and the line above
renders only for a host that sets read roots. `edit` and `delete` still stop
at the workspace and the writable roots. Every model then read the sibling
files with the file tools, and every run passed on both builds. Against the
build with the shell line, GPT-6.2 Sol needed fewer requests on
`adopt_sibling` (7 to 12 before, 6 to 9 after) and Sonnet 5.5 one to three
more: it had done the whole task in three shell commands. GPT-6.1 Terra and
Inkling 2 Small also tended higher on `adopt_sibling`, in ranges that
overlap.

The call lists showed three more causes:

- A file outside the workspace that was read with `read` and then changed
  through the shell was announced as changed on disk, and Fable 5.2 spent one
  to three requests re-reading it. Files outside every root are no longer
  tracked.
- An `edit` batch that named a workspace file and the sibling file was refused
  for the second path, and Inkling 2 Small went on as if the first entry had
  applied. Batch parsing and validation errors now end with "(no files
  changed)".
- Having read a file outside the roots, Sonnet 5.5 and Inkling 2 Small sent
  `edit` for it, were refused, and fell back to the shell, in 11 of 12 runs
  on `edit_sibling`. With "they change files only in the writable roots
  below" in the read line it was 5 of 11.

### Fallback: acting on a report, answering a question

On `problem_report` (a reported test failure with "can you take a look?") and
a paraphrase of it, Gemini 4 Carbon stopped at a diagnosis and an offer to
fix it in 7 of 7 runs before and fixed it in 5 of 5 after. The first rewrite
overshot: Qwen 3.8 Max and Mistral Large 4 then fixed the bug in
`question_only` once in three runs each. With the wording that names "what a
change would take" as a question, `question_only` left the files unchanged
and `problem_report` was fixed in every run on Gemini 4 Carbon, Qwen 3.8 Max,
Mistral Large 4, Grok 4.7, GLM 5.3, and Inkling 2 Small, 3 to 5 runs each.

### `edit` and `delete` schemas

Inkling 2 Small sent `edit` entries without `new_string` in 10 to 13 calls
per 30 runs and repeated the rejected call up to eight times. No prompt
wording fixed it. A direct probe showed its provider writing arguments in
schema order and dropping an optional one it had passed, so it could not send
a `delete` flag after `file_path` either. `edit` now marks `old_string` and
`new_string` as required, and deletion is a separate `delete` tool with one
required list. Over the same twelve runs Inkling went from 10 failed calls to
none. GPT-6.2 Sol and Claude Fable 5.2 pass either way, but used up to one
request more where a change both edits and deletes. The `delete` entries of
2026-12-11 give that request back.

Pure renames go to `edit` with `move_to`, also for a binary file or one over
the 10 MiB text-edit limit. A 12 MiB binary move preserved every byte in six
runs on Inkling 2 Small and Fable 5.2; a shell move of that size falls
outside the shell's content snapshot limit. Inkling's tool schemas shrank
from 37,707 to 36,652 bytes in that round, while its median requests rose on
`multi_part` (10 → 12) and `edit_sibling` (9 → 10), three runs per build.

### Shorter GPT-6 templates

The shortened GPT-6 templates render to 11,398 bytes for GPT-6.2 Sol and
14,056 to 16,499 for the others, shared runtime included, against 18,980 to
25,247 on the expanded branch `f3e1ff45`. Compared before and after at low
effort, two runs each (GPT-6.2 Sol on `adopt_sibling` and `edit_sibling`,
GPT-6.1 Terra on `edit_sibling` and `question_only`), every run passed and
total input tokens fell in all four comparisons, by 13 to 26%. Requests and
time varied by scenario. An intermediate GPT-6.2 prompt made preliminary
shell lookups for named files, so the shared guidance tells the agent to read
known files directly.

### Aligned with Codex and Claude Code

A comparison of the requests Wingman sends with Codex 0.171.0 and Claude Code
2.1.330 led to the changes below. Each was measured on its own build, `cceb9152`
plus that change, against `cceb9152`, on the scenarios where it should show.
Every run in this round passed on both builds.

| Change | Source | Runs | Before → after |
| --- | --- | --- | --- |
| Delegate when asked or when the work clearly pays for a fresh context | Claude Code's agent tool; Codex's runtime does not spawn unasked | GPT-6.1 Terra, `adopt_sibling` and `multi_part`, 8 per build | median requests 12.5 → 7.5, input tokens 188k → 126k, agents launched 4 → 0 |
| The same, on prompts that ask for subagents | | Terra and GPT-6.2 Sol, `agent_fanout` and `fork_context`, 10 per build | agents launched 20 → 20 |
| GPT-6.2 regains Codex rules a shorter rewrite had dropped | Codex's GPT-6.2 prompt | GPT-6.2 Sol, all ten scenarios, 20 per build | mean requests 6.4 → 5.8, median input tokens 96k → 88k |
| Edit without a prior read when the text is already known, Fable 5.2 only | Claude Code, for Fable 5.2 | Fable 5.2, `edit_sibling`, `multi_part`, `file_ops`, 9 per build | mean requests 5.6 → 4.9, median input tokens 151k → 124k |
| Claude Code's wording for declined calls and hooks | Claude Code | Fable 5.2 and Sonnet 5.5, five scenarios, 10 per model and build | unchanged |
| Fallback without the benchmark's own phrasing | | Gemini 4 Hydrogen and Qwen 3.8 Max, reworded bug report and `question_only` | unchanged |

The restored GPT-6.2 rules keep questions out of progress updates, do not ask
again for what an earlier turn authorized, need no permission for read-only
actions, ask only for a material gap, put the user's instruction above skills,
carry a follow-up question through to working results, and replace a sentence
that invited extra branches and abstractions with Codex's rules against them.

Two candidates were dropped after measuring. Codex's rule against loading a
skill on keywords alone left GPT-6.2 Sol loading `debug` as often as before (7
of 12 runs against 6) at the same request count. The edit-without-read note,
given to every model, made Fable 5.2 cheaper but cost GPT-6.2 Sol 7.6 → 8.2 and
Inkling 2 Small 10.3 → 11.0 mean requests, so only Fable 5.2 carries it, as in
Claude Code.

Not measured: Claude Code's two shell hints on downloaded archives and `curl
--form-string`, which no scenario exercises, and skipping the skills the
Claude apps sync into `~/.claude/skills/synced`. Those rely on the apps' own
tools and added about 3 KB to every session context.

The final tree against the same prompts before these changes, all ten
scenarios twice per model:

| Model | Passed | Mean requests | Median input tokens |
| --- | --- | --- | --- |
| GPT-6.2 Sol | 20/20 → 20/20 | 6.4 → 6.3 | 96k → 88k |
| GPT-6.1 Terra | 20/20 → 20/20 | 6.5 → 6.6 | 96k → 90k |
| Claude Fable 5.2 | 20/20 → 20/20 | 4.5 → 4.3 | 115k → 108k |
| Inkling 2 Small | 18/18 → 20/20 | 7.9 → 9.2 | 167k → 158k |
| Gemini 4 Hydrogen | 20/20 → 20/20 | 5.0 → 5.0 | 91k → 84k |

Inkling's higher mean came from a few long runs. Over 10 to 13 runs per build
on `adopt_sibling`, the final tree averaged 10.0 requests against 9.5, with the
same median of 9 and a spread of about 2.5 on both.

## Measured on 2026-12-11

### Earlier experiment with nested instruction files

The benchmark compared asking the model to search for instructions with
listing the paths at the start of each turn. Wingman has since removed both
approaches. It loads guidance from the Git root through the working directory.
The current `project_rules` scenario puts package rules in the root `AGENTS.md`.

On the former `nested_rules` scenario, where `internal/AGENTS.md` held two rules for the package
being changed, Sonnet 5.5, Gemini 4 Hydrogen, Qwen 3.8 Max, GLM 5.3, and
Inkling 2 Small passed 0 of 22 runs before and 21 of 22 after. Every failure
before left the rules unread; the one after was a harness error in the
end-of-turn check. Sol passed 6 of 6 on both builds, with 5.0 requests per
run instead of 6.0. Where no nested file exists, its lookups fell from 30 to
1.

### `edit` takes a check command and deletions

GPT-6.2 Sol sent an edit, a deletion, and the command that checks them as
three requests. A prompt line saying that calls in one response run in order
left that unchanged, and so did a `code` description line inviting an
edit-then-check script. An optional `check` command on `edit`, together with
`delete` entries, changed it at once. Subagents keep the plain `edit`.

Mean requests per run, on eight scenarios three times for Sol and Sonnet and
on four scenarios twice for the others (Inkling four times):

| Model | Before → after | `edit` calls with `check` |
| --- | --- | --- |
| GPT-6.2 Sol | 6.8 → 5.1 | 21 of 22 |
| GPT-6.2 Astra | 5.0 → 4.6 | 8 of 9 |
| GPT-6.1 Terra | 5.8 → 4.8 | 9 of 10 |
| GPT-6 Luna | 6.5 → 6.6 | 0 of 12 |
| Claude Fable 5.2 | 4.6 → 4.0 | 6 of 6 |
| Claude Sonnet 5.5 | 4.3 → 4.0 | 14 of 15 |
| Claude Haiku 5.5 | 6.0 → 5.9 | 7 of 11 |
| Gemini 4 Hydrogen | 5.8 → 4.5 | 8 of 8 |
| Qwen 3.8 Max | 7.0 → 6.4 | 9 of 12 |
| Inkling 2 Small | 9.8 → 9.6 | 1 of 29 |
| GLM 5.3 | 7.1 → 7.3 | 0 of 11 |

For the GPT models the build before already lists nested instruction files,
so the difference is this change alone; for the others it has neither change.
The differences on Sol, Fable, and Gemini are outside run-to-run noise, the
others within it. Every run after the change passed except two of GLM's
eight: one upstream timeout, and one that forgot a deletion.

The check was first offered to GPT models only, because a prototype had shown
no gain on Sonnet. Measured as built, no Claude model is worse and Fable
gains, so one tool and one runtime text serve every family.

## Measured on 2026-12-13

### Shorter shared instructions

With all 18 tools, the shared runtime sections went from 570 words to 274.
Plan mode went from 537 to 158 and unattended mode from 76 to 37. The model
templates, fallback, tool schemas and execution guards stayed the same.

The [ACP benchmark](../../../bench/acpflow/README.md) compared `f6a2de7d`
with the shorter instructions at low effort. Each row sums the first run of
`question_only`, `problem_report`, `project_rules`, `multi_part`, `mode_switch`
and `unattended`. Only `mode_switch` uses the Plan template, so only that
scenario was rerun after the final Plan revision. Input includes cached
tokens. First requests measure the initial context, while total input also
depends on the number of calls and their results.

| Model | Passed | Requests | First request input | Total input |
| --- | --- | --- | --- | --- |
| Inkling 2 Mini | 5/6 → 6/6 | 47 → 40 | 71,560 → 67,811 | 633,064 → 499,300 |
| Inkling 2 Small | 6/6 → 6/6 | 46 → 37 | 71,558 → 67,815 | 611,489 → 458,539 |
| GPT-6.3 Astra | 6/6 → 6/6 | 26 → 25 | 42,436 → 39,001 | 207,620 → 180,669 |

An earlier version with 245 shared words took Astra 32 requests. Three shell
searches ran `rg` without a path and waited on the open stdin pipe. The final
version names the file tools, shows a search with a path and suggests
combining changes and checks. Astra then combined the edit and check on all
five tasks that needed changes.

On `mode_switch`, Mini passed two of three runs with the original prompt.
Once it stayed in Plan mode after the switch to Agent. With a 130-word Plan
prompt, Mini passed all three runs but tried to write files in Plan mode in
two. The harness blocked both attempts. The final version explicitly treats
change requests as requests for a plan and limits tools to read-only
operations. Mini passed three of three with no blocked calls.

Small used 13, 6 and 6 requests on `project_rules` before and 5, 14 and 7
after. All six runs passed. Including the two extra runs per build brings
Small to 58 requests on each build and Mini to 67 → 63 with its extra
`mode_switch` runs. Small also had one shell search blocked in Plan mode on
each build. The initial context shrank consistently. The sample is too
small to predict savings over a full task.

## Measured on 2026-12-26

The [three-model pilot](../../../bench/acpflow/input-results.md) uses
GPT-6.2 Sol, Claude Sonnet 5.6 and Inkling 2 Small. The first uses the shorter
GPT-6.2 template, Sonnet 5.6 uses the same route as Sonnet 5.5, and Inkling
uses the shorter shared fallback. Every model has the same set of enabled
functions for a given host, platform and role.

Keep shared file boundaries in the environment, mode restrictions in
the active mode and argument rules next to their parameters. Retain
guidance that prevents expensive retries, especially exact paths, empty
strings for deletion, and the fields needed to request shell permissions.
In the pilot macOS ACP project with 21 tools, the definitions shrank from 27,569
to 16,447 bytes. Removing description strings from both sets yields the same
7,470 bytes of names and schemas.

The [six-model follow-up](../../../bench/acpflow/tool-results.md) keeps 17
direct tools in a coding session with a Git workspace. Delegation, chat
history and scheduling remain available without a search step. The built-in
agent omits web search, fetch, LSP calls and code mode. The editor and
post-edit diagnostics still use language servers.

## Check a change

From the repository root:

```bash
go test ./pkg/code/prompt ./pkg/code/agent
```

For model-catalog changes, also run:

```bash
go test ./pkg/model ./pkg/external/codex ./pkg/acp/codex ./pkg/harness
```

These tests check routing, conditional fragment rendering, shared tool/schema
references, and serialized child requests with mode and tool restrictions.
They require localhost mock-provider listeners but no model inference. Use
matched model and effort runs of the
[ACP benchmark](../../../bench/acpflow/README.md) to compare task behavior or
latency.
