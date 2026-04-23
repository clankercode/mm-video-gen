package worker

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/art-experiments/mm-video-gen/internal/api"
	"github.com/art-experiments/mm-video-gen/internal/db"
	"github.com/art-experiments/mm-video-gen/internal/images"
	"github.com/art-experiments/mm-video-gen/internal/quota"
)

const InterCallSleep = 12 * time.Second

type Worker struct {
	client *api.Client
	db     *db.DB
}

func New(client *api.Client, database *db.DB) *Worker {
	return &Worker{client: client, db: database}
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
		w.submitJob(ctx, job)
	case db.StatusQueueing:
		// Resume create path if we never persisted a provider task_id (e.g. crash between MiniMax responses during WebP→PNG retry).
		if job.MinimaxTaskID == "" {
			w.submitJob(ctx, job)
		} else {
			w.pollJob(ctx, job)
		}
	case db.StatusProcessing:
		if job.FileID != "" {
			w.downloadAndSymlink(ctx, job, job.FileID)
		} else {
			w.pollJob(ctx, job)
		}
	}
}

func (w *Worker) submitJob(ctx context.Context, job *db.Job) {
	periodKey := quota.PeriodKey(time.Now())
	if quota.ModelHasDailyCap(job.Model) {
		n, err := w.db.GetSubmissionCount(job.Model, periodKey)
		if err != nil {
			log.Printf("submission quota read job %s: %v", job.TaskID, err)
			return
		}
		if n >= quota.MaxClipsPerModelPerPeriod {
			msg := fmt.Sprintf("local daily submission cap (%d/%s window for %s in %s) reached; will retry after next quota window (~01:05 in that zone)",
				quota.MaxClipsPerModelPerPeriod, periodKey, job.Model, quota.QuotaClockZoneName())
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

	duration := job.Duration
	if duration == 0 {
		duration = 6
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
		if err := w.db.IncrementSubmissionCount(job.Model, periodKey); err != nil {
			log.Printf("increment submission quota for job %s: %v", job.TaskID, err)
		}
	}

	w.pollJob(ctx, job)
	time.Sleep(InterCallSleep)
}

func (w *Worker) pollJob(ctx context.Context, job *db.Job) {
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
