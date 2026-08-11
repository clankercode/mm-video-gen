# MiniMax video generation API (research notes)

Captured **2026-08-11** from official MiniMax platform documentation for implementing and maintaining `mm-video-gen`.

Sources: [llms.txt](https://platform.minimax.io/docs/llms.txt), [Video Generation guide](https://platform.minimax.io/docs/guides/video-generation.md), [V2 OpenAPI](https://platform.minimax.io/docs/api-reference/video/generation/api/v2-video-generation.json).

## Two API generations

### V2 — MiniMax-H3 (current default in this repo)

Async multimodal video generation:

1. **Create** `POST /v2/video_generation` → `task_id`
2. **Query** `GET /v2/query/video_generation/{task_id}` → `task.status`, on success `task.content.url`
3. **Download** from `content.url` directly (no `/v1/files/retrieve`)

Statuses: `queued`, `running`, `succeeded`, `failed`, `cancelled`.

Model: `MiniMax-H3` only (enum in OpenAPI).

Request body:

- `model`, `content[]`, `resolution` (`768P`|`2K`), `duration` (4–15 int) required
- `ratio`: t2v required non-`adaptive` (`21:9`|`16:9`|`4:3`|`1:1`|`3:4`|`9:16`); i2v always treated as `adaptive`
- `content` items: `type` = `text`|`image_url`|`video_url`|`audio_url`; roles `first_frame`|`last_frame`|`reference_*`
- Every request needs one non-empty `text` item

Create response is `{ "task_id": "..." }` (HTTP errors use OAI-style bodies, not v1 `base_resp`).

Also available (not implemented in mm-video-gen yet): H3-Context-IR, video regeneration 768P→2K, list/delete tasks, reference-to-video with video/audio refs.

### V1 — Hailuo / T2V (still supported)

1. **Create** `POST /v1/video_generation` → `task_id` + `base_resp`
2. **Query** `GET /v1/query/video_generation?task_id=` → statuses `Preparing`|`Queueing`|`Processing`|`Success`|`Fail` + `file_id`
3. **Retrieve** `GET /v1/files/retrieve?file_id=` → `download_url`

Models: `MiniMax-Hailuo-2.3`, `MiniMax-Hailuo-2.3-Fast`, `MiniMax-Hailuo-02`, `T2V-01`, `T2V-01-Director`.

I2V via `first_frame_image` data URL or public URL.

## Base URL / auth

- Base: `https://api.minimax.io`
- Auth: `Authorization: Bearer <key>`

## Implementation note (this repo)

- Client job id: `job-<nanoseconds>` in SQLite `jobs.task_id`
- Provider id: `jobs.minimax_task_id`
- H3 default model; routed by `VideoModel.UsesVideoV2()`
- I2V: CLI WebP → DB `first_frame_image_webp` / `last_frame_image_webp` → worker data URLs
- V2 success stores download URL in `jobs.file_id` for resume; v1 stores numeric file id
- V1 create logs redact first-frame data URLs; V2 create logs redact data URLs in `content[]`
