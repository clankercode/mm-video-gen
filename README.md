# mm-video-gen

MiniMax Hailuo video generation queue manager. A host-resident daemon manages a persistent job queue; agents inside Docker enqueue via CLI over a Unix socket.

## Quick Start

```sh
# Build
make build

# Install binaries + systemd user unit
export MINIMAX_API_KEY='your_key_here'
make install

# Start daemon (writes ~/.config/mm-video-gen/environment for systemd) and enable on login
mm-video-gen daemon start
systemctl --user enable mm-video-gen

# Queue a video (text-to-video)
mm-video-gen queue "A man walks through a forest [Pan left]" ./output/scene1.mp4

# Image-to-video (CLI loads the image, stores WebP in SQLite, sends data URL to MiniMax)
mm-video-gen queue --image ./frame.png "A man walks" ./output/scene1.mp4
mm-video-gen queue --image https://example.com/frame.jpg "A man walks" ./output/scene1.mp4

# Check status
mm-video-gen status <job_id>

# List all jobs
mm-video-gen list

# Wait for completion
mm-video-gen wait <job_id>
```

## Architecture

- **Daemon** (`mm-video-gend`): runs on host, manages SQLite queue, polls MiniMax API, downloads videos, creates symlinks. For **MiniMax-Hailuo-2.3** and **MiniMax-Hailuo-2.3-Fast**, it enforces a **cap of 2 successful submissions per quota window**; the window boundary is **01:05 in a single global IANA zone** (default **Australia/Sydney**, overridable with `MM_VIDEO_GEN_QUOTA_TZ`), not each machine’s local midnight. Jobs over the cap or provider quota signals go to **waiting_for_quota** and return to **pending** after the next window. Use **`mm-video-gen defer-failed {job_id}`** to move a **failed** job into **waiting_for_quota** for the same retry path (see `submission-priority-and-failure.md`).
- **CLI** (`mm-video-gen`): thin client that speaks JSON over Unix socket to daemon; responses are read **byte-by-byte up to 32 MiB** per line (no unbounded buffer while waiting for newline). The output path you pass to `queue` is converted to an **absolute path in the CLI’s working directory** before enqueue, so the daemon’s symlink points at your project tree (not the daemon’s cwd). Optional `--image` for I2V (first frame is normalized to WebP in the DB, then sent as a data URL; PNG retry if the API rejects with invalid-parameters for the WebP payload)
- **Storage**: `~/.local/share/mm-video-gen/`
  - `mm-video-gen.sock` — Unix socket (newline-delimited JSON; single-line requests up to about **32 MiB** so large Base64 image payloads can be enqueued)
  - `mm-video-gen.db` — SQLite job queue (`jobs.first_frame_image_webp` holds **lossy WebP** bytes for I2V jobs, null for T2V-only)
  - `videos/` — downloaded MP4 files
  - `api-log/` — MiniMax request/response logs; **create** logs **omit** the full `first_frame_image` data URL (only a length placeholder) to avoid huge files

## CLI Commands

```
mm-video-gen queue [--image path_or_URL] "prompt" ./output.mp4 [--model MiniMax-Hailuo-2.3]
mm-video-gen status <job_id>
mm-video-gen list [pending|completed|failed|all]  (`pending` = pending, queueing, processing, or **waiting_for_quota** — deferred until the next quota window)
mm-video-gen defer-failed <job_id>
mm-video-gen wait <job_id>
mm-video-gen cancel <job_id>
mm-video-gen daemon start|stop|restart|status
mm-video-gen logs
```

## Image-to-video (`--image`)

- The CLI reads a **local path** or **http(s) URL**, decodes the raster, **re-encodes to WebP** (lossy, quality 80), and sends **`first_frame_image_webp_b64`** (standard Base64) in the enqueue JSON to the daemon.
- The daemon stores raw WebP in **`first_frame_image_webp`** (BLOB). The worker sends **`data:image/webp;base64,...`** to MiniMax; if **`base_resp.status_code` is 2013** (invalid parameters), it **retries once** with **`data:image/png;base64,...`** decoded from that WebP. Jobs stuck in **`queueing`** with no **`minimax_task_id`** (e.g. daemon restart mid-retry) **re-run the create path** instead of polling with a bogus id.
- HTTP(S) image downloads in the CLI are capped at **20 MiB + 1** byte before decode (same order of magnitude as MiniMax’s image limit).
- MiniMax documents input images up to **20 MiB** and formats JPG / JPEG / PNG / WebP; this tool enforces the same byte cap on stored WebP after decode.
- Some Hailuo models are **I2V-oriented**; use `--image` when the provider expects a first frame. Pure T2V works with no `--image`.

## Models

| Model | Description | Default Duration | Default Resolution |
|-------|-------------|-----------------|-------------------|
| `MiniMax-Hailuo-2.3-Fast` | Cheaper/faster (often used with `--image`) | 6s | 768P |
| `MiniMax-Hailuo-2.3` | Higher quality | 6s or 10s | 768P or 1080P |
| `MiniMax-Hailuo-02` | 1080P, 10s | 6s or 10s | 768P or 1080P |

## Environment Variables

| Variable | Default | Description |
|----------|---------|-------------|
| `MINIMAX_API_KEY` | required | MiniMax API key (daemon reads from env; `mm-video-gen daemon start` also writes `~/.config/mm-video-gen/environment` for the user systemd unit) |
| `MM_VIDEO_GEN_SOCKET` | `~/.local/share/mm-video-gen/mm-video-gen.sock` | Unix socket path |
| `MM_VIDEO_GEN_QUOTA_TZ` | `Australia/Sydney` | IANA zone for daily quota window boundaries (01:05 on that clock); same instant worldwide, not the host’s local midnight |

## Docker Integration

Agents in Docker communicate with the host daemon via socket:

```sh
# via host networking
docker run --network=host -e MINIMAX_API_KEY your-image \
  mm-video-gen queue "A man walks" ./out/v.mp4

# I2V: mount the image file into the container (CLI reads the path you pass)
docker run --network=host -e MINIMAX_API_KEY -v /path/on/host/frame.png:/frame.png:ro your-image \
  mm-video-gen queue --image /frame.png "prompt" ./out/v.mp4

# or mount socket volume
docker run -v $HOME/.local/share/mm-video-gen:/sock \
  -e MM_VIDEO_GEN_SOCKET=/sock/mm-video-gen.sock \
  your-image mm-video-gen queue "A man walks" ./out/v.mp4
```

## API Logging

MiniMax API calls are logged under `~/.local/share/mm-video-gen/api-log/`. **POST /v1/video_generation** entries **redact** the `first_frame_image` field (data URL) to a short placeholder so logs stay small; query and download logs are unchanged.

```
api-log/
├── create/    # POST /v1/video_generation
├── query/    # GET /v1/query/video_generation (every poll)
└── download/ # GET /v1/files/retrieve
```

Each file contains:
```json
{
  "timestamp": "2026-04-14T10:30:00Z",
  "method": "POST",
  "endpoint": "/v1/video_generation",
  "request": { ... },
  "response": { ... }
}
```

## Deferred / Future

- [ ] **Callback URL push** — MiniMax supports push callbacks; avoids polling but requires internet-reachable daemon
- [ ] **Quota reporting script** — parse `api-log/` to summarize usage and remaining quota
- [ ] **Webhook notifications** — daemon notifies on job completion (file event, OSC52 clipboard, etc.)
- [ ] **Chunked socket protocol** — if enqueue lines beyond the current scanner limit are needed, add framing instead of raising the line cap further
