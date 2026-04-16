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

- **Daemon** (`mm-video-gend`): runs on host, manages SQLite queue, polls MiniMax API, downloads videos, creates symlinks
- **CLI** (`mm-video-gen`): thin client that speaks JSON over Unix socket to daemon; optional `--image` for I2V (first frame is normalized to WebP in the DB, then sent as a data URL; PNG retry if the API rejects with invalid-parameters for the WebP payload)
- **Storage**: `~/.local/share/mm-video-gen/`
  - `mm-video-gen.sock` — Unix socket
  - `mm-video-gen.db` — SQLite job queue
  - `videos/` — downloaded MP4 files
  - `api-log/` — full API request/response logs (every call, every detail)

## CLI Commands

```
mm-video-gen queue [--image path_or_URL] "prompt" ./output.mp4 [--model MiniMax-Hailuo-2.3]
mm-video-gen status <job_id>
mm-video-gen list [pending|completed|failed|all]  (`pending` = any of pending, queueing, or processing)
mm-video-gen wait <job_id>
mm-video-gen cancel <job_id>
mm-video-gen daemon start|stop|restart|status
mm-video-gen logs
```

## Models

| Model | Description | Default Duration | Default Resolution |
|-------|-------------|-----------------|-------------------|
| `MiniMax-Hailuo-2.3-Fast` | Cheaper/faster | 6s | 768P |
| `MiniMax-Hailuo-2.3` | Higher quality | 6s or 10s | 768P or 1080P |
| `MiniMax-Hailuo-02` | 1080P, 10s | 6s or 10s | 768P or 1080P |

## Environment Variables

| Variable | Default | Description |
|----------|---------|-------------|
| `MINIMAX_API_KEY` | required | MiniMax API key (daemon reads from env; `mm-video-gen daemon start` also writes `~/.config/mm-video-gen/environment` for the user systemd unit) |
| `MM_VIDEO_GEN_SOCKET` | `~/.local/share/mm-video-gen/mm-video-gen.sock` | Unix socket path |

## Docker Integration

Agents in Docker communicate with the host daemon via socket:

```sh
# via host networking
docker run --network=host -e MINIMAX_API_KEY your-image \
  mm-video-gen queue "A man walks" ./out/v.mp4

# or mount socket volume
docker run -v $HOME/.local/share/mm-video-gen:/sock \
  -e MM_VIDEO_GEN_SOCKET=/sock/mm-video-gen.sock \
  your-image mm-video-gen queue "A man walks" ./out/v.mp4
```

## API Logging

Every MiniMax API call is logged in full to `~/.local/share/mm-video-gen/api-log/`:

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
- [ ] **Image-to-video** — same infrastructure, different `model` + `image_url` field
- [ ] **Quota reporting script** — parse `api-log/` to summarize usage and remaining quota
- [ ] **Webhook notifications** — daemon notifies on job completion (file event, OSC52 clipboard, etc.)
