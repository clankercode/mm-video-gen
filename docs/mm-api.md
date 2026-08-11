# MiniMax API Reference

**Base URL**: `https://api.minimax.io`
**Auth**: `Authorization: Bearer {API_KEY}`
**Docs**: https://platform.minimax.io/docs/api-reference

---

## Quota / Usage API

### GET /v1/api/openplatform/coding_plan/remains

Returns quota/usage information for all models.

**Response**:
```json
{
  "base_resp": {"status_code": 0, "status_msg": "success"},
  "model_remains": [{
    "model_name": "MiniMax-M2.7",
    "start_time": 1712937600000,
    "end_time": 1712955600000,
    "current_interval_total_count": 200,
    "current_interval_usage_count": 187,
    "current_weekly_total_count": 1000,
    "current_weekly_usage_count": 850,
    "weekly_end_time": 1713542400000,
    "weekly_start_time": 1712937600000
  }]
}
```

**IMPORTANT**: `current_interval_usage_count` contains the REMAINING count, not the used count. Same quirk for `current_weekly_usage_count`. The API naming is inverted.

---

## Video Generation

MiniMax currently exposes two video APIs. This project supports both.

### V2 — MiniMax-H3 (default)

**Create**: `POST /v2/video_generation`  
**Query**: `GET /v2/query/video_generation/{task_id}`

Multimodal `content[]` input (text / image_url / video_url / audio_url).

**Request (text-to-video)**:
```json
{
  "model": "MiniMax-H3",
  "content": [{"type": "text", "text": "..."}],
  "duration": 5,
  "resolution": "768P",
  "ratio": "16:9"
}
```

**Request (image-to-video first frame)**:
```json
{
  "model": "MiniMax-H3",
  "content": [
    {"type": "text", "text": "..."},
    {"type": "image_url", "image_url": {"url": "data:image/webp;base64,..."}, "role": "first_frame"}
  ],
  "duration": 5,
  "resolution": "2K",
  "ratio": "adaptive"
}
```

**Create response**: `{ "task_id": "..." }`  
**Query statuses**: `queued`, `running`, `succeeded`, `failed`, `cancelled`  
On success, download from `task.content.url` (no separate file_id retrieve step).

**Constraints (H3)**:
- Duration: 4–15 seconds
- Resolution: `768P`, `2K`
- Ratio (t2v required, not adaptive): `21:9`, `16:9`, `4:3`, `1:1`, `3:4`, `9:16`
- I2V ratio is always `adaptive`

### V1 — Hailuo / T2V (legacy)

### POST /v1/video_generation

Create a video generation task.

**Request**:
```json
{
  "model": "MiniMax-Hailuo-2.3-Fast",
  "prompt": "...",
  "first_frame_image": "data:image/webp;base64,...",
  "duration": 6,
  "resolution": "768P"
}
```

**Models**: `MiniMax-Hailuo-2.3`, `MiniMax-Hailuo-2.3-Fast`, `MiniMax-Hailuo-02`, `T2V-01`, `T2V-01-Director`

**Response**:
```json
{
  "task_id": "...",
  "base_resp": {"status_code": 0, "status_msg": "success"}
}
```

### GET /v1/query/video_generation?task_id={task_id}

Query video task status.

**Response**:
```json
{
  "task_id": "...",
  "status": "Success",
  "file_id": "12345",
  "video_width": 768,
  "video_height": 512,
  "base_resp": {"status_code": 0, "status_msg": "success"}
}
```

**Statuses**: `Preparing`, `Queueing`, `Processing`, `Success`, `Fail`

### GET /v1/files/retrieve?file_id={file_id}

Download a generated file (video, audio, image) — used by V1 video and async audio paths.

---

## Music Generation

### POST /v1/music_generation

**Models**:
- `music-2.6` (recommended) - Text-to-music with lyrics
- `music-cover` - Cover from reference audio
- `music-2.6-free`, `music-cover-free` - Free tier

**Request**:
```json
{
  "model": "music-2.6",
  "prompt": "Pop, melancholic, perfect for a rainy night",
  "lyrics": "[Verse]\nStreetlights flicker...\n[Chorus]\n...",
  "audio_setting": {
    "sample_rate": 44100,
    "bitrate": 256000,
    "format": "mp3"
  },
  "output_format": "hex",
  "is_instrumental": false
}
```

**Response**:
```json
{
  "data": {
    "audio": "hex-encoded...",
    "status": 2
  },
  "task_id": "...",
  "extra_info": {
    "music_duration": 25364,
    "music_sample_rate": 44100,
    "music_channel": 2,
    "bitrate": 256000,
    "music_size": 813651
  },
  "base_resp": {"status_code": 0, "status_msg": "success"}
}
```

**Status codes**: 1 = In progress, 2 = Completed

**For music-cover model**, also supports:
- `audio_url` or `audio_base64`: reference audio (6s-6min, max 50MB)
- `cover_feature_id`: from Music Cover Preprocess API

### Query Music Task Status

Music tasks are synchronous when `output_format: "hex"` (returns audio directly).
For async or streaming, use the query endpoint pattern: `/v1/query/music_generation?task_id=...`

---

## Image Generation

### POST /v1/image_generation

**Model**: `image-01`

**Request**:
```json
{
  "model": "image-01",
  "prompt": "men Dressing in white t shirt, full-body...",
  "aspect_ratio": "16:9",
  "response_format": "base64"
}
```

**Aspect ratios**: `1:1`, `16:9`, `9:16`, `4:3`, `3:4`
**Response formats**: `base64`, `url`

**Response**:
```json
{
  "data": {
    "image_base64": ["base64encoded..."]
  },
  "base_resp": {"status_code": 0, "status_msg": "success"}
}
```

---

## Text-to-Speech

### POST /v1/t2a_v2 (sync — used by this project)

Synchronous TTS. Returns hex-encoded audio inline.

**Models**: `speech-2.8-hd`, `speech-2.8-turbo`, `speech-2.6-hd`, `speech-2.6-turbo`, `speech-02-hd`, `speech-02-turbo`, `speech-01-hd`, `speech-01-turbo`

**Request**:
```json
{
  "model": "speech-2.8-hd",
  "text": "Hello world, this is a test.",
  "voice_setting": {
    "voice_id": "Elegant_Man",
    "speed": 1,
    "vol": 1,
    "pitch": 0
  },
  "audio_setting": {
    "sample_rate": 32000,
    "bitrate": 128000,
    "format": "mp3",
    "channel": 1
  }
}
```

**Response**:
```json
{
  "data": {
    "audio": "hex-encoded..."
  },
  "base_resp": {"status_code": 0, "status_msg": "success"}
}
```

### POST /v1/t2a_async_v2 (async — long text)

Create async TTS task for long text (up to 1M characters).

**Response**:
```json
{
  "task_id": "95157322514444",
  "file_id": 95157322514444,
  "usage_characters": 101,
  "base_resp": {"status_code": 0, "status_msg": "success"}
}
```

### Query TTS Task: GET /v1/query/t2a_async_query_v2?task_id={task_id}

Use `file_id` with `/v1/files/retrieve?file_id=...` to download when complete.

---

## Common Status Codes

| Code | Meaning |
|------|---------|
| 0 | Success |
| 1002 | Rate limit |
| 1004 | Authentication failed |
| 1008 | Insufficient balance |
| 1026 | Content flagged |
| 2013 | Invalid parameters |
| 2049 | Invalid API key |
| 2056 | Usage limit exceeded |

---

## File Management

### GET /v1/files/retrieve?file_id={file_id}

Download any generated file. Returns:
```json
{
  "file": {
    "file_id": 12345,
    "bytes": 1234567,
    "created_at": 1234567890,
    "filename": "video.mp4",
    "purpose": "video-generation",
    "download_url": "https://..."
  },
  "base_resp": {"status_code": 0, "status_msg": "success"}
}
```

**Note**: Video download URLs expire in 24 hours. Audio from TTS async expires in 9 hours (32,400 seconds).
