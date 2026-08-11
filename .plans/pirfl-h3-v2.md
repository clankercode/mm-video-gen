# PIRFL: MiniMax H3 / video V2 API support

## Task model

- **Idea**: mm-video-gen only knows v1 Hailuo video APIs (`/v1/video_generation`).
- **Goal**: Support latest MiniMax video gen (MiniMax-H3 via `/v2/video_generation`) end-to-end while keeping Hailuo v1 working.
- **Context**: Official docs 2026 — V2 multimodal `content[]`, statuses `queued|running|succeeded|failed|cancelled`, download via `task.content.url` (no file_id). Duration 4–15s, resolution 768P|2K, ratio required for t2v.

## Plan

1. API types + client for V2 create/query.
2. Model helpers: `MiniMax-H3` duration/resolution/ratio rules; `UsesVideoV2()`.
3. DB: `ratio`, `last_frame_image_webp` columns.
4. Worker: branch H3 → V2 submit/poll/download-from-URL; keep v1 path for Hailuo.
5. CLI/daemon: `--duration`, `--resolution`, `--ratio`, `--last-image`; default video model → `MiniMax-H3`.
6. Quota + dashboard include H3.
7. Docs + tests.
8. Review/fix loop.

## Out of scope (defer)

- Reference-to-video (reference images/videos/audio beyond first/last frame).
- H3-Context-IR and video regeneration endpoints.
- Task list/cancel V2 endpoints (local cancel still works for pending).

## Validation

- `make test`, `make build`
- Unit tests for V2 client create/query decode
- Model helper tests for duration/resolution/ratio
