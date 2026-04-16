# TASK: Implement Image-to-Video (I2V) Support

## Overview

Currently, `mm-video-gen` only supports Text-to-Video (T2V). The MiniMax API supports Image-to-Video (I2V) via `first_frame_image` (public URL or Base64 data URL). Some models (for example `MiniMax-Hailuo-2.3-Fast`) are oriented toward I2V workflows.

This task extends the CLI, Unix-socket protocol, SQLite queue, and worker so jobs can carry a first-frame image through to `POST /v1/video_generation`.

---

## MiniMax API (reference)

Official I2V / video generation docs: [Image-to-Video Task](https://platform.minimax.io/docs/api-reference/video-generation-i2v).

- **`first_frame_image`** (required for I2V): public URL **or** Base64 [data URL](https://developer.mozilla.org/en-US/Web/URI/Reference/Schemes/data) (`data:image/jpeg;base64,...`).
- **Documented formats:** JPG, JPEG, PNG, **WebP** (size under 20MB; short edge greater than 300px; aspect ratio between 2:5 and 5:2).

So **WebP is explicitly supported** by the current OpenAPI description. The fallback below is still required by product policy: if a future endpoint revision, proxy, or undocumented validator rejects WebP, we recover without losing the job.

---

## Requirements

### 1. CLI

- Add **`--image`** with a path or URL argument to the `queue` command (names to match existing flag style).
- **Local file path:** read bytes from disk, decode as an image, then follow the **storage pipeline** below (WebP in DB). When building the request for the daemon, send **WebP** (see transport note).
- **HTTP(S) URL:** fetch the image (CLI-side), then same pipeline as a local file (decode → WebP for DB; see below).
- Preserve existing T2V behavior when `--image` is omitted.

### 2. Storage policy: WebP in SQLite (**new**)

- After the image is loaded (from file or from URL response body), **normalize to WebP** before persisting in the queue:
  - Decode with Go’s `image` + registered decoders (`image/jpeg`, `image/png`, and **`golang.org/x/image/webp`** for WebP input).
  - **Encode to WebP** for the column value (see **Go libraries / research** below). Prefer **lossy WebP** with a sensible default quality (tunable later) to keep row size down; respect MiniMax’s **20MB** ceiling after Base64 expansion.
- Store the **WebP bytes** in SQLite (recommended: **`BLOB`** column `first_frame_image_webp`; alternatively `TEXT` Base64 of WebP only if you want to avoid binary migration friction—document the choice in the implementation PR).
- **Do not** store raw PNG/JPEG megabytes when WebP would shrink the payload, except transiently in memory during conversion.

### 3. API submission: WebP first, PNG fallback (**new**)

- When calling MiniMax, build **`first_frame_image`** as a data URL from the stored WebP bytes, for example a standard data URL whose media type is `image/webp` and whose payload is Base64-encoded WebP bytes.
- **If the API rejects the call** in a way that plausibly indicates an image/format problem (e.g. `base_resp.status_code` **2013** “Invalid input parameters”, or a documented image validation error after you verify empirically), **retry once** by:
  - Decoding the stored WebP from DB,
  - **Re-encoding to PNG** (`image/png` in the standard library),
  - Sending `data:image/png;base64,...`.
- If both attempts fail, mark the job **failed** with a clear `error_msg` (include whether WebP-only, PNG fallback, or both failed).
- Log both attempts in existing API logging (`api-log/`) where practical.

### 4. Daemon and socket

- Accept the image payload from the CLI (WebP bytes or a agreed framing: length-prefixed chunking vs single JSON Base64—**avoid multi‑hundred‑MB JSON lines**; if Base64-in-JSON is kept, document max size and consider chunking or a sidecar file in a later task).
- Persist to the new DB column(s) as part of the job row.

### 5. Worker

- When the job has stored WebP (I2V job), set **`first_frame_image`** on `CreateVideoReq` / JSON body per MiniMax schema.
- Omit the field for pure T2V jobs.
- Implement the **WebP → API → on failure → PNG → API** sequence here (or in a small `internal/images` helper used by the worker).

### 6. Types and API client

- Extend `CreateVideoReq` (or the struct marshaled to `POST /v1/video_generation`) with `first_frame_image` when non-empty.
- Keep request logging redaction policy consistent with prompts (no new secrets in images beyond what the user supplied).

---

## Go libraries / research (WebP)

### Decoding

- **`golang.org/x/image/webp`**: `webp.Decode` / `webp.DecodeConfig` — **official** x/image package, **decode-only** for WebP.
- **`image/jpeg`**, **`image/png`**: standard library decoders for JPEG/PNG inputs.
- Register decoders in `init()` or the conversion package:  
  `_ "golang.org/x/image/webp"` and use `image.Decode` / format-specific decodes as appropriate.

### Encoding (WebP)

- **`golang.org/x/image/webp`**: as of current upstream, **does not ship WebP encoding** (only decode). Proposal [golang/go#45121](https://github.com/golang/go/issues/45121) tracked encoder support; do **not** rely on std/x for encode today.
- Practical options for **encoding WebP** in Go:
  1. **CGO binding to libwebp** (Google’s reference implementation), e.g. **`github.com/chai2010/webp`** — mature, widely used; requires C toolchain and `libwebp` dev headers at build time.
  2. **Pure Go** encoders on pkg.go.dev (evaluate license, maintenance, and test coverage), e.g. community packages such as **`github.com/skrashevich/go-webp`** or **`github.com/deepteams/webp`** — verify current tags, CGO-free claims, and VP8/alpha needs against our images.

**Recommendation for this repo:** start with **one** encoder path—either **CGO + libwebp** (fewer surprises, best compatibility) or **pure Go** (simpler CI) after a quick spike on your target distros. Document the choice in the PR and in `go.mod` comments if CGO is required.

### Encoding (PNG fallback)

- **`image/png`** standard library: `png.Encode` from an `image.Image` (decode WebP in memory → draw to `image.RGBA` if needed for color model → `png.Encode`).

### Tests

- Golden tests: small PNG/JPEG/WebP fixtures → WebP bytes in DB → constructed data URL prefix and Base64 round-trip.
- Unit test: “API returns 2013 on WebP” simulated → PNG retry path invoked once.

---

## Implementation steps (checklist)

1. **`internal/api/types.go`** — Add `FirstFrameImage string \`json:"first_frame_image,omitempty"\`` (or pointer) to the create-request struct used for `POST /v1/video_generation`.
2. **`internal/db`** — Migration: add `first_frame_image_webp` (BLOB, nullable) [or chosen storage]. Extend `Job` model and `InsertJob` / scans / `COALESCE` pattern as needed.
3. **`internal/images` (new)** — `NormalizeToWebP(src io.Reader) ([]byte, error)`, `WebPToPNG(webp []byte) ([]byte, error)` for fallback; centralize decoder registration.
4. **`cmd/cli`** — `--image` flag; local read + HTTP fetch; call normalizer; send WebP to daemon (encoding TBD: Base64 in JSON vs file handoff—pick one and document).
5. **`cmd/daemon`** — Socket handler `enqueue` accepts image field; validate size/dimensions if cheap; store BLOB.
6. **`internal/worker`** — Set `first_frame_image` data URL from DB WebP; implement WebP-then-PNG retry policy.
7. **Docs** — README: I2V usage, size limits, and note that DB holds WebP for space.

---

## Deferred / out of scope (unless pulled in)

- **Chunked / multipart** socket protocol for huge images (only document limits if staying with newline-delimited JSON).
- **Server-side URL fetch** in the daemon (current product choice: CLI fetches URL to avoid daemon egress and consistency issues).
- **Image dimension / aspect validation** before enqueue (optional hard checks vs letting MiniMax reject).

---

## Acceptance criteria

- [ ] `mm-video-gen queue --image ./frame.png "prompt" ./out.mp4` enqueues and completes (or fails with clear MiniMax error) with image in WebP storage.
- [ ] Same with `--image https://...` after successful fetch.
- [ ] DB row contains **WebP** bytes (or documented lossless encoding), not original JPEG/PNG blobs.
- [ ] Worker sends WebP data URL first; on configured failure, **one** PNG retry; failures surfaced in `error_msg` and logs.
- [ ] T2V without `--image` unchanged.
- [ ] Tests cover conversion and fallback helper (mock API second call if needed).
