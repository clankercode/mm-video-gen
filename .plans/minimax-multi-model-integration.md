# MiniMax Multi-Model Integration Plan

## Context

The `mm-video-gen` daemon currently handles MiniMax video generation jobs (Hailuo 2.3 models) with:
- Local SQLite tracking of jobs and submission quota counts
- 5-second poll interval for job status
- A fixed 01:15 AM Sydney-time quota window assumption for daily resets

The `quotas` Rust project already fetches MiniMax quota info from `/v1/api/openplatform/coding_plan/remains`, but `mm-video-gen` maintains independent local tracking.

We need to:
1. Add MiniMax quota API integration with smart dynamic tracking
2. Support additional model families: music-2.5, music-2.6, music-cover, image-01, TTS HD
3. Integrate all models with the existing jobs system

## Decisions

- **Shared jobs table**: All job types (video, music, image, tts) share one `jobs` table with a `job_type` column
- **Independent quota fetching**: `mm-video-gen` calls the MiniMax quota API directly rather than reading the `quotas` cache file
- **Download + symlink**: Music/image/TTS outputs are downloaded and symlinked like videos
- **Phase order**: Phase 1 (quota API) before Phase 2 (music), then subsequent phases for other models
- **Reset detection**: Quota reset is detected from API `end_time` changes, not time-based assumption
- **Local counter superseded**: The existing `submission_quota` table's local counter is kept for backward compatibility but the API-driven `quota_state` table becomes the source of truth for quota decisions
- **API documentation**: See `docs/mm-api.md` for detailed MiniMax API reference

## Phase 1: Quota API Integration

### 1.1 New `internal/quota/api.go` — Quota API Client

**Purpose**: Fetch and parse the MiniMax `/coding_plan/remains` endpoint.

```go
package quota

import (
    "context"
    "net/http"
    "time"
)

type ModelRemain struct {
    ModelName           string
    TotalCount          int64   // 5h window limit
    RemainingCount      int64   // 5h window remaining (API field: "current_interval_usage_count")
    WeeklyTotal         int64   // weekly window limit
    WeeklyRemaining     int64   // weekly window remaining (API field: "current_weekly_usage_count")
    StartTime           int64   // 5h window start (epoch ms)
    EndTime             int64   // 5h window end (epoch ms)
    WeeklyStartTime     int64
    WeeklyEndTime       int64
}

type QuotaAPIResponse struct {
    ModelRemains []ModelRemain
}

func (c *Client) FetchQuota(ctx context.Context) (*QuotaAPIResponse, error)
```

- Calls `GET https://api.minimax.io/v1/api/openplatform/coding_plan/remains`
- Bearer token auth (same `MINIMAX_API_KEY`)
- Returns parsed `ModelRemain` for each model including music/image/TTS variants
- **IMPORTANT**: The API field `current_interval_usage_count` actually contains the REMAINING count, not used. This is the same quirk documented in the quotas Rust project.

### 1.2 New `internal/quota/tracker.go` — Dynamic Quota Tracking

**Purpose**: Track quota state across restarts and implement smart polling.

```go
type Tracker struct {
    db        *db.DB
    http      *http.Client
    apiKey    string
    lastFetch time.Time
    state     map[string]*ModelQuotaState
}

type ModelQuotaState struct {
    Model              string
    Period5hUsed       int64
    Period5hLimit      int64
    Period5hResetAt    time.Time
    PeriodWkUsed       int64
    PeriodWkLimit      int64
    PeriodWkResetAt    time.Time
    LastFetched        time.Time
}
```

**Smart Polling**:
- `ShouldRefresh() bool`: returns true if:
  - Last fetch > 1 hour ago AND (jobs pending in queue OR explicitly requested)
  - Last fetch > 5 minutes ago AND jobs are pending/submitting
- Never refresh more than once per 5 minutes unless jobs are active
- Exposed via `CheckQuota(model string) (allowed bool, remaining int64)`

**Reset Detection**:
- Compare `end_time` from API vs stored `Period5hResetAt`
- If changed: we've crossed a window boundary → promote waiting jobs
- Persist state in `quota_state` table

### 1.3 Database: Quota State Table

**New table** `quota_state` (mirrors API response, used for reset detection):

```sql
CREATE TABLE quota_state (
    model              TEXT PRIMARY KEY,
    period_5h_used     INTEGER NOT NULL DEFAULT 0,
    period_5h_limit    INTEGER NOT NULL DEFAULT 0,
    period_5h_reset_at DATETIME,
    period_wk_used    INTEGER NOT NULL DEFAULT 0,
    period_wk_limit   INTEGER NOT NULL DEFAULT 0,
    period_wk_reset_at DATETIME,
    last_fetched      DATETIME
);
```

**Relationship with existing `submission_quota` table**:
- `submission_quota`: Local counter incremented on each successful API submission call (per-model per-day)
- `quota_state`: API-reported quota state (per-model, updated on each quota API fetch)
- On quota decision: Use `quota_state` (API data) as source of truth. `submission_quota` continues to be incremented but is no longer used for enforcement decisions.
- Both tables together enable reconciliation and history if needed.

**DB migration function** (in `db.go`, following existing `ensureXxxColumn` pattern):

```go
func (db *DB) ensureQuotaStateTable() error {
    _, err := db.Exec(`
    CREATE TABLE IF NOT EXISTS quota_state (
        model              TEXT PRIMARY KEY,
        period_5h_used     INTEGER NOT NULL DEFAULT 0,
        period_5h_limit    INTEGER NOT NULL DEFAULT 0,
        period_5h_reset_at DATETIME,
        period_wk_used     INTEGER NOT NULL DEFAULT 0,
        period_wk_limit    INTEGER NOT NULL DEFAULT 0,
        period_wk_reset_at DATETIME,
        last_fetched       DATETIME
    )`)
    return err
}
```

### 1.4 Update `internal/quota/quota.go`

```go
// ModelHasDailyCap returns true for all models with submission limits.
func ModelHasDailyCap(model string) bool {
    switch model {
    case "MiniMax-Hailuo-2.3", "MiniMax-Hailuo-2.3-Fast",
         "music-2.5", "music-2.6", "music-cover",
         "image-01", "tts-01-hd":
        return true
    default:
        return false
    }
}

// IsAPISubmissionQuotaExhausted classifies MiniMax status codes for quota deferral.
func IsAPISubmissionQuotaExhausted(statusCode int, statusMsg string) bool {
    switch statusCode {
    case 1002, // rate limit
         1008, // insufficient balance
         2056: // usage limit exceeded
        return true
    }
    // Existing string matching...
}
```

### 1.5 Update `internal/worker/worker.go`

**New worker field**:
```go
type Worker struct {
    client       *api.Client
    db           *db.DB
    quotaTracker *quota.Tracker
}
```

**Initialize in `New`**:
```go
func New(client *api.Client, database *db.DB) *Worker {
    return &Worker{
        client:       client,
        db:           database,
        quotaTracker: quota.NewTracker(database, apiKey),
    }
}
```

**Changes to `submitJob`**:
```go
func (w *Worker) submitJob(ctx context.Context, job *db.Job) {
    // Check API quota before submitting (Phase 1: uses tracker, not local counter)
    if quota.ModelHasDailyCap(job.Model) {
        allowed, remaining := w.quotaTracker.CheckQuota(job.Model)
        if !allowed {
            msg := fmt.Sprintf("quota exhausted (%s), API reports %d remaining", job.Model, remaining)
            if err := w.db.UpdateJobWaitingForQuota(job.TaskID, msg); err != nil {
                log.Printf("mark job %s waiting_for_quota: %v", job.TaskID, err)
            }
            return
        }
    }
    // ... rest of existing submission logic ...
    // Note: IncrementSubmissionCount is still called (preserves history) but
    // tracker.CheckQuota() from API is now authoritative for quota decisions.
}
```

**Changes to `Run`**:
- On each tick: call `quotaTracker.CheckAndUpdate()` which:
  - Refreshes if `ShouldRefresh()` is true
  - Detects reset transitions → calls `db.PromoteWaitingJobsToPending()` for affected models

---

## Phase 2: Music-2.5 and Music-2.6 Support

### 2.1 Update `internal/api/types.go`

```go
type MusicModel string

const (
    ModelMusic25 MusicModel = "music-2.5"
    ModelMusic26 MusicModel = "music-2.6"
)

type CreateMusicReq struct {
    Model    MusicModel `json:"model"`
    Prompt   string     `json:"prompt"`
    Callback string     `json:"callback_url,omitempty"`
}

type CreateMusicResp struct {
    TaskID   string   `json:"task_id"`
    BaseResp BaseResp `json:"base_resp"`
}

type QueryMusicResp struct {
    TaskID      string          `json:"task_id"`
    Status      MusicTaskStatus `json:"status"`
    FileID      string          `json:"file_id,omitempty"`
    AudioFormat string          `json:"audio_format,omitempty"`
    BaseResp    QueryBaseResp   `json:"base_resp"`
}

type MusicTaskStatus string

const (
    MusicStatusQueueing   MusicTaskStatus = "Queueing"
    MusicStatusProcessing MusicTaskStatus = "Processing"
    MusicStatusSuccess    MusicTaskStatus = "Success"
    MusicStatusFail       MusicTaskStatus = "Fail"
)
```

### 2.2 Update `internal/api/client.go`

```go
func (c *Client) CreateMusicGeneration(ctx context.Context, req CreateMusicReq) (*CreateMusicResp, error) {
    body, err := json.Marshal(req)
    if err != nil {
        return nil, fmt.Errorf("marshal create req: %w", err)
    }
    httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
        c.BaseURL+"/v1/music_generation", bytes.NewReader(body))
    if err != nil {
        return nil, fmt.Errorf("create request: %w", err)
    }
    httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
    httpReq.Header.Set("Content-Type", "application/json")
    // ... execute, log, return ...
}

func (c *Client) QueryMusicGeneration(ctx context.Context, taskID string) (*QueryMusicResp, error) {
    endpoint := fmt.Sprintf("/v1/query/music_generation?task_id=%s", url.QueryEscape(taskID))
    httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+endpoint, nil)
    if err != nil {
        return nil, fmt.Errorf("create request: %w", err)
    }
    httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
    // ... execute, log, return ...
}
```

### 2.3 Update `internal/db/models.go`

```go
type JobType string

const (
    JobTypeVideo JobType = "video"
    JobTypeMusic JobType = "music"
    JobTypeImage JobType = "image"
    JobTypeTTS   JobType = "tts"
)

type Job struct {
    // ... existing fields (id through expires_at) ...
    JobType     JobType `json:"job_type"`
    AudioFormat string  `json:"audio_format,omitempty"` // e.g., "mp3", "wav"
}
```

### 2.4 Database Migration

Follow existing `ensureXxxColumn` pattern in `db.go`:

```go
func (db *DB) ensureJobTypeColumn() error {
    var n int
    err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('jobs') WHERE name = 'job_type'`).Scan(&n)
    if err != nil {
        return fmt.Errorf("pragma jobs: %w", err)
    }
    if n > 0 {
        return nil
    }
    if _, err := db.Exec(`ALTER TABLE jobs ADD COLUMN job_type TEXT NOT NULL DEFAULT 'video'`); err != nil {
        return fmt.Errorf("add job_type: %w", err)
    }
    return nil
}

func (db *DB) ensureAudioFormatColumn() error {
    var n int
    err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('jobs') WHERE name = 'audio_format'`).Scan(&n)
    if err != nil {
        return fmt.Errorf("pragma jobs: %w", err)
    }
    if n > 0 {
        return nil
    }
    if _, err := db.Exec(`ALTER TABLE jobs ADD COLUMN audio_format TEXT`); err != nil {
        return fmt.Errorf("add audio_format: %w", err)
    }
    return nil
}
```

**All DB scan functions must be updated** to include new columns:
- `GetJobByTaskID()`: add `job_type`, `audio_format` to SELECT and Scan
- `GetJobByID()`: same
- `GetIncompleteJobs()`: same
- `GetJobsIncompleteDesc()`: same
- `GetJobsByStatus()`: same
- `GetAllJobs()`: same
- `scanJobs()`: same

**`InsertJob()` must be updated** to include new columns.

### 2.5 New DB Method for Music File Ready

```go
func (db *DB) UpdateJobFileReadyMusic(taskID, fileID, audioFormat string) error {
    _, err := db.Exec(
        `UPDATE jobs SET file_id = ?, audio_format = ?, updated_at = ? WHERE task_id = ?`,
        fileID, audioFormat, time.Now().UTC(), taskID,
    )
    return err
}
```

### 2.6 Update `internal/worker/worker.go`

**Restructure `processJob` to dispatch by job type**:

```go
func (w *Worker) processJob(ctx context.Context, job *db.Job) {
    switch job.Status {
    case db.StatusPending, db.StatusWaitingForQuota:
        w.submitJobByType(ctx, job)
    case db.StatusQueueing:
        if job.MinimaxTaskID == "" {
            w.submitJobByType(ctx, job)
        } else {
            w.pollJobByType(ctx, job)
        }
    case db.StatusProcessing:
        if job.FileID != "" {
            w.downloadByType(ctx, job)
        } else {
            w.pollJobByType(ctx, job)
        }
    }
}

func (w *Worker) submitJobByType(ctx context.Context, job *db.Job) {
    switch job.JobType {
    case db.JobTypeVideo:
        w.submitVideoJob(ctx, job)
    case db.JobTypeMusic:
        w.submitMusicJob(ctx, job)
    default:
        log.Printf("unsupported job type %s for job %s", job.JobType, job.TaskID)
    }
}

func (w *Worker) pollJobByType(ctx context.Context, job *db.Job) {
    switch job.JobType {
    case db.JobTypeVideo:
        w.pollVideoJob(ctx, job)
    case db.JobTypeMusic:
        w.pollMusicJob(ctx, job)
    default:
        log.Printf("unsupported job type %s for job %s", job.JobType, job.TaskID)
    }
}

func (w *Worker) downloadByType(ctx context.Context, job *db.Job) {
    switch job.JobType {
    case db.JobTypeVideo:
        w.downloadAndSymlinkVideo(ctx, job, job.FileID)
    case db.JobTypeMusic:
        w.downloadAndSymlinkMusic(ctx, job, job.FileID)
    default:
        log.Printf("unsupported job type %s for job %s", job.JobType, job.TaskID)
    }
}
```

**Rename existing functions** for clarity:
- `downloadAndSymlink` → `downloadAndSymlinkVideo`

**New music functions**:

```go
func (w *Worker) submitMusicJob(ctx context.Context, job *db.Job) {
    // Similar to submitVideoJob but calls api.CreateMusicGeneration
    // Sets job.MinimaxTaskID on success
    // Handles quota exhaustion codes same as video
}

func (w *Worker) pollMusicJob(ctx context.Context, job *db.Job) {
    // Similar to pollVideoJob but calls api.QueryMusicGeneration
    // On Success: calls db.UpdateJobFileReadyMusic(taskID, resp.FileID, resp.AudioFormat)
    // Then calls downloadAndSymlinkMusic
}

func (w *Worker) downloadAndSymlinkMusic(ctx context.Context, job *db.Job, fileID string) {
    fid, err := strconv.ParseInt(fileID, 10, 64)
    if err != nil {
        // handle error
        return
    }
    dlResp, err := w.client.RetrieveFile(ctx, fid)
    // ... error handling ...
    // Determine extension from audioFormat (default "mp3")
    ext := job.AudioFormat
    if ext == "" {
        ext = "mp3"
    }
    musicDir := os.ExpandEnv("$HOME/.local/share/mm-video-gen/music")
    os.MkdirAll(musicDir, 0755)
    musicPath := filepath.Join(musicDir, job.TaskID+"."+ext)
    // Download to musicPath
    // Create symlink at job.SymlinkPath
    // Mark completed
}
```

### 2.7 Update `cmd/daemon/main.go`

```go
func handleEnqueue(database *db.DB, req map[string]interface{}) map[string]interface{} {
    prompt, _ := req["prompt"].(string)
    if prompt == "" {
        return map[string]interface{}{"cmd": "error", "msg": "prompt is required"}
    }
    symlinkPath, _ := req["symlink_path"].(string)
    if symlinkPath == "" {
        return map[string]interface{}{"cmd": "error", "msg": "symlink_path is required"}
    }
    if !filepath.IsAbs(symlinkPath) {
        return map[string]interface{}{"cmd": "error", "msg": "symlink_path must be absolute"}
    }
    model, _ := req["model"].(string)
    jobType, _ := req["job_type"].(string)
    if jobType == "" {
        jobType = "video"
    }

    // Validate model for job type
    switch db.JobType(jobType) {
    case db.JobTypeVideo:
        if model == "" {
            model = string(api.ModelHailuo23Fast)
        }
    case db.JobTypeMusic:
        if model != string(api.ModelMusic25) && model != string(api.ModelMusic26) {
            log.Printf("model %q not recognized for music, defaulting to music-2.5", model)
            model = string(api.ModelMusic25)
        }
    default:
        return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("unsupported job_type: %s", jobType)}
    }

    job := &db.Job{
        TaskID:      fmt.Sprintf("job-%d", time.Now().UnixNano()),
        Prompt:      prompt,
        Model:       model,
        JobType:     db.JobType(jobType),
        Duration:    6,
        Resolution:  "768P",
        SymlinkPath: symlinkPath,
        Status:      db.StatusPending,
    }
    // ... rest of insert logic ...
}
```

---

## Phase 3: Music-Cover, Image-01, TTS HD

Same pattern as Phase 2 for each model family:

| Model | API Endpoint | Output | Notes |
|-------|-------------|--------|-------|
| `music-cover` | `POST /v1/music_generation` | Audio file | Uses `model: "music-cover"` in request |
| `image-01` | `POST /v1/image_generation` | Image file | `response_format: "base64"` returns image data inline |
| `tts-01-hd` | `POST /v1/t2a_async_v2` | Audio file | Async TTS, query via `/v1/t2a_async_v2?task_id=...` |

**API Reference**: Full details in `docs/mm-api.md`

Each model family requires:
1. Types in `api/types.go`
2. Client methods in `api/client.go`
3. DB model additions if new fields needed (e.g., `image_format` for image jobs)
4. Worker handler additions
5. Daemon enqueue support

---

## File Changes Summary

| File | Change Type | Description |
|------|-------------|-------------|
| `internal/quota/api.go` | **NEW** | Quota API client |
| `internal/quota/tracker.go` | **NEW** | Dynamic quota tracking |
| `internal/quota/quota.go` | MODIFY | Extend `ModelHasDailyCap`, error codes |
| `internal/api/types.go` | MODIFY | Add music types, `JobType`, `MusicModel` |
| `internal/api/client.go` | MODIFY | Add `CreateMusicGeneration`, `QueryMusicGeneration` |
| `internal/db/models.go` | MODIFY | Add `JobType`, `AudioFormat` fields |
| `internal/db/db.go` | MODIFY | Add `ensureQuotaStateTable()`, `ensureJobTypeColumn()`, `ensureAudioFormatColumn()`, `UpdateJobFileReadyMusic()`, update all scan functions and `InsertJob` |
| `internal/worker/worker.go` | MODIFY | Rename `downloadAndSymlink`→`downloadAndSymlinkVideo`, restructure `processJob` dispatch, add music handlers |
| `cmd/daemon/main.go` | MODIFY | Accept `job_type` in enqueue, validate model per type |
| `.plans/this_file.md` | PLAN | This document |

---

## Verification

1. **Compile check**: `go build ./...`
2. **Unit tests**: `go test ./internal/quota/...` (new tests for tracker)
3. **Manual test**:
   - Start daemon with `MINIMAX_API_KEY` set
   - Enqueue a music job via socket: `{"cmd": "enqueue", "prompt": "test", "model": "music-2.5", "symlink_path": "/tmp/test.mp3", "job_type": "music"}`
   - Verify job progresses through pending → queueing → processing → completed
   - Verify quota is tracked in `quota_state` table
