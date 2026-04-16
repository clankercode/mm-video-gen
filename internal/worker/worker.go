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
	"strings"
	"time"

	"github.com/art-experiments/mm-video-gen/internal/api"
	"github.com/art-experiments/mm-video-gen/internal/db"
)

const (
	PollInterval   = 10 * time.Second
	InterCallSleep = 12 * time.Second
)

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
	case db.StatusPending:
		w.submitJob(ctx, job)
	case db.StatusQueueing, db.StatusProcessing:
		w.pollJob(ctx, job)
	}
}

func (w *Worker) submitJob(ctx context.Context, job *db.Job) {
	if err := w.db.UpdateJobStatus(job.TaskID, db.StatusQueueing); err != nil {
		log.Printf("update job %s to queueing: %v", job.TaskID, err)
		return
	}

	duration := job.Duration
	if duration == 0 {
		duration = 6
	}

	resp, err := w.client.CreateVideoGeneration(ctx, api.CreateVideoReq{
		Model:      api.VideoModel(job.Model),
		Prompt:     job.Prompt,
		Duration:   duration,
		Resolution: job.Resolution,
	})
	if err != nil {
		log.Printf("create video job %s: %v", job.TaskID, err)
		if strings.Contains(err.Error(), "1008") || strings.Contains(err.Error(), "insufficient balance") {
			log.Printf("quota exhausted, pausing queue")
		}
		return
	}

	if resp.BaseResp.StatusCode != 0 {
		errMsg := fmt.Sprintf("status_code=%d status_msg=%s", resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg)
		log.Printf("create video job %s failed: %s", job.TaskID, errMsg)
		w.db.UpdateJobFailed(job.TaskID, errMsg)
		return
	}

	w.pollJob(ctx, job)
	time.Sleep(InterCallSleep)
}

func (w *Worker) pollJob(ctx context.Context, job *db.Job) {
	if err := w.db.UpdateJobStatus(job.TaskID, db.StatusProcessing); err != nil {
		log.Printf("update job %s to processing: %v", job.TaskID, err)
		return
	}

	resp, err := w.client.QueryVideoGeneration(ctx, job.TaskID)
	if err != nil {
		log.Printf("query job %s: %v", job.TaskID, err)
		return
	}

	if resp.BaseResp.StatusCode != 0 {
		errMsg := fmt.Sprintf("status_code=%d status_msg=%s", resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg)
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
		if err := w.db.UpdateJobSuccess(job.TaskID, resp.FileID, resp.VideoWidth, resp.VideoHeight); err != nil {
			log.Printf("update job success %s: %v", job.TaskID, err)
			return
		}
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
		return
	}

	dlResp, err := w.client.RetrieveFile(ctx, fid)
	if err != nil {
		log.Printf("retrieve file %s: %v", fileID, err)
		return
	}

	if dlResp.BaseResp.StatusCode != 0 {
		log.Printf("retrieve file %s failed: status_code=%d", fileID, dlResp.BaseResp.StatusCode)
		return
	}

	videoDir := os.ExpandEnv("$HOME/.local/share/mm-video-gen/videos")
	os.MkdirAll(videoDir, 0755)
	videoPath := filepath.Join(videoDir, job.TaskID+".mp4")

	if dlResp.File.DownloadURL != "" {
		if err := w.downloadFile(dlResp.File.DownloadURL, videoPath); err != nil {
			log.Printf("download video %s: %v", dlResp.File.DownloadURL, err)
			return
		}
	}

	if err := w.createSymlink(job.SymlinkPath, videoPath); err != nil {
		log.Printf("create symlink %s -> %s: %v", job.SymlinkPath, videoPath, err)
		return
	}

	log.Printf("job %s completed: %s -> %s", job.TaskID, videoPath, job.SymlinkPath)
}

func (w *Worker) downloadFile(url, dest string) error {
	req, err := os.Create(dest)
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}
	defer req.Close()

	resp, err := http.Get(url) // TODO: use ctx
	if err != nil {
		return fmt.Errorf("GET: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	_, err = io.Copy(req, resp.Body)
	return err
}

func (w *Worker) createSymlink(symlinkPath, videoPath string) error {
	absSymlink, err := filepath.Abs(filepath.Join(os.Getenv("HOME"), symlinkPath))
	if err != nil {
		absSymlink = symlinkPath
	}

	dir := filepath.Dir(absSymlink)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}

	os.Remove(absSymlink)
	return os.Symlink(videoPath, absSymlink)
}
