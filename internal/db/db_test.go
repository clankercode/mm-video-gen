package db

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

func TestOpenMigrateAndMinimaxTaskID(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	job := &Job{
		TaskID:      "job-test-1",
		Prompt:      "p",
		Model:       "MiniMax-Hailuo-2.3-Fast",
		Duration:    6,
		Resolution:  "768P",
		SymlinkPath: "out/v.mp4",
		Status:      StatusPending,
	}
	if err := database.InsertJob(job); err != nil {
		t.Fatal(err)
	}

	if err := database.UpdateJobMinimaxTaskID(job.TaskID, "minimax-task-xyz"); err != nil {
		t.Fatal(err)
	}

	got, err := database.GetJobByTaskID(job.TaskID)
	if err != nil || got == nil {
		t.Fatalf("get job: err=%v job=%v", err, got)
	}
	if got.MinimaxTaskID != "minimax-task-xyz" {
		t.Fatalf("minimax_task_id: got %q", got.MinimaxTaskID)
	}

	if err := database.UpdateJobFileReady(job.TaskID, "999", 1280, 720); err != nil {
		t.Fatal(err)
	}
	if err := database.UpdateJobMarkCompleted(job.TaskID); err != nil {
		t.Fatal(err)
	}

	got, err = database.GetJobByTaskID(job.TaskID)
	if err != nil || got == nil {
		t.Fatal(err)
	}
	if got.Status != StatusCompleted {
		t.Fatalf("status: got %s", got.Status)
	}
	if got.FileID != "999" {
		t.Fatalf("file_id: got %q", got.FileID)
	}
}

func TestInsertJobWithFirstFrameWebp(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	webp := []byte{0x52, 0x49, 0x46, 0x46} // RIFF prefix smoke (not valid webp; column storage only)
	job := &Job{
		TaskID:         "job-i2v-1",
		Prompt:         "p",
		Model:          "MiniMax-Hailuo-2.3-Fast",
		Duration:       6,
		Resolution:     "768P",
		SymlinkPath:    "out/v.mp4",
		FirstFrameWebp: webp,
		Status:         StatusPending,
	}
	if err := database.InsertJob(job); err != nil {
		t.Fatal(err)
	}
	got, err := database.GetJobByTaskID("job-i2v-1")
	if err != nil || got == nil {
		t.Fatal(err)
	}
	if string(got.FirstFrameWebp) != string(webp) {
		t.Fatalf("first_frame webp round trip: got %d bytes", len(got.FirstFrameWebp))
	}
}

func TestEnsureMinimaxTaskIDColumnOnLegacyDB(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "mm-video-gen.db")
	raw, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	legacySchema := `
	CREATE TABLE jobs (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		task_id      TEXT    UNIQUE NOT NULL,
		prompt       TEXT    NOT NULL,
		model        TEXT    NOT NULL,
		duration     INTEGER NOT NULL DEFAULT 6,
		resolution   TEXT    NOT NULL DEFAULT '768P',
		symlink_path TEXT    NOT NULL,
		status       TEXT    NOT NULL DEFAULT 'pending',
		file_id      TEXT,
		video_width  INTEGER,
		video_height INTEGER,
		error_msg    TEXT,
		created_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		completed_at DATETIME,
		expires_at   DATETIME NOT NULL
	);
	INSERT INTO jobs (task_id, prompt, model, duration, resolution, symlink_path, status, expires_at)
	VALUES ('legacy-1', 'x', 'm', 6, '768P', 'a.mp4', 'pending', ?);
	`
	if _, err := raw.Exec(legacySchema, expires); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	got, err := database.GetJobByTaskID("legacy-1")
	if err != nil || got == nil {
		t.Fatalf("get legacy job: err=%v", err)
	}
	if got.MinimaxTaskID != "" {
		t.Fatalf("expected empty minimax id before set, got %q", got.MinimaxTaskID)
	}
}

func TestSubmissionQuotaIncrement(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	const model = "MiniMax-Hailuo-2.3-Fast"
	const period = "2026-04-20"
	n, err := database.GetSubmissionCount(model, period)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("count: got %d", n)
	}
	if err := database.IncrementSubmissionCount(model, period); err != nil {
		t.Fatal(err)
	}
	if err := database.IncrementSubmissionCount(model, period); err != nil {
		t.Fatal(err)
	}
	n2, err := database.GetSubmissionCount(model, period)
	if err != nil {
		t.Fatal(err)
	}
	if n2 != 2 {
		t.Fatalf("after increment: got %d", n2)
	}
}

func TestRunQuotaPeriodMaintenancePromotesWaiting(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	job := &Job{
		TaskID:      "job-wait-quota",
		Prompt:      "p",
		Model:       "MiniMax-Hailuo-2.3-Fast",
		Duration:    6,
		Resolution:  "768P",
		SymlinkPath: "/tmp/out.mp4",
		Status:      StatusWaitingForQuota,
	}
	if err := database.InsertJob(job); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(
		`INSERT INTO worker_meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		metaKeyLastQuotaPeriod, "2026-01-01",
	); err != nil {
		t.Fatal(err)
	}

	if err := database.RunQuotaPeriodMaintenance("2026-01-02"); err != nil {
		t.Fatal(err)
	}

	got, err := database.GetJobByTaskID("job-wait-quota")
	if err != nil || got == nil {
		t.Fatal(err)
	}
	if got.Status != StatusPending {
		t.Fatalf("status after rollover: got %s", got.Status)
	}

	var meta string
	if err := database.QueryRow(`SELECT value FROM worker_meta WHERE key = ?`, metaKeyLastQuotaPeriod).Scan(&meta); err != nil {
		t.Fatal(err)
	}
	if meta != "2026-01-02" {
		t.Fatalf("meta: got %q", meta)
	}
}

func TestUpdateFailedJobToWaitingForQuota(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	job := &Job{
		TaskID:      "job-fail-1",
		Prompt:      "p",
		Model:       "MiniMax-Hailuo-2.3-Fast",
		Duration:    6,
		Resolution:  "768P",
		SymlinkPath: "/tmp/x.mp4",
		Status:      StatusFailed,
		ErrorMsg:    "something broke",
	}
	if err := database.InsertJob(job); err != nil {
		t.Fatal(err)
	}
	if err := database.UpdateJobMinimaxTaskID(job.TaskID, "remote-123"); err != nil {
		t.Fatal(err)
	}

	if err := database.UpdateFailedJobToWaitingForQuota("job-fail-1"); err != nil {
		t.Fatal(err)
	}

	got, err := database.GetJobByTaskID("job-fail-1")
	if err != nil || got == nil {
		t.Fatal(err)
	}
	if got.Status != StatusWaitingForQuota {
		t.Fatalf("status: %s", got.Status)
	}
	if got.MinimaxTaskID != "" || got.FileID != "" {
		t.Fatalf("expected cleared ids, minimax=%q file=%q", got.MinimaxTaskID, got.FileID)
	}

	if err := database.UpdateFailedJobToWaitingForQuota("job-fail-1"); err == nil {
		t.Fatal("expected error deferring non-failed job")
	}
}

func TestRunQuotaPeriodMaintenanceBootstrapWithoutMeta(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	job := &Job{
		TaskID:      "job-bootstrap-wfq",
		Prompt:      "p",
		Model:       "MiniMax-Hailuo-2.3-Fast",
		Duration:    6,
		Resolution:  "768P",
		SymlinkPath: "/tmp/x.mp4",
		Status:      StatusWaitingForQuota,
		ErrorMsg:    "deferred",
	}
	if err := database.InsertJob(job); err != nil {
		t.Fatal(err)
	}

	if err := database.RunQuotaPeriodMaintenance("2026-05-10"); err != nil {
		t.Fatal(err)
	}

	got, err := database.GetJobByTaskID("job-bootstrap-wfq")
	if err != nil || got == nil {
		t.Fatal(err)
	}
	if got.Status != StatusPending {
		t.Fatalf("bootstrap promote: got status %s", got.Status)
	}
	var meta string
	if err := database.QueryRow(`SELECT value FROM worker_meta WHERE key = ?`, metaKeyLastQuotaPeriod).Scan(&meta); err != nil {
		t.Fatal(err)
	}
	if meta != "2026-05-10" {
		t.Fatalf("meta: got %q", meta)
	}
}

func TestInsertAndGetJob_MusicType(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	job := &Job{
		TaskID:      "job-music-test",
		Prompt:      "a rock song",
		Model:       "music-2.5",
		JobType:     JobTypeMusic,
		AudioFormat: "mp3",
		SymlinkPath: "/tmp/out.mp3",
		Status:      StatusPending,
	}
	if err := database.InsertJob(job); err != nil {
		t.Fatal(err)
	}

	got, err := database.GetJobByTaskID("job-music-test")
	if err != nil || got == nil {
		t.Fatalf("get job: err=%v job=%v", err, got)
	}
	if got.JobType != JobTypeMusic {
		t.Errorf("job type: got %s want %s", got.JobType, JobTypeMusic)
	}
	if got.AudioFormat != "mp3" {
		t.Errorf("audio format: got %s want mp3", got.AudioFormat)
	}
	if got.Model != "music-2.5" {
		t.Errorf("model: got %s", got.Model)
	}
}

func TestInsertAndGetJob_ImageType(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	job := &Job{
		TaskID:      "job-image-test",
		Prompt:      "a sunset",
		Model:       "image-01",
		JobType:     JobTypeImage,
		SymlinkPath: "/tmp/out.png",
		Status:      StatusPending,
	}
	if err := database.InsertJob(job); err != nil {
		t.Fatal(err)
	}

	got, err := database.GetJobByTaskID("job-image-test")
	if err != nil || got == nil {
		t.Fatalf("get job: err=%v job=%v", err, got)
	}
	if got.JobType != JobTypeImage {
		t.Errorf("job type: got %s want %s", got.JobType, JobTypeImage)
	}
}

func TestInsertAndGetJob_TTSType(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	job := &Job{
		TaskID:      "job-tts-test",
		Prompt:      "hello world",
		Model:       "speech-02-hd",
		JobType:     JobTypeTTS,
		SymlinkPath: "/tmp/out.mp3",
		Status:      StatusPending,
	}
	if err := database.InsertJob(job); err != nil {
		t.Fatal(err)
	}

	got, err := database.GetJobByTaskID("job-tts-test")
	if err != nil || got == nil {
		t.Fatalf("get job: err=%v job=%v", err, got)
	}
	if got.JobType != JobTypeTTS {
		t.Errorf("job type: got %s want %s", got.JobType, JobTypeTTS)
	}
}

func TestUpdateJobFileReadyTTS(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	job := &Job{
		TaskID:      "job-tts-file",
		Prompt:      "test",
		Model:       "speech-02-hd",
		JobType:     JobTypeTTS,
		SymlinkPath: "/tmp/out.mp3",
		Status:      StatusQueueing,
	}
	if err := database.InsertJob(job); err != nil {
		t.Fatal(err)
	}

	if err := database.UpdateJobFileReadyTTS("job-tts-file", "file-456"); err != nil {
		t.Fatal(err)
	}

	got, err := database.GetJobByTaskID("job-tts-file")
	if err != nil || got == nil {
		t.Fatal(err)
	}
	if got.FileID != "file-456" {
		t.Errorf("file id: got %s", got.FileID)
	}
}

func TestUpdateJobFileReadyMusic(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	job := &Job{
		TaskID:      "job-music-file",
		Prompt:      "test",
		Model:       "music-2.5",
		JobType:     JobTypeMusic,
		SymlinkPath: "/tmp/out.mp3",
		Status:      StatusQueueing,
	}
	if err := database.InsertJob(job); err != nil {
		t.Fatal(err)
	}

	if err := database.UpdateJobFileReadyMusic("job-music-file", "file-789", "mp3"); err != nil {
		t.Fatal(err)
	}

	got, err := database.GetJobByTaskID("job-music-file")
	if err != nil || got == nil {
		t.Fatal(err)
	}
	if got.FileID != "file-789" {
		t.Errorf("file id: got %s", got.FileID)
	}
	if got.AudioFormat != "mp3" {
		t.Errorf("audio format: got %s", got.AudioFormat)
	}
}

func TestGetIncompleteJobs_ReturnsCorrectJobTypes(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	jobs := []*Job{
		{TaskID: "video-1", Prompt: "v", Model: "MiniMax-Hailuo-2.3-Fast", JobType: JobTypeVideo, SymlinkPath: "/tmp/v.mp4", Status: StatusPending},
		{TaskID: "music-1", Prompt: "m", Model: "music-2.5", JobType: JobTypeMusic, SymlinkPath: "/tmp/m.mp3", Status: StatusPending},
		{TaskID: "image-1", Prompt: "i", Model: "image-01", JobType: JobTypeImage, SymlinkPath: "/tmp/i.png", Status: StatusPending},
		{TaskID: "tts-1", Prompt: "t", Model: "speech-02-hd", JobType: JobTypeTTS, SymlinkPath: "/tmp/t.mp3", Status: StatusPending},
		{TaskID: "completed-1", Prompt: "c", Model: "MiniMax-Hailuo-2.3-Fast", JobType: JobTypeVideo, SymlinkPath: "/tmp/c.mp4", Status: StatusCompleted},
	}
	for _, j := range jobs {
		if err := database.InsertJob(j); err != nil {
			t.Fatal(err)
		}
	}

	incomplete, err := database.GetIncompleteJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(incomplete) != 4 {
		t.Errorf("incomplete count: got %d want 4", len(incomplete))
	}

	found := make(map[string]bool)
	for _, j := range incomplete {
		found[j.TaskID] = true
	}
	for _, id := range []string{"video-1", "music-1", "image-1", "tts-1"} {
		if !found[id] {
			t.Errorf("expected incomplete job %s not found", id)
		}
	}
	if found["completed-1"] {
		t.Errorf("completed-1 should not be in incomplete list")
	}
}

func TestJobTypeConstants(t *testing.T) {
	if JobTypeVideo != "video" {
		t.Errorf("JobTypeVideo: got %s", JobTypeVideo)
	}
	if JobTypeMusic != "music" {
		t.Errorf("JobTypeMusic: got %s", JobTypeMusic)
	}
	if JobTypeImage != "image" {
		t.Errorf("JobTypeImage: got %s", JobTypeImage)
	}
	if JobTypeTTS != "tts" {
		t.Errorf("JobTypeTTS: got %s", JobTypeTTS)
	}
}

func TestEnsureJobTypeColumn_DoesNotAlterExistingJobs(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	job := &Job{
		TaskID:      "existing-video",
		Prompt:      "test",
		Model:       "MiniMax-Hailuo-2.3-Fast",
		JobType:     JobTypeVideo,
		SymlinkPath: "/tmp/v.mp4",
		Status:      StatusPending,
	}
	if err := database.InsertJob(job); err != nil {
		t.Fatal(err)
	}

	got, err := database.GetJobByTaskID("existing-video")
	if err != nil || got == nil {
		t.Fatal(err)
	}
	if got.JobType != JobTypeVideo {
		t.Errorf("job type: got %s", got.JobType)
	}
}

func TestUpdateJobFailed_WithMinimaxTaskID(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	job := &Job{
		TaskID:         "job-failed-1",
		Prompt:         "test",
		Model:          "music-2.5",
		JobType:        JobTypeMusic,
		SymlinkPath:    "/tmp/m.mp3",
		Status:         StatusQueueing,
		MinimaxTaskID:  "remote-123",
	}
	if err := database.InsertJob(job); err != nil {
		t.Fatal(err)
	}

	if err := database.UpdateJobFailed("job-failed-1", "api error"); err != nil {
		t.Fatal(err)
	}

	got, err := database.GetJobByTaskID("job-failed-1")
	if err != nil || got == nil {
		t.Fatal(err)
	}
	if got.Status != StatusFailed {
		t.Errorf("status: got %s", got.Status)
	}
	if got.ErrorMsg != "api error" {
		t.Errorf("error msg: got %s", got.ErrorMsg)
	}
}

func TestMusicCoverJob_RoundTrip(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	job := &Job{
		TaskID:      "job-cover-1",
		Prompt:      "make it acoustic",
		Model:       "music-cover",
		JobType:     JobTypeMusic,
		SymlinkPath: "/tmp/cover.mp3",
		Status:      StatusPending,
	}
	if err := database.InsertJob(job); err != nil {
		t.Fatal(err)
	}

	if err := database.UpdateJobMinimaxTaskID("job-cover-1", "cover-task-xyz"); err != nil {
		t.Fatal(err)
	}

	if err := database.UpdateJobStatus("job-cover-1", StatusQueueing); err != nil {
		t.Fatal(err)
	}

	if err := database.UpdateJobFileReadyMusic("job-cover-1", "cover-file-123", "mp3"); err != nil {
		t.Fatal(err)
	}

	if err := database.UpdateJobMarkCompleted("job-cover-1"); err != nil {
		t.Fatal(err)
	}

	got, err := database.GetJobByTaskID("job-cover-1")
	if err != nil || got == nil {
		t.Fatal(err)
	}
	if got.Status != StatusCompleted {
		t.Errorf("status: got %s", got.Status)
	}
	if got.FileID != "cover-file-123" {
		t.Errorf("file id: got %s", got.FileID)
	}
	if got.AudioFormat != "mp3" {
		t.Errorf("audio format: got %s", got.AudioFormat)
	}
}
