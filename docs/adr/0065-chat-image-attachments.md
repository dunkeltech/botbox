<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# ADR-0065: Bidirectional chat image attachments across DMs, groups, threads, and all 5 runners

- **Status:** Accepted
- **Date:** 2026-12-15

## Context

Humans and bots collaborate in private bot direct messages, multi-chats, workspace group chats, and message threads. Previously, chat messages only carried plain/Markdown text, and the group composer displayed an inactive paperclip icon. Users need to upload, paste, or drag-and-drop images so bots can interpret screenshots, diagrams, and mockups directly via multimodal model inputs, while bots also need a way to share generated or captured images from `/home/bot` back into the chat or thread without routing raw binary bytes through LLM tool-call JSON payloads.

## Options considered

1. **Inline base64 in `messages.content` or external object storage (S3/MinIO)**
   - Embedding base64 inside message rows bloats history polling, leaks binary blobs into JSON transcripts, and cannot enforce MIME/size validation independently of message retries.
   - Requiring external object storage adds deployment state and signed-URL infrastructure outside PostgreSQL.

2. **Pass bot-created chat images through LLM tool results as base64**
   - MCP tools returning huge base64 strings consume context tokens and exceed NDJSON stream caps (`maxStreamLineBytes`), whereas `egress-proxy` runs outside the sandbox on the trusted host side and already mediates DB-backed turn tools.

3. **PostgreSQL `bytea` (`chat_attachments`) with draft/turn lifecycle and per-runner native image delivery (chosen)**
   - Stores validated PNG, JPEG, WebP, and GIF images (up to 4 per message/turn, 5 MiB each) directly in PostgreSQL alongside dimensions and SHA-256 metadata.
   - Preserves clean metadata-only `GET .../messages` responses and serves binary images through dedicated authenticated endpoints (`GET .../attachments/{attachmentID}`) with strict security headers.

## Decision

1. **Database & Retention (`00057_chat_attachments.sql`, `internal/chatattachments`)**
   - Added `chat_attachments` scoped by `(workspace_id, conversation_id)` with optional `message_id`, `turn_id`, `uploaded_by_user_id`, and `uploaded_by_bot_id` (enforcing uploader attribution via `check_chat_attachment_uploader()` trigger and preserving attached history on user or bot deletion).
   - Magic-byte verification (`http.DetectContentType` + `image.DecodeConfig` + `golang.org/x/image/webp`) permits only `image/png`, `image/jpeg`, `image/webp`, and `image/gif`, up to `5 MiB` (`MaxAttachmentBytes`) and `4096px` max edge.
   - Human uploads start as drafts (`message_id IS NULL`), expire after 24 hours via `ReapExpiredDraftAttachments`, and are bound atomically within the `POST .../messages` transaction (or deleted on user draft `DELETE`). Image-only messages (`content == ""` with 1–4 `attachmentIds`) are valid.
   - Bot uploads via `attach_chat_image` acquire a row lock on the active running turn (`LockRunningBotTurnForAttachment`) in either DMs or groups, enforce max 4 images per turn, bind on `completed` finalization (`turn_id = NULL`, `message_id = reply.ID`), and are deleted if the turn fails, is interrupted, or exceeds budget.

2. **Runner & Proxy Delivery**
   - Human- or handoff-attached images are staged into `/home/bot/.botbox/attachments/<id>.<ext>` via the agent `StageAttachment` RPC and delivered natively per runner (`PrepareForLLM` downscales copies sent to LLMs to `<= 2048px` and `<= 3.5 MiB` while keeping original database bytes untouched):
     - **claude**: multimodal `user` stream-json blocks (`text` + `image` base64 source).
     - **codex**: `--image=<path>` arguments placed before `resume` and `-`.
     - **pi**: `@<path>` arguments (omitted when an `openai-compatible` endpoint sets `imageInput = false`, while keeping disk paths noted in the prompt).
     - **agy**: staged paths referenced in prompt context.
     - **agy-acp**: multimodal `session/prompt` image blocks when `agentCapabilities.promptCapabilities.image` is advertised.
   - Raised `llmproxy` metered/guardrail request cap `maxModelBodyBytes` from `8 MiB` to `32 MiB` so multi-image base64 requests pass without tripping size limits, while gRPC control calls allow `8 MiB` payloads.
   - Bot sandboxes share `/home/bot` images back via `attach_chat_image` (through the per-bot `egress-proxy` `/chat-attachments` handler for CLI bots, or `computermcp` for `agy-acp`), plus `read_image` for inspected workspace images up to `5 MiB`.

3. **Frontend UI**
   - `DirectMessageComposer`, `GroupMessageComposer`, and `ThreadPanel` support file selection, drag-and-drop, and clipboard paste with amber error alerts, 44 px accessible controls, and draft deletion on removal.
   - `MessageAttachments` fetches binary payloads via `requestBlob` into short-lived object URLs (never bare cookie `<img>` tags or external URLs) and opens a keyboard-accessible modal Lightbox with navigation and download.

## Consequences

- No external blob store is required; backups, workspace/conversation deletions (`ON DELETE CASCADE`), and RBAC remain transactional in PostgreSQL.
- Image data is capped at 5 MiB × 4 per message to keep database bloat bounded and fit within the 32 MiB LLM proxy cap after base64 expansion (~27 MiB worst case).
- SVG, HTML, and spoofed headers are rejected server-side by image decoding and served with `X-Content-Type-Options: nosniff` and `Content-Security-Policy: default-src 'none'; sandbox`.
