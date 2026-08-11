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
		if job.FileID != "" {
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
		w.downloadAndSymlink(ctx, job, job.FileID)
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
