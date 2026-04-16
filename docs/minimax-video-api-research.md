# MiniMax video generation API (research notes)

Captured **2026-04-16** from official MiniMax platform documentation for implementing and maintaining `mm-video-gen`.

## End-to-end workflow (authoritative)

Per [Video generation intro](https://platform.minimax.io/docs/api-reference/video-generation-intro), generation is **asynchronous** and uses three steps:

1. **Create** a video generation task (text-to-video, image-to-video, etc.). On success the API returns a **`task_id`** owned by MiniMax.
2. **Query** task status with that **`task_id`**. When status is success, a **`file_id`** is returned for the generated video.
3. **Download** using file management / retrieve with the **`file_id`**.

Implication for clients: the **`task_id` returned from create** is what must be passed to the query endpoint, **not** an application-generated correlation id unless the provider explicitly documents otherwise.

## Query task status

Source: [Query video generation task status](https://platform.minimax.io/docs/api-reference/video-generation-query) (OpenAPI excerpt on platform).

- **Method / URL:** `GET https://api.minimax.io/v1/query/video_generation`
- **Query parameter:** `task_id` (string, required) — “The task ID to query. Only tasks created under the current account can be queried.”
- **Response fields (subset):** `task_id`, `status`, `file_id` (on success), `video_width`, `video_height`, `base_resp` (`status_code`, `status_msg`).
- **Status enum (string):** `Preparing`, `Queueing`, `Processing`, `Success`, `Fail`.
- **Example `task_id` / `file_id`:** numeric strings (e.g. `176843862716480`), not the client’s local job ids.

**Base_resp status codes** (query, non-exhaustive from doc):

| Code | Meaning |
|------|---------|
| 0 | Success |
| 1002 | Rate limit — retry later |
| 1004 | Authentication failed |
| 1026 | Sensitive content in input |
| 1027 | Sensitive content in generated video |

## Base URL

OpenAPI `servers` list **`https://api.minimax.io`** (same as this repo’s `internal/api` client default).

## Auth

`Authorization: Bearer <API_KEY>` per OpenAPI security scheme.

## Further reading

- Documentation index for automated discovery: `https://platform.minimax.io/docs/llms.txt`
- Official MCP (separate product): `https://github.com/MiniMax-AI/MiniMax-MCP`

## Implementation note (this repo)

The daemon stores a **client job id** (`job-<nanoseconds>`) for the CLI and SQLite primary lookup, and persists MiniMax’s **`task_id` from the create response** in `jobs.minimax_task_id` for polling and provider correlation.
