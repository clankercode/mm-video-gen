package worker

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/art-experiments/mm-video-gen/internal/api"
	"github.com/art-experiments/mm-video-gen/internal/db"
	"github.com/art-experiments/mm-video-gen/internal/images"
	"github.com/art-experiments/mm-video-gen/internal/quota"
)

const InterCallSleep = 12 * time.Second

type Worker struct {
	client       *api.Client
	db           *db.DB
	quotaTracker *quota.Tracker
}

func New(client *api.Client, database *db.DB, apiKey string) *Worker {
	w := &Worker{client: client, db: database}
	w.quotaTracker = quota.NewTracker(database, apiKey)
	if err := w.quotaTracker.LoadState(); err != nil {
		log.Printf("load quota state: %v", err)
	}
	return w
}

func (w *Worker) Run(ctx context.Context) error {
	if _, err := w.db.ExpireOldJobs(); err != nil {
		log.Printf("expire old jobs: %v", err)
	}
	if err := w.db.RunQuotaPeriodMaintenance(quota.PeriodKey(time.Now())); err != nil {
		log.Printf("quota period maintenance: %v", err)
	}

	jobs, err := w.db.GetIncompleteJobs()
	if err != nil {
		return fmt.Errorf("get incomplete jobs: %w", err)
	}

	if len(jobs) > 0 {
		log.Printf("resuming %d incomplete job(s)", len(jobs))
		for _, j := range jobs {
			w.processJob(ctx, j)
		}
	}

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			w.db.ExpireOldJobs()
			if err := w.db.RunQuotaPeriodMaintenance(quota.PeriodKey(time.Now())); err != nil {
				log.Printf("quota period maintenance: %v", err)
			}
			if err := w.quotaTracker.CheckAndUpdate(ctx); err != nil {
				log.Printf("quota tracker update: %v", err)
			}
			jobs, err := w.db.GetIncompleteJobs()
			if err != nil {
				log.Printf("get incomplete jobs: %v", err)
				continue
			}
			for _, j := range jobs {
				w.processJob(ctx, j)
			}
		}
	}
}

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
		// V2 CDN URLs expire; always re-query for a fresh content.url when we
		// have a provider task id. v1 keeps using stored numeric file_id.
		if api.VideoModel(job.Model).UsesVideoV2() && job.MinimaxTaskID != "" {
			w.pollVideoV2Job(ctx, job)
		} else if job.FileID != "" {
			w.downloadByType(ctx, job)
		} else {
			w.pollJobByType(ctx, job)
		}
	}
}

func (w *Worker) submitJobByType(ctx context.Context, job *db.Job) {
	switch job.JobType {
	case db.JobTypeVideo, "":
		w.submitJob(ctx, job)
	case db.JobTypeMusic:
		w.submitMusicJob(ctx, job)
	case db.JobTypeImage:
		w.submitImageJob(ctx, job)
	case db.JobTypeTTS:
		w.submitTTSJob(ctx, job)
	default:
		log.Printf("unsupported job type %s for job %s", job.JobType, job.TaskID)
	}
}

func (w *Worker) pollJobByType(ctx context.Context, job *db.Job) {
	switch job.JobType {
	case db.JobTypeVideo, "":
		w.pollJob(ctx, job)
	case db.JobTypeMusic:
		w.pollMusicJob(ctx, job)
	case db.JobTypeImage:
		w.pollImageJob(ctx, job)
	case db.JobTypeTTS:
		w.pollTTSJob(ctx, job)
	default:
		log.Printf("unsupported job type %s for job %s", job.JobType, job.TaskID)
	}
}

func (w *Worker) downloadByType(ctx context.Context, job *db.Job) {
	switch job.JobType {
	case db.JobTypeVideo, "":
		// V2 stores the download URL in file_id; v1 stores a numeric file id.
		if strings.HasPrefix(job.FileID, "http://") || strings.HasPrefix(job.FileID, "https://") {
			w.downloadAndSymlinkURL(ctx, job, job.FileID)
		} else {
			w.downloadAndSymlink(ctx, job, job.FileID)
		}
	case db.JobTypeMusic:
		w.downloadAndSymlinkMusic(ctx, job, job.FileID)
	case db.JobTypeImage:
		w.downloadAndSymlinkImage(ctx, job, job.FileID)
	case db.JobTypeTTS:
		w.downloadAndSymlinkTTS(ctx, job, job.FileID)
	default:
		log.Printf("unsupported job type %s for job %s", job.JobType, job.TaskID)
	}
}

func (w *Worker) submitJob(ctx context.Context, job *db.Job) {
	if api.VideoModel(job.Model).UsesVideoV2() {
		w.submitVideoV2Job(ctx, job)
		return
	}

	if allowed, msg := w.checkSubmitQuota(job.Model); !allowed {
		if err := w.db.UpdateJobWaitingForQuota(job.TaskID, msg); err != nil {
			log.Printf("mark job %s waiting_for_quota: %v", job.TaskID, err)
		}
		return
	}

	if err := w.db.UpdateJobStatus(job.TaskID, db.StatusQueueing); err != nil {
		log.Printf("update job %s to queueing: %v", job.TaskID, err)
		return
	}

	duration := job.Duration
	if duration == 0 {
		duration = api.VideoModel(job.Model).DefaultDuration()
	}

	createReq := api.CreateVideoReq{
		Model:      api.VideoModel(job.Model),
		Prompt:     job.Prompt,
		Duration:   duration,
		Resolution: job.Resolution,
	}
	if len(job.FirstFrameWebp) > 0 {
		createReq.FirstFrameImage = images.DataURLWebP(job.FirstFrameWebp)
	}

	resp, err := w.client.CreateVideoGeneration(ctx, createReq)
	if err != nil {
		log.Printf("create video job %s: %v", job.TaskID, err)
		if quota.ModelHasDailyCap(job.Model) && quota.NetworkErrSuggestsQuota(err) {
			msg := fmt.Sprintf("quota signal from transport: %v", err)
			if derr := w.db.UpdateJobWaitingForQuota(job.TaskID, msg); derr != nil {
				log.Printf("mark job %s waiting_for_quota: %v", job.TaskID, derr)
			}
			return
		}
		if revertErr := w.db.UpdateJobStatus(job.TaskID, db.StatusPending); revertErr != nil {
			log.Printf("revert job %s to pending: %v", job.TaskID, revertErr)
		}
		return
	}

	if resp.BaseResp.StatusCode != 0 && len(job.FirstFrameWebp) > 0 && images.ShouldRetryCreateWithPNG(resp.BaseResp.StatusCode) {
		pngBytes, perr := images.WebPToPNGBytes(job.FirstFrameWebp)
		if perr != nil {
			msg := fmt.Sprintf("create rejected (status %d); PNG fallback failed: %v", resp.BaseResp.StatusCode, perr)
			log.Printf("create video job %s: %s", job.TaskID, msg)
			w.db.UpdateJobFailed(job.TaskID, msg)
			return
		}
		createReq.FirstFrameImage = images.DataURLPNG(pngBytes)
		resp, err = w.client.CreateVideoGeneration(ctx, createReq)
		if err != nil {
			log.Printf("create video job %s (PNG retry): %v", job.TaskID, err)
			if quota.ModelHasDailyCap(job.Model) && quota.NetworkErrSuggestsQuota(err) {
				msg := fmt.Sprintf("quota signal from transport (PNG retry): %v", err)
				if derr := w.db.UpdateJobWaitingForQuota(job.TaskID, msg); derr != nil {
					log.Printf("mark job %s waiting_for_quota: %v", job.TaskID, derr)
				}
				return
			}
			if revertErr := w.db.UpdateJobStatus(job.TaskID, db.StatusPending); revertErr != nil {
				log.Printf("revert job %s to pending: %v", job.TaskID, revertErr)
			}
			return
		}
	}

	if resp.BaseResp.StatusCode != 0 {
		if resp.BaseResp.StatusCode == 1000 {
			log.Printf("job %s: unexpected API error (will retry): %s", job.TaskID, resp.BaseResp.StatusMsg)
			time.Sleep(InterCallSleep)
			return
		}
		if quota.ModelHasDailyCap(job.Model) && quota.IsAPISubmissionQuotaExhausted(resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg) {
			msg := fmt.Sprintf("quota or rate limit (status_code=%d status_msg=%s)", resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg)
			if err := w.db.UpdateJobWaitingForQuota(job.TaskID, msg); err != nil {
				log.Printf("mark job %s waiting_for_quota: %v", job.TaskID, err)
			}
			return
		}
		errMsg := fmt.Sprintf("status_code=%d status_msg=%s", resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg)
		log.Printf("create video job %s failed: %s", job.TaskID, errMsg)
		w.db.UpdateJobFailed(job.TaskID, errMsg)
		return
	}

	if resp.TaskID == "" {
		log.Printf("create video job %s: empty task_id in response", job.TaskID)
		w.db.UpdateJobFailed(job.TaskID, "create succeeded but task_id was empty")
		return
	}

	if err := w.db.UpdateJobMinimaxTaskID(job.TaskID, resp.TaskID); err != nil {
		log.Printf("store minimax task id for %s: %v", job.TaskID, err)
		msg := fmt.Sprintf("could not persist provider task_id (orphaned remote task %s): %v", resp.TaskID, err)
		if failErr := w.db.UpdateJobFailed(job.TaskID, msg); failErr != nil {
			log.Printf("mark job failed after persist error %s: %v", job.TaskID, failErr)
		}
		return
	}
	job.MinimaxTaskID = resp.TaskID

	if quota.ModelHasDailyCap(job.Model) {
		if err := w.db.IncrementSubmissionCount(job.Model, quota.PeriodKey(time.Now())); err != nil {
			log.Printf("increment submission quota for job %s: %v", job.TaskID, err)
		}
	}

	w.pollJob(ctx, job)
	time.Sleep(InterCallSleep)
}

func (w *Worker) submitVideoV2Job(ctx context.Context, job *db.Job) {
	model := api.VideoModel(job.Model)

	if allowed, msg := w.checkSubmitQuota(job.Model); !allowed {
		if err := w.db.UpdateJobWaitingForQuota(job.TaskID, msg); err != nil {
			log.Printf("mark job %s waiting_for_quota: %v", job.TaskID, err)
		}
		return
	}

	if err := w.db.UpdateJobStatus(job.TaskID, db.StatusQueueing); err != nil {
		log.Printf("update job %s to queueing: %v", job.TaskID, err)
		return
	}

	duration := job.Duration
	if duration == 0 {
		duration = model.DefaultDuration()
	}
	resolution := job.Resolution
	if resolution == "" {
		resolution = model.DefaultResolution()
	}

	content := []api.VideoContentItem{
		{Type: api.ContentTypeText, Text: job.Prompt},
	}
	hasFrame := len(job.FirstFrameWebp) > 0 || len(job.LastFrameWebp) > 0
	if len(job.FirstFrameWebp) > 0 {
		content = append(content, api.VideoContentItem{
			Type:     api.ContentTypeImageURL,
			ImageURL: &api.MediaURL{URL: images.DataURLWebP(job.FirstFrameWebp)},
			Role:     api.RoleFirstFrame,
		})
	}
	if len(job.LastFrameWebp) > 0 {
		content = append(content, api.VideoContentItem{
			Type:     api.ContentTypeImageURL,
			ImageURL: &api.MediaURL{URL: images.DataURLWebP(job.LastFrameWebp)},
			Role:     api.RoleLastFrame,
		})
	}

	ratio := job.Ratio
	if hasFrame {
		// i2v / fl2v: aspect comes from the image(s); adaptive is required/ignored.
		ratio = "adaptive"
	} else if ratio == "" || ratio == "adaptive" {
		// t2v: ratio is required and cannot be adaptive.
		ratio = model.DefaultRatio()
		if ratio == "" {
			ratio = "16:9"
		}
	}

	createReq := api.CreateVideoV2Req{
		Model:      model,
		Content:    content,
		Resolution: resolution,
		Duration:   duration,
		Ratio:      ratio,
	}

	resp, err := w.client.CreateVideoGenerationV2(ctx, createReq)
	if err != nil {
		log.Printf("create v2 video job %s: %v", job.TaskID, err)
		if isV2QuotaOrRateLimitErr(err) {
			msg := fmt.Sprintf("quota or rate limit from v2 create: %v", err)
			if derr := w.db.UpdateJobWaitingForQuota(job.TaskID, msg); derr != nil {
				log.Printf("mark job %s waiting_for_quota: %v", job.TaskID, derr)
			}
			return
		}
		// Retry once with PNG frames if data-url webp was rejected.
		if hasFrame && isV2RetryableParamErr(err) {
			if retryReq, ok := w.v2ReqWithPNGFrames(createReq, job); ok {
				resp, err = w.client.CreateVideoGenerationV2(ctx, retryReq)
				if err == nil {
					goto created
				}
				log.Printf("create v2 video job %s (PNG retry): %v", job.TaskID, err)
				if isV2QuotaOrRateLimitErr(err) {
					msg := fmt.Sprintf("quota or rate limit from v2 create (PNG retry): %v", err)
					if derr := w.db.UpdateJobWaitingForQuota(job.TaskID, msg); derr != nil {
						log.Printf("mark job %s waiting_for_quota: %v", job.TaskID, derr)
					}
					return
				}
			}
		}
		if isV2PermanentClientErr(err) {
			w.db.UpdateJobFailed(job.TaskID, err.Error())
			return
		}
		// Transient transport/5xx: leave queueing so next tick resubmits.
		if revertErr := w.db.UpdateJobStatus(job.TaskID, db.StatusPending); revertErr != nil {
			log.Printf("revert job %s to pending: %v", job.TaskID, revertErr)
		}
		return
	}

created:
	if resp.BaseResp.StatusCode != 0 {
		if resp.BaseResp.StatusCode == 1000 {
			log.Printf("job %s: unexpected API error (will retry): %s", job.TaskID, resp.BaseResp.StatusMsg)
			time.Sleep(InterCallSleep)
			return
		}
		if quota.ModelHasDailyCap(job.Model) && quota.IsAPISubmissionQuotaExhausted(resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg) {
			msg := fmt.Sprintf("quota or rate limit (status_code=%d status_msg=%s)", resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg)
			if err := w.db.UpdateJobWaitingForQuota(job.TaskID, msg); err != nil {
				log.Printf("mark job %s waiting_for_quota: %v", job.TaskID, err)
			}
			return
		}
		errMsg := fmt.Sprintf("status_code=%d status_msg=%s", resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg)
		log.Printf("create v2 video job %s failed: %s", job.TaskID, errMsg)
		w.db.UpdateJobFailed(job.TaskID, errMsg)
		return
	}

	if resp.TaskID == "" {
		log.Printf("create v2 video job %s: empty task_id in response", job.TaskID)
		w.db.UpdateJobFailed(job.TaskID, "create succeeded but task_id was empty")
		return
	}

	if err := w.db.UpdateJobMinimaxTaskID(job.TaskID, resp.TaskID); err != nil {
		log.Printf("store minimax task id for %s: %v", job.TaskID, err)
		msg := fmt.Sprintf("could not persist provider task_id (orphaned remote task %s): %v", resp.TaskID, err)
		if failErr := w.db.UpdateJobFailed(job.TaskID, msg); failErr != nil {
			log.Printf("mark job failed after persist error %s: %v", job.TaskID, failErr)
		}
		return
	}
	job.MinimaxTaskID = resp.TaskID

	if quota.ModelHasDailyCap(job.Model) {
		if err := w.db.IncrementSubmissionCount(job.Model, quota.PeriodKey(time.Now())); err != nil {
			log.Printf("increment submission quota for job %s: %v", job.TaskID, err)
		}
	}

	w.pollVideoV2Job(ctx, job)
	time.Sleep(InterCallSleep)
}

func (w *Worker) v2ReqWithPNGFrames(req api.CreateVideoV2Req, job *db.Job) (api.CreateVideoV2Req, bool) {
	out := req
	out.Content = make([]api.VideoContentItem, 0, len(req.Content))
	changed := false
	for _, item := range req.Content {
		if item.Type != api.ContentTypeImageURL {
			out.Content = append(out.Content, item)
			continue
		}
		var src []byte
		switch item.Role {
		case api.RoleLastFrame:
			src = job.LastFrameWebp
		default:
			src = job.FirstFrameWebp
		}
		if len(src) == 0 {
			out.Content = append(out.Content, item)
			continue
		}
		pngBytes, err := images.WebPToPNGBytes(src)
		if err != nil {
			return req, false
		}
		item.ImageURL = &api.MediaURL{URL: images.DataURLPNG(pngBytes)}
		out.Content = append(out.Content, item)
		changed = true
	}
	return out, changed
}

func (w *Worker) pollJob(ctx context.Context, job *db.Job) {
	if api.VideoModel(job.Model).UsesVideoV2() {
		w.pollVideoV2Job(ctx, job)
		return
	}

	if job.MinimaxTaskID == "" {
		msg := "missing provider task_id in database; cancel this job and enqueue again"
		if err := w.db.UpdateJobFailed(job.TaskID, msg); err != nil {
			log.Printf("mark job failed (no minimax id) %s: %v", job.TaskID, err)
		}
		return
	}
	queryID := job.MinimaxTaskID

	if err := w.db.UpdateJobStatus(job.TaskID, db.StatusProcessing); err != nil {
		log.Printf("update job %s to processing: %v", job.TaskID, err)
		return
	}

	resp, err := w.client.QueryVideoGeneration(ctx, queryID)
	if err != nil {
		log.Printf("query job %s (minimax %s): %v", job.TaskID, queryID, err)
		time.Sleep(InterCallSleep)
		return
	}

	if resp.BaseResp.StatusCode != 0 {
		if resp.BaseResp.StatusCode == 1000 {
			log.Printf("job %s: unexpected API error (will retry): %s", job.TaskID, resp.BaseResp.StatusMsg)
			time.Sleep(InterCallSleep)
			return
		}
		errMsg := fmt.Sprintf("status_code=%d status_msg=%s", resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg)
		if quota.ModelHasDailyCap(job.Model) && quota.IsAPISubmissionQuotaExhausted(resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg) {
			log.Printf("query job %s: %s (will retry)", job.TaskID, errMsg)
			time.Sleep(InterCallSleep)
			return
		}
		log.Printf("query job %s failed: %s", job.TaskID, errMsg)
		w.db.UpdateJobFailed(job.TaskID, errMsg)
		return
	}

	switch resp.Status {
	case api.StatusSuccess:
		if resp.FileID == "" {
			w.db.UpdateJobFailed(job.TaskID, "success but no file_id returned")
			return
		}
		if err := w.db.UpdateJobFileReady(job.TaskID, resp.FileID, resp.VideoWidth, resp.VideoHeight); err != nil {
			log.Printf("update job file metadata %s: %v", job.TaskID, err)
			return
		}
		job.FileID = resp.FileID
		w.downloadAndSymlink(ctx, job, resp.FileID)
	case api.StatusFail:
		w.db.UpdateJobFailed(job.TaskID, "video generation failed")
	case api.StatusQueueing, api.StatusProcessing, api.StatusPreparing:
		// still in progress, will poll again
	default:
		log.Printf("unknown status for job %s: %s", job.TaskID, resp.Status)
	}

	time.Sleep(InterCallSleep)
}

func (w *Worker) pollVideoV2Job(ctx context.Context, job *db.Job) {
	if job.MinimaxTaskID == "" {
		msg := "missing provider task_id in database; cancel this job and enqueue again"
		if err := w.db.UpdateJobFailed(job.TaskID, msg); err != nil {
			log.Printf("mark job failed (no minimax id) %s: %v", job.TaskID, err)
		}
		return
	}

	if err := w.db.UpdateJobStatus(job.TaskID, db.StatusProcessing); err != nil {
		log.Printf("update job %s to processing: %v", job.TaskID, err)
		return
	}

	resp, err := w.client.QueryVideoGenerationV2(ctx, job.MinimaxTaskID)
	if err != nil {
		log.Printf("query v2 job %s (minimax %s): %v", job.TaskID, job.MinimaxTaskID, err)
		// Rate-limit / transient query errors: leave processing and retry next tick.
		time.Sleep(InterCallSleep)
		return
	}

	task := resp.Task
	switch task.Status {
	case api.V2StatusSucceeded:
		if task.Content == nil || task.Content.URL == "" {
			w.db.UpdateJobFailed(job.TaskID, "succeeded but no content.url returned")
			return
		}
		// Cache URL for observability; next tick re-queries for a fresh URL if needed.
		if err := w.db.UpdateJobFileReady(job.TaskID, task.Content.URL, 0, 0); err != nil {
			log.Printf("update job file metadata %s: %v", job.TaskID, err)
			return
		}
		job.FileID = task.Content.URL
		w.downloadAndSymlinkURL(ctx, job, task.Content.URL)
	case api.V2StatusFailed:
		msg := "video generation failed"
		if task.Error != nil {
			msg = fmt.Sprintf("video generation failed: %s (%s)", task.Error.Message, task.Error.Code)
		}
		w.db.UpdateJobFailed(job.TaskID, msg)
	case api.V2StatusCancelled:
		w.db.UpdateJobFailed(job.TaskID, "video generation cancelled by provider")
	case api.V2StatusQueued, api.V2StatusRunning:
		// still in progress
	default:
		if task.Status == "" || task.ID == "" {
			w.db.UpdateJobFailed(job.TaskID, "v2 query returned empty task id/status")
			return
		}
		log.Printf("unknown v2 status for job %s: %s", job.TaskID, task.Status)
	}

	time.Sleep(InterCallSleep)
}

func (w *Worker) downloadAndSymlinkURL(ctx context.Context, job *db.Job, downloadURL string) {
	videoDir := os.ExpandEnv("$HOME/.local/share/mm-video-gen/videos")
	os.MkdirAll(videoDir, 0755)
	videoPath := filepath.Join(videoDir, job.TaskID+".mp4")

	if err := w.downloadFile(ctx, downloadURL, videoPath); err != nil {
		// Time-limited CDN URLs: leave processing so processJob re-queries V2
		// for a fresh content.url on the next tick.
		log.Printf("download video %s: %v (will re-query)", downloadURL, err)
		time.Sleep(InterCallSleep)
		return
	}

	fi, statErr := os.Stat(videoPath)
	if statErr != nil || fi.Size() == 0 {
		msg := "downloaded file missing or empty"
		if statErr != nil {
			msg = fmt.Sprintf("downloaded file missing: %v", statErr)
		}
		if failErr := w.db.UpdateJobFailed(job.TaskID, msg); failErr != nil {
			log.Printf("mark job failed after empty download %s: %v", job.TaskID, failErr)
		}
		return
	}

	if err := w.createSymlink(job.SymlinkPath, videoPath); err != nil {
		msg := fmt.Sprintf("create symlink: %v", err)
		log.Printf("job %s: %s -> %s: %v", job.TaskID, job.SymlinkPath, videoPath, err)
		w.db.UpdateJobFailed(job.TaskID, msg)
		return
	}

	if err := w.db.UpdateJobMarkCompleted(job.TaskID); err != nil {
		log.Printf("mark job completed %s: %v", job.TaskID, err)
		return
	}

	log.Printf("job %s completed: %s -> %s", job.TaskID, videoPath, job.SymlinkPath)
}

// checkSubmitQuota combines local period submission caps with API remains state.
// When the model is unknown to the API tracker, local cap still applies.
func (w *Worker) checkSubmitQuota(model string) (allowed bool, msg string) {
	if !quota.ModelHasDailyCap(model) {
		return true, ""
	}
	period := quota.PeriodKey(time.Now())
	if n, err := w.db.GetSubmissionCount(model, period); err == nil {
		if n >= quota.MaxClipsPerModelPerPeriod {
			return false, fmt.Sprintf("local period cap reached for %s (%d/%d)", model, n, quota.MaxClipsPerModelPerPeriod)
		}
	}
	ok, remaining := w.quotaTracker.CheckQuota(model)
	if !ok {
		return false, fmt.Sprintf("quota exhausted (%s), API reports %d remaining", model, remaining)
	}
	return true, ""
}

// isV2QuotaOrRateLimitErr classifies V2 client errors (HTTP status embedded in
// the error string) that should defer the job rather than hard-fail/retry-create.
func isV2QuotaOrRateLimitErr(err error) bool {
	if err == nil {
		return false
	}
	if quota.NetworkErrSuggestsQuota(err) {
		return true
	}
	s := strings.ToLower(err.Error())
	// V2 uses standard HTTP status codes for these cases.
	if strings.Contains(s, "http 429") || strings.Contains(s, "http 402") {
		return true
	}
	if strings.Contains(s, "rate limit") || strings.Contains(s, "too many requests") {
		return true
	}
	if strings.Contains(s, "insufficient balance") || strings.Contains(s, "payment required") || strings.Contains(s, "usage limit") {
		return true
	}
	return false
}

func isV2RetryableParamErr(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	// Only retry PNG conversion for image/format signals — not all 422s.
	return strings.Contains(s, "image") ||
		strings.Contains(s, "webp") ||
		strings.Contains(s, "format") ||
		strings.Contains(s, "media") ||
		strings.Contains(s, "2013")
}

func isV2PermanentClientErr(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	// Auth / forbidden / unprocessable after retries should not spin forever.
	if strings.Contains(s, "http 401") || strings.Contains(s, "http 403") {
		return true
	}
	if strings.Contains(s, "http 400") || strings.Contains(s, "http 422") {
		return true
	}
	if strings.Contains(s, "authentication") || strings.Contains(s, "invalid api key") {
		return true
	}
	return false
}

func (w *Worker) downloadAndSymlink(ctx context.Context, job *db.Job, fileID string) {
	fid, err := strconv.ParseInt(fileID, 10, 64)
	if err != nil {
		log.Printf("parse file_id %s: %v", fileID, err)
		w.db.UpdateJobFailed(job.TaskID, fmt.Sprintf("invalid file_id: %v", err))
		return
	}

	dlResp, err := w.client.RetrieveFile(ctx, fid)
	if err != nil {
		log.Printf("retrieve file %s: %v", fileID, err)
		return
	}

	if dlResp.BaseResp.StatusCode != 0 {
		errMsg := fmt.Sprintf("retrieve file: status_code=%d status_msg=%s", dlResp.BaseResp.StatusCode, dlResp.BaseResp.StatusMsg)
		if quota.ModelHasDailyCap(job.Model) && quota.IsAPISubmissionQuotaExhausted(dlResp.BaseResp.StatusCode, dlResp.BaseResp.StatusMsg) {
			log.Printf("retrieve file %s: %s (will retry)", fileID, errMsg)
			time.Sleep(InterCallSleep)
			return
		}
		log.Printf("retrieve file %s failed: %s", fileID, errMsg)
		if failErr := w.db.UpdateJobFailed(job.TaskID, errMsg); failErr != nil {
			log.Printf("mark job failed after retrieve error %s: %v", job.TaskID, failErr)
		}
		return
	}

	if dlResp.File.DownloadURL == "" {
		if failErr := w.db.UpdateJobFailed(job.TaskID, "retrieve succeeded but download_url was empty"); failErr != nil {
			log.Printf("mark job failed (empty download_url) %s: %v", job.TaskID, failErr)
		}
		return
	}

	videoDir := os.ExpandEnv("$HOME/.local/share/mm-video-gen/videos")
	os.MkdirAll(videoDir, 0755)
	videoPath := filepath.Join(videoDir, job.TaskID+".mp4")

	if err := w.downloadFile(ctx, dlResp.File.DownloadURL, videoPath); err != nil {
		log.Printf("download video %s: %v", dlResp.File.DownloadURL, err)
		return
	}

	fi, statErr := os.Stat(videoPath)
	if statErr != nil || fi.Size() == 0 {
		msg := "downloaded file missing or empty"
		if statErr != nil {
			msg = fmt.Sprintf("downloaded file missing: %v", statErr)
		}
		if failErr := w.db.UpdateJobFailed(job.TaskID, msg); failErr != nil {
			log.Printf("mark job failed after empty download %s: %v", job.TaskID, failErr)
		}
		return
	}

	if err := w.createSymlink(job.SymlinkPath, videoPath); err != nil {
		log.Printf("create symlink %s -> %s: %v", job.SymlinkPath, videoPath, err)
		return
	}

	if err := w.db.UpdateJobMarkCompleted(job.TaskID); err != nil {
		log.Printf("mark job completed %s: %v", job.TaskID, err)
		return
	}

	log.Printf("job %s completed: %s -> %s", job.TaskID, videoPath, job.SymlinkPath)
}

func (w *Worker) downloadFile(ctx context.Context, urlStr, dest string) error {
	f, err := os.Create(dest)
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}
	defer f.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}

	resp, err := w.client.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("GET: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	_, err = io.Copy(f, resp.Body)
	return err
}

func (w *Worker) createSymlink(symlinkPath, videoPath string) error {
	absSymlink := filepath.Clean(symlinkPath)
	var err error
	if !filepath.IsAbs(absSymlink) {
		// New CLI always sends an absolute path. Relative paths may come from
		// older clients or raw socket use; resolve against the daemon's cwd.
		absSymlink, err = filepath.Abs(absSymlink)
		if err != nil {
			return fmt.Errorf("resolve output path: %w", err)
		}
	}

	dir := filepath.Dir(absSymlink)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}

	_ = os.Remove(absSymlink)
	return os.Symlink(videoPath, absSymlink)
}

func (w *Worker) submitMusicJob(ctx context.Context, job *db.Job) {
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

	if err := w.db.UpdateJobStatus(job.TaskID, db.StatusQueueing); err != nil {
		log.Printf("update job %s to queueing: %v", job.TaskID, err)
		return
	}

	createReq := api.CreateMusicReq{
		Model:          api.MusicModel(job.Model),
		Prompt:         job.Prompt,
		IsInstrumental: true,
		OutputFormat:   "hex",
	}

	resp, err := w.client.CreateMusicGeneration(ctx, createReq)
	if err != nil {
		log.Printf("create music job %s: %v", job.TaskID, err)
		if quota.ModelHasDailyCap(job.Model) && quota.NetworkErrSuggestsQuota(err) {
			msg := fmt.Sprintf("quota signal from transport: %v", err)
			if derr := w.db.UpdateJobWaitingForQuota(job.TaskID, msg); derr != nil {
				log.Printf("mark job %s waiting_for_quota: %v", job.TaskID, derr)
			}
			return
		}
		if revertErr := w.db.UpdateJobStatus(job.TaskID, db.StatusPending); revertErr != nil {
			log.Printf("revert job %s to pending: %v", job.TaskID, revertErr)
		}
		return
	}

	if resp.BaseResp.StatusCode != 0 {
		if resp.BaseResp.StatusCode == 1000 {
			log.Printf("job %s: unexpected API error (will retry): %s", job.TaskID, resp.BaseResp.StatusMsg)
			time.Sleep(InterCallSleep)
			return
		}
		errMsg := fmt.Sprintf("status_code=%d status_msg=%s", resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg)
		if quota.ModelHasDailyCap(job.Model) && quota.IsAPISubmissionQuotaExhausted(resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg) {
			msg := fmt.Sprintf("quota or rate limit: %s", errMsg)
			if err := w.db.UpdateJobWaitingForQuota(job.TaskID, msg); err != nil {
				log.Printf("mark job %s waiting_for_quota: %v", job.TaskID, err)
			}
			return
		}
		log.Printf("create music job %s failed: %s", job.TaskID, errMsg)
		w.db.UpdateJobFailed(job.TaskID, errMsg)
		return
	}

	if resp.Data.Audio == "" {
		log.Printf("create music job %s: empty audio in response", job.TaskID)
		w.db.UpdateJobFailed(job.TaskID, "create succeeded but audio was empty")
		return
	}

	w.completeSyncAudioJob(ctx, job, resp.Data.Audio, "music", "mp3")
}

func (w *Worker) pollMusicJob(ctx context.Context, job *db.Job) {
	if job.MinimaxTaskID == "" {
		msg := "missing provider task_id in database"
		if err := w.db.UpdateJobFailed(job.TaskID, msg); err != nil {
			log.Printf("mark job failed (no minimax id) %s: %v", job.TaskID, err)
		}
		return
	}

	if err := w.db.UpdateJobStatus(job.TaskID, db.StatusProcessing); err != nil {
		log.Printf("update job %s to processing: %v", job.TaskID, err)
		return
	}

	resp, err := w.client.QueryMusicGeneration(ctx, job.MinimaxTaskID)
	if err != nil {
		log.Printf("query music job %s: %v", job.TaskID, err)
		time.Sleep(InterCallSleep)
		return
	}

	if resp.BaseResp.StatusCode != 0 {
		if resp.BaseResp.StatusCode == 1000 {
			log.Printf("job %s: unexpected API error (will retry): %s", job.TaskID, resp.BaseResp.StatusMsg)
			time.Sleep(InterCallSleep)
			return
		}
		errMsg := fmt.Sprintf("status_code=%d status_msg=%s", resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg)
		if quota.ModelHasDailyCap(job.Model) && quota.IsAPISubmissionQuotaExhausted(resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg) {
			log.Printf("query music job %s: %s (will retry)", job.TaskID, errMsg)
			time.Sleep(InterCallSleep)
			return
		}
		log.Printf("query music job %s failed: %s", job.TaskID, errMsg)
		w.db.UpdateJobFailed(job.TaskID, errMsg)
		return
	}

	switch resp.Status {
	case api.MusicStatusSuccess:
		if resp.FileID == "" {
			w.db.UpdateJobFailed(job.TaskID, "success but no file_id returned")
			return
		}
		audioFormat := resp.AudioFormat
		if audioFormat == "" {
			audioFormat = "mp3"
		}
		if err := w.db.UpdateJobFileReadyMusic(job.TaskID, resp.FileID, audioFormat); err != nil {
			log.Printf("update job music file metadata %s: %v", job.TaskID, err)
			return
		}
		job.FileID = resp.FileID
		job.AudioFormat = audioFormat
		w.downloadAndSymlinkMusic(ctx, job, resp.FileID)
	case api.MusicStatusProcessing:
		time.Sleep(InterCallSleep)
	default:
		log.Printf("unknown music status for job %s: %v", job.TaskID, resp.Status)
	}
}

func (w *Worker) downloadAndSymlinkMusic(ctx context.Context, job *db.Job, fileID string) {
	fid, err := strconv.ParseInt(fileID, 10, 64)
	if err != nil {
		log.Printf("parse file_id %s: %v", fileID, err)
		w.db.UpdateJobFailed(job.TaskID, fmt.Sprintf("invalid file_id: %v", err))
		return
	}

	dlResp, err := w.client.RetrieveFile(ctx, fid)
	if err != nil {
		log.Printf("retrieve music file %s: %v", fileID, err)
		return
	}

	if dlResp.BaseResp.StatusCode != 0 {
		errMsg := fmt.Sprintf("retrieve file: status_code=%d status_msg=%s", dlResp.BaseResp.StatusCode, dlResp.BaseResp.StatusMsg)
		if quota.ModelHasDailyCap(job.Model) && quota.IsAPISubmissionQuotaExhausted(dlResp.BaseResp.StatusCode, dlResp.BaseResp.StatusMsg) {
			log.Printf("retrieve music file %s: %s (will retry)", fileID, errMsg)
			time.Sleep(InterCallSleep)
			return
		}
		log.Printf("retrieve music file %s failed: %s", fileID, errMsg)
		if failErr := w.db.UpdateJobFailed(job.TaskID, errMsg); failErr != nil {
			log.Printf("mark job failed after retrieve error %s: %v", job.TaskID, failErr)
		}
		return
	}

	if dlResp.File.DownloadURL == "" {
		if failErr := w.db.UpdateJobFailed(job.TaskID, "retrieve succeeded but download_url was empty"); failErr != nil {
			log.Printf("mark job failed (empty download_url) %s: %v", job.TaskID, failErr)
		}
		return
	}

	ext := job.AudioFormat
	if ext == "" {
		ext = "mp3"
	}
	musicDir := os.ExpandEnv("$HOME/.local/share/mm-video-gen/music")
	os.MkdirAll(musicDir, 0755)
	musicPath := filepath.Join(musicDir, job.TaskID+"."+ext)

	if err := w.downloadFile(ctx, dlResp.File.DownloadURL, musicPath); err != nil {
		log.Printf("download music %s: %v", dlResp.File.DownloadURL, err)
		return
	}

	fi, statErr := os.Stat(musicPath)
	if statErr != nil || fi.Size() == 0 {
		msg := "downloaded file missing or empty"
		if statErr != nil {
			msg = fmt.Sprintf("downloaded file missing: %v", statErr)
		}
		if failErr := w.db.UpdateJobFailed(job.TaskID, msg); failErr != nil {
			log.Printf("mark job failed after empty download %s: %v", job.TaskID, failErr)
		}
		return
	}

	if err := w.createSymlink(job.SymlinkPath, musicPath); err != nil {
		log.Printf("create symlink %s -> %s: %v", job.SymlinkPath, musicPath, err)
		return
	}

	if err := w.db.UpdateJobMarkCompleted(job.TaskID); err != nil {
		log.Printf("mark job completed %s: %v", job.TaskID, err)
		return
	}

	log.Printf("job %s completed: %s -> %s", job.TaskID, musicPath, job.SymlinkPath)
}

func (w *Worker) submitImageJob(ctx context.Context, job *db.Job) {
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

	if err := w.db.UpdateJobStatus(job.TaskID, db.StatusQueueing); err != nil {
		log.Printf("update job %s to queueing: %v", job.TaskID, err)
		return
	}

	if quota.ModelHasDailyCap(job.Model) {
		if err := w.db.IncrementSubmissionCount(job.Model, quota.PeriodKey(time.Now())); err != nil {
			log.Printf("increment submission quota for job %s: %v", job.TaskID, err)
		}
	}

	req := api.CreateImageReq{
		Model:   api.ImageModel(job.Model),
		Prompt:  job.Prompt,
	}

	resp, err := w.client.CreateImageGeneration(ctx, req)
	if err != nil {
		log.Printf("create image job %s: %v", job.TaskID, err)
		if quota.ModelHasDailyCap(job.Model) && quota.NetworkErrSuggestsQuota(err) {
			msg := fmt.Sprintf("quota signal from transport: %v", err)
			if derr := w.db.UpdateJobWaitingForQuota(job.TaskID, msg); derr != nil {
				log.Printf("mark job %s waiting_for_quota: %v", job.TaskID, derr)
			}
			return
		}
		if revertErr := w.db.UpdateJobStatus(job.TaskID, db.StatusPending); revertErr != nil {
			log.Printf("revert job %s to pending: %v", job.TaskID, revertErr)
		}
		return
	}

	if resp.BaseResp.StatusCode != 0 {
		if resp.BaseResp.StatusCode == 1000 {
			log.Printf("job %s: unexpected API error (will retry): %s", job.TaskID, resp.BaseResp.StatusMsg)
			time.Sleep(InterCallSleep)
			return
		}
		errMsg := fmt.Sprintf("status_code=%d status_msg=%s", resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg)
		if quota.ModelHasDailyCap(job.Model) && quota.IsAPISubmissionQuotaExhausted(resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg) {
			msg := fmt.Sprintf("quota or rate limit: %s", errMsg)
			if err := w.db.UpdateJobWaitingForQuota(job.TaskID, msg); err != nil {
				log.Printf("mark job %s waiting_for_quota: %v", job.TaskID, err)
			}
			return
		}
		log.Printf("create image job %s failed: %s", job.TaskID, errMsg)
		w.db.UpdateJobFailed(job.TaskID, errMsg)
		return
	}

	if resp.Data.ImageURLs == nil && resp.Data.ImageBase64 == nil {
		log.Printf("create image job %s: no image data returned", job.TaskID)
		w.db.UpdateJobFailed(job.TaskID, "create succeeded but no image data returned")
		return
	}

	if err := w.db.UpdateJobStatus(job.TaskID, db.StatusProcessing); err != nil {
		log.Printf("update job %s to processing: %v", job.TaskID, err)
		return
	}

	if len(resp.Data.ImageURLs) > 0 {
		w.downloadImageFromURL(ctx, job, resp.Data.ImageURLs[0])
	} else {
		w.downloadImageFromBase64(ctx, job, resp.Data.ImageBase64[0])
	}
}

func (w *Worker) pollImageJob(ctx context.Context, job *db.Job) {
	log.Printf("image jobs are synchronous, polling not needed for job %s", job.TaskID)
}

func (w *Worker) downloadImageFromURL(ctx context.Context, job *db.Job, url string) {
	ext := "png"
	imageDir := os.ExpandEnv("$HOME/.local/share/mm-video-gen/images")
	os.MkdirAll(imageDir, 0755)
	imagePath := filepath.Join(imageDir, job.TaskID+"."+ext)

	if err := w.downloadFile(ctx, url, imagePath); err != nil {
		log.Printf("download image %s: %v", url, err)
		return
	}

	fi, statErr := os.Stat(imagePath)
	if statErr != nil || fi.Size() == 0 {
		msg := "downloaded file missing or empty"
		if statErr != nil {
			msg = fmt.Sprintf("downloaded file missing: %v", statErr)
		}
		w.db.UpdateJobFailed(job.TaskID, msg)
		return
	}

	if err := w.createSymlink(job.SymlinkPath, imagePath); err != nil {
		log.Printf("create symlink %s -> %s: %v", job.SymlinkPath, imagePath, err)
		return
	}

	if err := w.db.UpdateJobMarkCompleted(job.TaskID); err != nil {
		log.Printf("mark job completed %s: %v", job.TaskID, err)
		return
	}

	log.Printf("job %s completed: %s -> %s", job.TaskID, imagePath, job.SymlinkPath)
}

func (w *Worker) downloadImageFromBase64(ctx context.Context, job *db.Job, b64 string) {
	ext := "png"
	imageDir := os.ExpandEnv("$HOME/.local/share/mm-video-gen/images")
	os.MkdirAll(imageDir, 0755)
	imagePath := filepath.Join(imageDir, job.TaskID+"."+ext)

	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		log.Printf("decode base64 image: %v", err)
		w.db.UpdateJobFailed(job.TaskID, fmt.Sprintf("decode base64: %v", err))
		return
	}

	if err := os.WriteFile(imagePath, data, 0644); err != nil {
		log.Printf("write image file: %v", err)
		w.db.UpdateJobFailed(job.TaskID, fmt.Sprintf("write file: %v", err))
		return
	}

	if err := w.createSymlink(job.SymlinkPath, imagePath); err != nil {
		log.Printf("create symlink %s -> %s: %v", job.SymlinkPath, imagePath, err)
		return
	}

	if err := w.db.UpdateJobMarkCompleted(job.TaskID); err != nil {
		log.Printf("mark job completed %s: %v", job.TaskID, err)
		return
	}

	log.Printf("job %s completed: %s -> %s", job.TaskID, imagePath, job.SymlinkPath)
}

func (w *Worker) downloadAndSymlinkImage(ctx context.Context, job *db.Job, fileID string) {
	log.Printf("image job %s download called but images are synchronous", job.TaskID)
}

func (w *Worker) submitTTSJob(ctx context.Context, job *db.Job) {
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

	if err := w.db.UpdateJobStatus(job.TaskID, db.StatusQueueing); err != nil {
		log.Printf("update job %s to queueing: %v", job.TaskID, err)
		return
	}

	req := api.CreateTTSReq{
		Model: api.TTSModel(job.Model),
		Text:  job.Prompt,
		VoiceSetting: api.TTSVoiceSetting{
			VoiceID: voiceIDOrDefault(job.VoiceID),
		},
	}

	resp, err := w.client.CreateTTS(ctx, req)
	if err != nil {
		log.Printf("create TTS job %s: %v", job.TaskID, err)
		if quota.ModelHasDailyCap(job.Model) && quota.NetworkErrSuggestsQuota(err) {
			msg := fmt.Sprintf("quota signal from transport: %v", err)
			if derr := w.db.UpdateJobWaitingForQuota(job.TaskID, msg); derr != nil {
				log.Printf("mark job %s waiting_for_quota: %v", job.TaskID, derr)
			}
			return
		}
		if revertErr := w.db.UpdateJobStatus(job.TaskID, db.StatusPending); revertErr != nil {
			log.Printf("revert job %s to pending: %v", job.TaskID, revertErr)
		}
		return
	}

	if resp.BaseResp.StatusCode != 0 {
		if resp.BaseResp.StatusCode == 1000 {
			log.Printf("job %s: unexpected API error (will retry): %s", job.TaskID, resp.BaseResp.StatusMsg)
			time.Sleep(InterCallSleep)
			return
		}
		errMsg := fmt.Sprintf("status_code=%d status_msg=%s", resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg)
		if quota.ModelHasDailyCap(job.Model) && quota.IsAPISubmissionQuotaExhausted(resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg) {
			msg := fmt.Sprintf("quota or rate limit: %s", errMsg)
			if err := w.db.UpdateJobWaitingForQuota(job.TaskID, msg); err != nil {
				log.Printf("mark job %s waiting_for_quota: %v", job.TaskID, err)
			}
			return
		}
		log.Printf("create TTS job %s failed: %s", job.TaskID, errMsg)
		w.db.UpdateJobFailed(job.TaskID, errMsg)
		return
	}

	if resp.Data.Audio == "" {
		log.Printf("create TTS job %s: empty audio in response", job.TaskID)
		w.db.UpdateJobFailed(job.TaskID, "create succeeded but audio was empty")
		return
	}

	ext := "mp3"
	if job.AudioFormat != "" {
		ext = job.AudioFormat
	}
	w.completeSyncAudioJob(ctx, job, resp.Data.Audio, "tts", ext)
}

func voiceIDOrDefault(voiceID string) string {
	if voiceID == "" {
		return "Elegant_Man"
	}
	return voiceID
}

// completeSyncAudioJob finishes music/TTS jobs whose create endpoint returns audio
// inline. Audio may be hex-encoded bytes (MiniMax default) or an http(s) URL.
func (w *Worker) completeSyncAudioJob(ctx context.Context, job *db.Job, audio, subdir, ext string) {
	dir := filepath.Join(os.ExpandEnv("$HOME/.local/share/mm-video-gen"), subdir)
	if err := os.MkdirAll(dir, 0755); err != nil {
		log.Printf("job %s: mkdir %s: %v", job.TaskID, dir, err)
		w.db.UpdateJobFailed(job.TaskID, fmt.Sprintf("mkdir: %v", err))
		return
	}
	outPath := filepath.Join(dir, job.TaskID+"."+ext)

	if strings.HasPrefix(audio, "http://") || strings.HasPrefix(audio, "https://") {
		if err := w.downloadFile(ctx, audio, outPath); err != nil {
			// Provider already charged; fail rather than resubmitting create.
			msg := fmt.Sprintf("download audio: %v", err)
			log.Printf("job %s: %s", job.TaskID, msg)
			w.db.UpdateJobFailed(job.TaskID, msg)
			return
		}
	} else {
		audioBytes, err := hex.DecodeString(audio)
		if err != nil {
			msg := fmt.Sprintf("hex decode audio: %v", err)
			log.Printf("job %s: %s", job.TaskID, msg)
			w.db.UpdateJobFailed(job.TaskID, msg)
			return
		}
		if len(audioBytes) == 0 {
			w.db.UpdateJobFailed(job.TaskID, "decoded audio empty")
			return
		}
		if err := os.WriteFile(outPath, audioBytes, 0644); err != nil {
			msg := fmt.Sprintf("write audio: %v", err)
			log.Printf("job %s: %s", job.TaskID, msg)
			w.db.UpdateJobFailed(job.TaskID, msg)
			return
		}
	}

	fi, statErr := os.Stat(outPath)
	if statErr != nil || fi.Size() == 0 {
		msg := "saved audio missing or empty"
		if statErr != nil {
			msg = fmt.Sprintf("saved audio missing: %v", statErr)
		}
		log.Printf("job %s: %s", job.TaskID, msg)
		w.db.UpdateJobFailed(job.TaskID, msg)
		return
	}

	if err := w.createSymlink(job.SymlinkPath, outPath); err != nil {
		msg := fmt.Sprintf("create symlink: %v", err)
		log.Printf("job %s: %s -> %s: %v", job.TaskID, job.SymlinkPath, outPath, err)
		w.db.UpdateJobFailed(job.TaskID, msg)
		return
	}

	if err := w.db.UpdateJobMarkCompleted(job.TaskID); err != nil {
		log.Printf("mark job completed %s: %v", job.TaskID, err)
		return
	}

	if quota.ModelHasDailyCap(job.Model) {
		if err := w.db.IncrementSubmissionCount(job.Model, quota.PeriodKey(time.Now())); err != nil {
			log.Printf("increment submission quota for job %s: %v", job.TaskID, err)
		}
	}

	log.Printf("job %s completed: %s -> %s", job.TaskID, outPath, job.SymlinkPath)
}

func (w *Worker) pollTTSJob(ctx context.Context, job *db.Job) {
	if job.MinimaxTaskID == "" {
		w.db.UpdateJobFailed(job.TaskID, "missing provider task_id")
		return
	}

	if err := w.db.UpdateJobStatus(job.TaskID, db.StatusProcessing); err != nil {
		log.Printf("update job %s to processing: %v", job.TaskID, err)
		return
	}

	resp, err := w.client.QueryTTS(ctx, job.MinimaxTaskID)
	if err != nil {
		log.Printf("query TTS job %s: %v", job.TaskID, err)
		time.Sleep(InterCallSleep)
		return
	}

	if resp.BaseResp.StatusCode != 0 {
		if resp.BaseResp.StatusCode == 1000 {
			log.Printf("job %s: unexpected API error (will retry): %s", job.TaskID, resp.BaseResp.StatusMsg)
			time.Sleep(InterCallSleep)
			return
		}
		errMsg := fmt.Sprintf("status_code=%d status_msg=%s", resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg)
		if quota.ModelHasDailyCap(job.Model) && quota.IsAPISubmissionQuotaExhausted(resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg) {
			log.Printf("query TTS job %s: %s (will retry)", job.TaskID, errMsg)
			time.Sleep(InterCallSleep)
			return
		}
		log.Printf("query TTS job %s failed: %s", job.TaskID, errMsg)
		w.db.UpdateJobFailed(job.TaskID, errMsg)
		return
	}

	switch resp.Status {
	case api.TTSStatusSuccess:
		if resp.FileID == 0 {
			w.db.UpdateJobFailed(job.TaskID, "success but no file_id returned")
			return
		}
		if err := w.db.UpdateJobFileReadyTTS(job.TaskID, strconv.FormatInt(resp.FileID, 10)); err != nil {
			log.Printf("update job TTS file ready %s: %v", job.TaskID, err)
			return
		}
		job.FileID = strconv.FormatInt(resp.FileID, 10)
		w.downloadAndSymlinkTTS(ctx, job, job.FileID)
	case api.TTSStatusProcessing:
		time.Sleep(InterCallSleep)
	case api.TTSStatusFailed, api.TTSStatusExpired:
		w.db.UpdateJobFailed(job.TaskID, fmt.Sprintf("TTS task %s", resp.Status))
	default:
		log.Printf("unknown TTS status for job %s: %s", job.TaskID, resp.Status)
	}
}

func (w *Worker) downloadAndSymlinkTTS(ctx context.Context, job *db.Job, fileID string) {
	fid, err := strconv.ParseInt(fileID, 10, 64)
	if err != nil {
		log.Printf("parse file_id %s: %v", fileID, err)
		w.db.UpdateJobFailed(job.TaskID, fmt.Sprintf("invalid file_id: %v", err))
		return
	}

	dlResp, err := w.client.RetrieveFile(ctx, fid)
	if err != nil {
		log.Printf("retrieve TTS file %s: %v", fileID, err)
		return
	}

	if dlResp.BaseResp.StatusCode != 0 {
		errMsg := fmt.Sprintf("retrieve file: status_code=%d status_msg=%s", dlResp.BaseResp.StatusCode, dlResp.BaseResp.StatusMsg)
		if quota.ModelHasDailyCap(job.Model) && quota.IsAPISubmissionQuotaExhausted(dlResp.BaseResp.StatusCode, dlResp.BaseResp.StatusMsg) {
			log.Printf("retrieve TTS file %s: %s (will retry)", fileID, errMsg)
			time.Sleep(InterCallSleep)
			return
		}
		log.Printf("retrieve TTS file %s failed: %s", fileID, errMsg)
		w.db.UpdateJobFailed(job.TaskID, errMsg)
		return
	}

	if dlResp.File.DownloadURL == "" {
		w.db.UpdateJobFailed(job.TaskID, "retrieve succeeded but download_url was empty")
		return
	}

	ext := "mp3"
	if job.AudioFormat != "" {
		ext = job.AudioFormat
	}
	ttsDir := os.ExpandEnv("$HOME/.local/share/mm-video-gen/tts")
	os.MkdirAll(ttsDir, 0755)
	ttsPath := filepath.Join(ttsDir, job.TaskID+"."+ext)

	if err := w.downloadFile(ctx, dlResp.File.DownloadURL, ttsPath); err != nil {
		log.Printf("download TTS %s: %v", dlResp.File.DownloadURL, err)
		return
	}

	fi, statErr := os.Stat(ttsPath)
	if statErr != nil || fi.Size() == 0 {
		msg := "downloaded file missing or empty"
		if statErr != nil {
			msg = fmt.Sprintf("downloaded file missing: %v", statErr)
		}
		w.db.UpdateJobFailed(job.TaskID, msg)
		return
	}

	if err := w.createSymlink(job.SymlinkPath, ttsPath); err != nil {
		log.Printf("create symlink %s -> %s: %v", job.SymlinkPath, ttsPath, err)
		return
	}

	if err := w.db.UpdateJobMarkCompleted(job.TaskID); err != nil {
		log.Printf("mark job completed %s: %v", job.TaskID, err)
		return
	}

	log.Printf("job %s completed: %s -> %s", job.TaskID, ttsPath, job.SymlinkPath)
}
