package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"os/signal"
	"syscall"
	"time"

	"github.com/art-experiments/mm-video-gen/internal/api"
	"github.com/art-experiments/mm-video-gen/internal/db"
	"github.com/art-experiments/mm-video-gen/internal/images"
	"github.com/art-experiments/mm-video-gen/internal/quota"
	"github.com/art-experiments/mm-video-gen/internal/socket"
	"github.com/art-experiments/mm-video-gen/internal/worker"
)

var version = "dev"

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)
	log.SetOutput(os.Stderr)

	socketPath := os.Getenv("MM_VIDEO_GEN_SOCKET")
	if socketPath == "" {
		socketPath = os.ExpandEnv("$HOME/.local/share/mm-video-gen/mm-video-gen.sock")
	}
	dir := os.ExpandEnv("$HOME/.local/share/mm-video-gen")

	apiKey := os.Getenv("MINIMAX_API_KEY")
	if apiKey == "" {
		log.Fatal("MINIMAX_API_KEY is required")
	}

	database, err := db.Open(dir)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer database.Close()

	client := api.NewClient(apiKey)
	w := worker.New(client, database, apiKey)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		log.Println("shutting down...")
		cancel()
	}()

	go func() {
		if err := w.Run(ctx); err != nil && ctx.Err() == nil {
			log.Printf("worker error: %v", err)
		}
	}()

	handler := buildHandler(database, client)
	srv, err := socket.New(socketPath, handler)
	if err != nil {
		log.Fatalf("socket server: %v", err)
	}
	log.Printf("mm-video-gend starting, socket=%s, quota_clock=%s", socketPath, quota.QuotaClockZoneName())

	go func() {
		if err := srv.Serve(); err != nil {
			log.Printf("socket serve: %v", err)
		}
	}()

	<-ctx.Done()
	srv.Close()
	log.Println("daemon stopped")
}

func buildHandler(database *db.DB, client *api.Client) socket.Handler {
	return func(req map[string]interface{}) map[string]interface{} {
		cmd, _ := req["cmd"].(string)

		switch cmd {
		case "enqueue":
			return handleEnqueue(database, req)
		case "status":
			return handleStatus(database, req)
		case "list":
			return handleList(database, req)
		case "cancel":
			return handleCancel(database, req)
		case "wait":
			return handleWait(database, req)
		case "defer_failed":
			return handleDeferFailed(database, req)
		case "dashboard":
			return handleDashboard(database, req)
		default:
			return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("unknown cmd: %s", cmd)}
		}
	}
}

func handleEnqueue(database *db.DB, req map[string]interface{}) map[string]interface{} {
	prompt, _ := req["prompt"].(string)
	if prompt == "" {
		return map[string]interface{}{"cmd": "error", "msg": "prompt is required"}
	}
	if len([]rune(prompt)) > 7000 {
		return map[string]interface{}{"cmd": "error", "msg": "prompt exceeds 7000 characters"}
	}

	symlinkPath, _ := req["symlink_path"].(string)
	if symlinkPath == "" {
		return map[string]interface{}{"cmd": "error", "msg": "symlink_path is required"}
	}
	if !filepath.IsAbs(symlinkPath) {
		return map[string]interface{}{"cmd": "error", "msg": "symlink_path must be absolute"}
	}

	model, _ := req["model"].(string)
	voiceID, _ := req["voice_id"].(string)
	ratio, _ := req["ratio"].(string)
	resolution, _ := req["resolution"].(string)

	jobType, _ := req["job_type"].(string)
	if jobType == "" {
		jobType = "video"
	}

	switch db.JobType(jobType) {
	case db.JobTypeVideo:
		if model == "" {
			model = string(api.ModelH3)
		}
	case db.JobTypeMusic:
		if model != string(api.ModelMusic25) && model != string(api.ModelMusic26) && model != string(api.ModelMusicCover) {
			if model != "" {
				log.Printf("model %q not recognized for music, defaulting to music-2.6", model)
			}
			model = string(api.ModelMusic26)
		}
	case db.JobTypeImage:
		if model == "" {
			model = string(api.ModelImage01)
		}
	case db.JobTypeTTS:
		if model == "" {
			model = string(api.ModelSpeech28HD)
		}
	default:
		return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("unsupported job_type: %s", jobType)}
	}

	duration := 0
	switch v := req["duration"].(type) {
	case float64:
		duration = int(v)
	case int:
		duration = v
	case int64:
		duration = int(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			duration = int(n)
		}
	}

	vm := api.VideoModel(model)
	if db.JobType(jobType) == db.JobTypeVideo {
		if duration == 0 {
			duration = vm.DefaultDuration()
		}
		if !vm.SupportsDuration(duration) {
			return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("duration %d not supported for model %s", duration, model)}
		}
		if resolution == "" {
			resolution = vm.DefaultResolution()
		}
		if !vm.SupportsResolution(resolution) {
			return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("resolution %q not supported for model %s", resolution, model)}
		}
		if vm.UsesVideoV2() {
			// ratio only meaningful for H3; i2v forces adaptive at submit time
			if ratio == "" {
				ratio = vm.DefaultRatio()
			}
			if !vm.SupportsRatio(ratio) {
				return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("ratio %q not supported for model %s", ratio, model)}
			}
		} else if ratio != "" {
			return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("ratio is only supported for MiniMax-H3, not %s", model)}
		}
	} else {
		if duration == 0 {
			duration = 6
		}
		if resolution == "" {
			resolution = "768P"
		}
	}

	job := &db.Job{
		TaskID:      fmt.Sprintf("job-%d", time.Now().UnixNano()),
		Prompt:      prompt,
		Model:       model,
		JobType:     db.JobType(jobType),
		VoiceID:     voiceID,
		Duration:    duration,
		Resolution:  resolution,
		Ratio:       ratio,
		SymlinkPath: symlinkPath,
		Status:      db.StatusPending,
	}

	if s, ok := req["first_frame_image_webp_b64"].(string); ok && s != "" {
		raw, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("first_frame_image_webp_b64: %v", err)}
		}
		if len(raw) > images.MaxMiniMaxImageBytes {
			return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("first frame image exceeds %d bytes", images.MaxMiniMaxImageBytes)}
		}
		job.FirstFrameWebp = raw
	}
	if s, ok := req["last_frame_image_webp_b64"].(string); ok && s != "" {
		if db.JobType(jobType) != db.JobTypeVideo || !vm.UsesVideoV2() {
			return map[string]interface{}{"cmd": "error", "msg": "last-frame image requires MiniMax-H3 video jobs"}
		}
		raw, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("last_frame_image_webp_b64: %v", err)}
		}
		if len(raw) > images.MaxMiniMaxImageBytes {
			return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("last frame image exceeds %d bytes", images.MaxMiniMaxImageBytes)}
		}
		job.LastFrameWebp = raw
	}

	if err := database.InsertJob(job); err != nil {
		return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("insert job: %v", err)}
	}

	return map[string]interface{}{
		"cmd":    "enqueue_ok",
		"job_id": job.TaskID,
		"model":  model,
		"status": string(job.Status),
	}
}

func handleStatus(database *db.DB, req map[string]interface{}) map[string]interface{} {
	jobID, _ := req["job_id"].(string)
	if jobID == "" {
		return map[string]interface{}{"cmd": "error", "msg": "job_id required"}
	}

	job, err := database.GetJobByTaskID(jobID)
	if err != nil {
		return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("get job: %v", err)}
	}
	if job == nil {
		return map[string]interface{}{"cmd": "error", "msg": "job not found"}
	}

	return map[string]interface{}{
		"cmd":          "status",
		"job_id":       job.TaskID,
		"status":       string(job.Status),
		"symlink_path": job.SymlinkPath,
		"model":        job.Model,
		"error_msg":    job.ErrorMsg,
		"created_at":   job.CreatedAt.Format(time.RFC3339),
	}
}

func handleList(database *db.DB, req map[string]interface{}) map[string]interface{} {
	filter, _ := req["filter"].(string)

	var jobs []*db.Job
	var err error

	switch filter {
	case "pending":
		// Not-yet-terminal: pending, queueing, processing, or waiting_for_quota (deferred for quota).
		jobs, err = database.GetJobsIncompleteDesc()
	case "completed":
		jobs, err = database.GetJobsByStatus(db.StatusCompleted)
	case "failed":
		jobs, err = database.GetJobsByStatus(db.StatusFailed)
	default:
		jobs, err = database.GetAllJobs()
	}

	if err != nil {
		return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("list jobs: %v", err)}
	}

	out := make([]map[string]interface{}, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, map[string]interface{}{
			"job_id":       j.TaskID,
			"status":       string(j.Status),
			"model":        j.Model,
			"prompt":       j.Prompt,
			"symlink_path": j.SymlinkPath,
			"error_msg":    j.ErrorMsg,
			"created_at":   j.CreatedAt.Format(time.RFC3339),
		})
	}

	return map[string]interface{}{"cmd": "list", "jobs": out}
}

func handleDeferFailed(database *db.DB, req map[string]interface{}) map[string]interface{} {
	jobID, _ := req["job_id"].(string)
	if jobID == "" {
		return map[string]interface{}{"cmd": "error", "msg": "job_id required"}
	}
	if err := database.UpdateFailedJobToWaitingForQuota(jobID); err != nil {
		return map[string]interface{}{"cmd": "error", "msg": err.Error()}
	}
	return map[string]interface{}{"cmd": "defer_failed_ok", "job_id": jobID, "status": string(db.StatusWaitingForQuota)}
}

func handleCancel(database *db.DB, req map[string]interface{}) map[string]interface{} {
	jobID, _ := req["job_id"].(string)
	if jobID == "" {
		return map[string]interface{}{"cmd": "error", "msg": "job_id required"}
	}

	job, err := database.GetJobByTaskID(jobID)
	if err != nil {
		return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("get job: %v", err)}
	}
	if job == nil {
		return map[string]interface{}{"cmd": "error", "msg": "job not found"}
	}

	if job.Status != db.StatusPending && job.Status != db.StatusWaitingForQuota {
		return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("cannot cancel job in status %s", job.Status)}
	}

	if err := database.UpdateJobCancelled(jobID); err != nil {
		return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("cancel job: %v", err)}
	}

	return map[string]interface{}{"cmd": "cancel_ok", "job_id": jobID}
}

func handleWait(database *db.DB, req map[string]interface{}) map[string]interface{} {
	jobID, _ := req["job_id"].(string)
	if jobID == "" {
		return map[string]interface{}{"cmd": "error", "msg": "job_id required"}
	}

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	deadline := time.After(30 * time.Minute)

	for {
		select {
		case <-ticker.C:
			job, err := database.GetJobByTaskID(jobID)
			if err != nil || job == nil {
				continue
			}
			if job.Status == db.StatusCompleted {
				return map[string]interface{}{
					"cmd":          "wait_done",
					"job_id":       job.TaskID,
					"symlink_path": job.SymlinkPath,
					"status":       "completed",
				}
			}
			if job.Status == db.StatusFailed || job.Status == db.StatusCancelled {
				return map[string]interface{}{
					"cmd":       "wait_done",
					"job_id":    job.TaskID,
					"status":    string(job.Status),
					"error_msg": job.ErrorMsg,
				}
			}
		case <-deadline:
			return map[string]interface{}{"cmd": "error", "msg": "timeout waiting for job"}
		}
	}
}

func handleDashboard(database *db.DB, req map[string]interface{}) map[string]interface{} {
	jobs, err := database.GetJobsIncompleteDesc()
	if err != nil {
		return map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("get jobs: %v", err)}
	}

	var pending, waiting int
	for _, j := range jobs {
		if j.Status == db.StatusPending {
			pending++
		} else if j.Status == db.StatusWaitingForQuota {
			waiting++
		}
	}

	now := time.Now()
	period := quota.PeriodKey(now)

	models := []string{string(api.ModelH3), string(api.ModelHailuo23), string(api.ModelHailuo23Fast), "music-2.6", "speech-2.8-hd", "image-01"}
	quotaUsage := make(map[string]int)
	for _, m := range models {
		count, _ := database.GetSubmissionCount(m, period)
		quotaUsage[m] = count
	}

	loc := quota.QuotaClockLocation()
	z := now.In(loc)
	y, m, d := z.Date()
	reset := time.Date(y, m, d, 1, 15, 0, 0, loc)
	if z.After(reset) || z.Equal(reset) {
		reset = reset.Add(24 * time.Hour)
	}
	timeToReset := reset.Sub(z).String()

	return map[string]interface{}{
		"cmd": "dashboard",
		"stats": map[string]interface{}{
			"pending": pending,
			"waiting": waiting,
		},
		"quota": map[string]interface{}{
			"period": period,
			"usage": quotaUsage,
			"max": quota.MaxClipsPerModelPerPeriod,
			"time_to_reset": timeToReset,
			"timezone": quota.QuotaClockZoneName(),
		},
	}
}
