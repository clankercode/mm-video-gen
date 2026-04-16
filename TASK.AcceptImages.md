# TASK: Image-to-Video (I2V) — **implemented** (see README + code)

This file kept the original spec; behavior now lives in the repo as described below.

## Shipped behavior (summary)

| Area | What we built |
|------|-----------------|
| CLI | `mm-video-gen queue [--image path_or_URL] "prompt" ./out.mp4 [--model …]` — loads file or HTTP(S) URL, **normalizes to lossy WebP** (`internal/images`), sends **`first_frame_image_webp_b64`** on enqueue. |
| Socket | Newline JSON; scanner max line **32 MiB** (`internal/socket`). |
| Daemon | Decodes Base64, enforces **20 MiB** cap, stores **`first_frame_image_webp` BLOB** (`internal/db`). |
| Worker | **`data:image/webp;base64,...`** on create; **one PNG retry** on **`base_resp.status_code == 2013`** (`internal/worker`, `internal/images`). **`queueing`** jobs with **no** `minimax_task_id` **re-run `submitJob`** after restart (no bogus poll). |
| API types | `CreateVideoReq.FirstFrameImage` (`internal/api/types.go`). |
| Logging | Create logs **omit** full `first_frame_image` (`internal/api/client.go`). |
| Library choice | **WebP encode:** `github.com/skrashevich/go-webp` (pure Go). Decode: `image.Decode` + std JPEG/PNG/GIF + WebP via same module’s registration (not `golang.org/x/image/webp` only). |

## Original requirements (archived)

<details>
<summary>Pre-implementation spec (collapsed)</summary>

### MiniMax API (reference)

Official I2V docs: [Image-to-Video Task](https://platform.minimax.io/docs/api-reference/video-generation-i2v).

- **`first_frame_image`**: public URL or Base64 data URL.
- **Formats:** JPG, JPEG, PNG, WebP (under 20MB per docs).

### Product rules

- WebP in DB; WebP data URL first; PNG data URL retry on plausible format rejection (**2013**).

### Deferred (still out of scope)

- Chunked / multipart socket beyond the current line limit.
- Daemon-side URL fetch (CLI fetches today).
- Optional strict dimension/aspect validation before enqueue.

</details>

## Acceptance criteria (post-ship checklist)

- [x] `queue --image` local path → WebP in DB → worker sends WebP data URL.
- [x] `queue --image` HTTPS URL → same pipeline.
- [x] PNG retry on **2013** after WebP create rejection.
- [x] T2V without `--image` unchanged.
- [x] Tests: `internal/images`, `internal/db` blob column.
