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
