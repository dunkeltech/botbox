<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0004. Unified CLI Stream Event Model

- **Date:** 2026-11-14
- **Status:** Accepted

## Context

Each bot runtime wraps one of three headless coding CLIs (`claude -p --output-format stream-json --verbose`, `codex exec --json`, `agy -p --output-format stream-json`), each producing different NDJSON schemas and failure modes (Phase 0 Spike S3). The bot engine, NATS JetStream publisher, team chat UI, and budget tracker require one consistent, deterministic Go event model rather than per-CLI UI branches.

## Options Considered

### Option A — Normalized `engine.Event` Schema via Recorded-Fixture Parsers

- **Pros:** Decouples UI, chat streaming, and token/cost accounting from CLI vendor churn; deterministic unit tests parse recorded JSONL/stderr fixtures in `backend/internal/engine/testdata/` without calling real LLM APIs; oversized NDJSON lines are bounded (`ErrLineTooLong`) and context cancellation stops parsing promptly.
- **Cons:** New CLI flag/schema revisions require updating the corresponding parser adapter.

### Option B — Pass Raw Vendor JSON Through to NATS and Frontend

- **Pros:** Zero backend translation code.
- **Cons:** Couples React components, database audit tables, and budget trackers to three incompatible vendor formats.

## Decision

Adopt **Option A** in `backend/internal/engine/stream.go`, normalizing all three CLIs onto `engine.Event` with canonical kinds:

- `status`: execution phase updates (`thinking`, `action`, `idle`)
- `text_delta`: user-visible assistant output tokens
- `message`: a completed block of user-visible assistant text
- `tool_call` / `tool_result`: tool invocation parameters (`ToolID`, `ToolName`, `ToolInput`) and completion state (`IsError`, `Text`)
- `usage`: `InputTokens`, `OutputTokens`, and `CacheTokens` counts for budget enforcement
- `error`: fatal execution errors, soft-denial errors, or parse failures (`ErrorCode`, `ErrorMessage`)

### `agy` Dual-Stream (`stdout` + `stderr`) Soft-Denial Handling

Observed `agy` behavior exits cleanly with `0` while emitting non-fatal tool/permission rejections (matching `"permission denied"` or `"denied"`) on `stderr` rather than aborting stdout JSON. `ParseAgyStream` reads both `stdout` NDJSON and `stderr`, surfacing stderr denials as structured `Event{Kind: EventKindError, ErrorCode: "tool_soft_denied", ErrorMessage: ...}` events so the orchestrator and team chat UI can surface actionable feedback cleanly.

### Event-specific decoding and format failures (2026-11-17)

A Claude CLI turn aborted because the decoder expected every top-level `message`
to be an object, while the CLI emitted a string. The retained session does not
identify that stream event's type. Decode the type first, then only the fields
needed by that event. Unknown event types are ignored; auxiliary text messages
are not forwarded to chat. Assistant and user events must still contain a message
object with content. Assistant content must be a block list; user content may
also be the echoed prompt string.

Decoding one shared payload schema was rejected because unrelated notices can
use different field types. Ignoring all decode errors was rejected because it
would silently lose assistant responses, tool results or accounting events.

Malformed CLI JSON, invalid known payloads and records over the existing size
limit carry the allowlisted `engine.stream_format_invalid` category through the
live stream and turn runner. The private cause remains available for error
matching, but its text and payload are not included in the public error or log
message. Transport, sink and cancellation errors retain their existing behavior.
Provider error results retain their provider error handling. The chat translates
format failures into a compatibility recovery hint instead of suggesting that
credentials or a budget need to change.

### Live assistant text and tool activity (2026-12-07)

Claude runs with `--include-partial-messages` so direct chats can show public
assistant text as it arrives. The parser still ignores thinking events and
partial tool arguments. Completed tool calls remain the source of truth for
the trace and for actions such as secret requests.

The live preview and stored reply start a new paragraph after each completed
assistant message. A completed snapshot after text deltas does not repeat
those deltas. Tool events can arrive while a different step streams text, so
they do not split paragraphs. Codex reports completed assistant items as
messages because its JSON output provides them as complete blocks. The status
strip uses the newest tool that is still running, even if a newer tool already
finished or failed.

### agy 1.5.9 records (2026-11-20)

The agy parser and fixture above were never checked against a real binary.
The pinned agy 1.5.9 uses a different format, so every agy turn failed
([ADR-0040](0040-agy-gemini-api-key-route.md) has the spike details):

- **Input.** The input record needs `"event":"user"` instead of `"type"`.
- **Output.** Each output record has an `event` field (`init`, `step_update`,
  `result`) and a payload object with the same name.
- **Text.** `text_delta` is a plain string on `agent_response` steps.
- **Tools.**
  - Tool steps have no call ID, so `step_index` becomes the tool ID.
  - A failed tool ends with `state: "ERROR"`.
  - MCP tools are called through `call_mcp_tool`. The parser reports them as
    `server.tool` with the MCP arguments.
- **Usage.** It is counted once, from `result`. The same numbers also appear
  on each step.
- **Turn result.** `result.status` decides the turn. agy exits 0 after retries
  outlast `--print-timeout`. Any status other than `SUCCESS` is reported as
  `engine.provider_failed`, without the result's error text.
- **Missing result.** A stream that ends without a result is a format failure.

Soft denials now come from `result.denied_actions`, not from stderr. The real
stderr notice did not say "permission denied". The `AGY_ERROR` lines on stderr
quote upstream error bodies and can contain "PERMISSION_DENIED". For all CLIs,
stderr is now only drained.

Keeping the stderr match was rejected because it misreads provider errors as
tool denials. Taking failure from the exit code alone was rejected because
agy exits 0 after a failed turn.

### Codex MCP tool calls (2026-11-29)

A Codex bot called `request_secret`. The tool answered "submitted", but no
card appeared and the turn did not pause. The Codex parser only read
`command_execution` and `agent_message` items and dropped every
`mcp_tool_call` item. So the engine never saw a Codex MCP call, and the
secret request card, which is created from the call event (ADR-0016), was
never created. This was true with and without code mode. The other botbox
tools (team, sandbox access, input requests, memory, broker) run their effect
in the MCP server, so for them only the chat trace was missing.

Codex 0.170 runs MCP tools inside its `exec` code-mode tool (JavaScript such
as `await tools.mcp__botbox_desktop__request_secret({...})`). The session
rollout shows the `exec` call, but `codex exec --json` never does. It reports
one `mcp_tool_call` item for each call the script actually made, with the
same fields as a direct call:

- **Call.** `item.started` becomes `tool_call` with the item `id`, the name
  `mcp__<server>__<tool>` (the same form as Claude and Pi, so the tool-name
  checks apply unchanged) and `arguments` as the tool input. A completion
  without a start still reports the call first. A repeated start for the same
  ID is reported once.
- **Result.** `item.completed` becomes `tool_result`. `status: "failed"` or an
  `error` object marks an error, and the error message is the text. Only text
  blocks of `result.content` are copied. Image data is skipped.
- **Arguments.** They pass through as Codex sent them. A JSON string is not
  decoded into an object, because the MCP server rejected that call.
- **Invalid items.** An `mcp_tool_call` without `id`, `server` or `tool`, or
  with content that is not a block list, is a format failure. Dropping it
  could lose a secret request silently.
- **Other item types.** Each item type decodes only its own fields, so a new
  item type cannot abort the turn.

Reading the `exec` script to find tool calls was rejected. The stream does
not contain it, and the text cannot show whether a call ran: a call behind a
false condition must not create a card. The fixtures
`backend/internal/engine/testdata/codex_mcp_*.jsonl` were recorded from the
pinned CLI against a fake Responses API.
`images/sandbox/tests/codex_exec_mcp_contract.py` (`make test-sandbox-codex`)
checks the same shape for each Codex update.

### Claude image payloads (2026-11-29)

After a host approval, a Claude Code bot resumed, downloaded a photo and
opened it with Read. The turn failed with `engine.stream_format_invalid` at
the tool result. Claude Code 2.1.323 writes that result as one stream-json
record and puts the base64 image in it twice: in
`message.content[].content[].source.data` and in `tool_use_result`, its
structured copy of every tool result. A 457 KB photo made a 1.22 MB record,
over the 1 MiB record cap, so the reader stopped with `ErrLineTooLong`.
Claude Code sends images up to about 500 KB unchanged and re-encodes larger
ones. The approval and `--resume` were not the cause. They only let the
download through.

The Claude reader now drops these payload strings while it reads a record
(`backend/internal/engine/record.go`):

- **Paths.** Every string below the top-level `tool_use_result`, and
  `source.data` in `message.content[]` and `message.content[].content[]`.
  The decoder reads none of them. They become `""`, and their bytes are never
  held in memory.
- **Cap.** The 1 MiB cap still applies to everything else: keys, numbers,
  structure, text, tool input and tool result text. Tool input stays complete
  because the chat trace and secret request cards (ADR-0016) read it.
- **Validation.** Every string is checked for invalid escapes and control
  characters, so the record is valid JSON exactly when the CLI output is. A
  record that ends inside a string is still a format failure.
- **Other CLIs.** Codex, agy and Pi keep the plain record cap.

Raising the cap was rejected. PDF reads and MCP images can be much larger,
and memory per turn would grow with them. Shortening every long string was
rejected because it would cut tool input that secret request cards need.
Skipping oversized records was rejected because it would silently lose tool
results and accept garbage.

The fixture `backend/internal/engine/testdata/claude_resume_image.jsonl.gz`
is a resumed turn recorded from the pinned CLI against a fake Messages API.
It is gzipped. The PNG uses stored deflate blocks with repeating pixels, so it
stays large for Claude Code but small in git.
`images/sandbox/tests/claude_resume_image_contract.py` (`make
test-sandbox-cli`, now part of CI) checks the image paths for each Claude
update. The agent's 8 MiB output cap still stopped turns with about six
such reads. The next section replaces it.

### CLI output limits (2026-11-29)

The agent stopped every CLI turn after 8 MiB of stdout or stderr and
returned "CLI turn interrupted". The worker stored that as
`engine.provider_failed`. Each Claude image Read is one 1.28 MB record, so a
turn that opened about six photos was cut off. The worker no longer keeps
those image bytes, but the agent still counted them.

Two different things need a bound, and one byte count cannot cover both:

- **Kept bytes.** Reply text, tool input and tool result text stay in worker
  memory and are saved in the database. They should keep the old 8 MiB bound.
- **Raw bytes.** The worker does not keep dropped payloads, but it still
  receives and scans every byte. A dropped string has no size limit inside a
  record, so only a raw limit bounds it.

The agent runs as the `bot` user, the same user as the CLI and the bot's
shell. A bot can stop the agent and serve its own, so the worker cannot rely
on a limit that only the agent enforces.

Decision:

- **Record budget.** `engine.Stream` counts the stdout record bytes that reach
  the decoder, after payloads are dropped. Over 8 MiB in one turn
  (`maxTurnRecordBytes`), the turn stops. Codex, agy and Pi drop nothing, so
  for them this is the old limit. Stderr is only drained and does not count.
- **Raw limit.** 64 MiB of stdout and 8 MiB of stderr per turn
  (`bots.MaxCLIStdoutBytes`, `bots.MaxCLIStderrBytes`). That is about 48 image
  reads at the largest size Claude Code passes unchanged. The agent stops the
  CLI process group before it sends a byte over the limit, and returns
  `ResourceExhausted`. The worker counts the received bytes again and cancels
  the call at the same limit, so a replaced agent cannot send more.
- **Failure code.** Each of these stops fails the turn with
  `engine.output_limit_exceeded`. The chat asks for smaller steps, for example
  fewer images per message. The same stop no longer reads as a provider
  failure.

Cost: in tests, 64 MiB through the agent, gRPC and the record reader takes
about 0.3 s. Memory stays bounded by the 1 MiB record cap and the 8 MiB
record budget.

Rejected options:

- **Only a larger raw cap.** A turn could then keep 64 MiB of reply text and
  tool output in memory and in the database.
- **Rate limiting.** It does not bound the total, because a turn may run for
  up to two hours. It slows the image bursts it should allow, and a runaway
  CLI holds its worker slot until the timeout instead of failing at once.
- **Filtering in the agent.** The agent would need the payload paths of every
  CLI, so each CLI format change would need a new sandbox image. It would
  save bandwidth, but the worker cannot trust the result and must parse and
  bound the stream anyway.
- **Only a kept-byte budget.** A bot could then send one endless dropped
  string for the whole turn timeout.

Tests use the recorded image fixture, repeated with new tool IDs
(`enginetest.ClaudeImageReads`), and fake CLIs that only print files: eight
image reads complete through the real agent, gRPC and the worker; endless
image reads stop at the agent limit; endless reply text stops at the record
budget; an agent that ignores the limit is stopped by the worker.

Open: the metered LLM proxy rejects model requests over 8 MiB
(`maxModelBodyBytes`). If Claude Code resends earlier images with each model
request, one conversation can hold only about a dozen full-size images before
the proxy rejects the request. This was not tested here.

## Consequences

- Adding or updating a CLI runner only touches its parser in `backend/internal/engine/` (`stream.go`, `codex.go`, `agy.go`, `pi.go`) and its recorded fixtures in `backend/internal/engine/testdata/`.
- Phase 5 can map `engine.Event` directly to chat streaming messages, approvals, and spend ledger accounting without vendor-specific logic.
