package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type DB struct {
	*sql.DB
}

func Open(dir string) (*DB, error) {
	os.MkdirAll(dir, 0755)
	path := filepath.Join(dir, "mm-video-gen.db")
	sqlDB, err := sql.Open("sqlite3", path+"?_journal=WAL&_busy_timeout=5000")
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	if err := sqlDB.Ping(); err != nil {
		return nil, fmt.Errorf("ping db: %w", err)
	}
	db := &DB{DB: sqlDB}
	if err := db.migrate(); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if err := db.ensureMinimaxTaskIDColumn(); err != nil {
		return nil, err
	}
	if err := db.ensureFirstFrameWebpColumn(); err != nil {
		return nil, err
	}
	if err := db.ensureQuotaTables(); err != nil {
		return nil, err
	}
	if err := db.ensureQuotaStateTable(); err != nil {
		return nil, err
	}
	if err := db.ensureJobTypeColumn(); err != nil {
		return nil, err
	}
	if err := db.ensureAudioFormatColumn(); err != nil {
		return nil, err
	}
	if err := db.ensureVoiceIDColumn(); err != nil {
		return nil, err
	}
	return db, nil
}

func (db *DB) migrate() error {
	schema := `
	CREATE TABLE IF NOT EXISTS jobs (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		task_id      TEXT    UNIQUE NOT NULL,
		minimax_task_id TEXT,
		prompt       TEXT    NOT NULL,
		model        TEXT    NOT NULL,
		duration     INTEGER NOT NULL DEFAULT 6,
		resolution   TEXT    NOT NULL DEFAULT '768P',
		symlink_path TEXT    NOT NULL,
		first_frame_image_webp BLOB,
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
	CREATE INDEX IF NOT EXISTS idx_jobs_status ON jobs(status);
	CREATE INDEX IF NOT EXISTS idx_jobs_task_id ON jobs(task_id);
	`
	_, err := db.Exec(schema)
	return err
}

func (db *DB) ensureMinimaxTaskIDColumn() error {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('jobs') WHERE name = 'minimax_task_id'`).Scan(&n)
	if err != nil {
		return fmt.Errorf("pragma jobs: %w", err)
	}
	if n > 0 {
		return nil
	}
	if _, err := db.Exec(`ALTER TABLE jobs ADD COLUMN minimax_task_id TEXT`); err != nil {
		return fmt.Errorf("add minimax_task_id: %w", err)
	}
	return nil
}

func (db *DB) ensureFirstFrameWebpColumn() error {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('jobs') WHERE name = 'first_frame_image_webp'`).Scan(&n)
	if err != nil {
		return fmt.Errorf("pragma jobs: %w", err)
	}
	if n > 0 {
		return nil
	}
	if _, err := db.Exec(`ALTER TABLE jobs ADD COLUMN first_frame_image_webp BLOB`); err != nil {
		return fmt.Errorf("add first_frame_image_webp: %w", err)
	}
	return nil
}

func (db *DB) ensureQuotaTables() error {
	_, err := db.Exec(`
	CREATE TABLE IF NOT EXISTS worker_meta (
		key   TEXT PRIMARY KEY NOT NULL,
		value TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS submission_quota (
		model      TEXT NOT NULL,
		period_key TEXT NOT NULL,
		count      INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (model, period_key)
	);
	`)
	return err
}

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

func (db *DB) ensureVoiceIDColumn() error {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('jobs') WHERE name = 'voice_id'`).Scan(&n)
	if err != nil {
		return fmt.Errorf("pragma jobs: %w", err)
	}
	if n > 0 {
		return nil
	}
	if _, err := db.Exec(`ALTER TABLE jobs ADD COLUMN voice_id TEXT`); err != nil {
		return fmt.Errorf("add voice_id: %w", err)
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

func (db *DB) InsertJob(job *Job) error {
	job.CreatedAt = time.Now().UTC()
	job.UpdatedAt = job.CreatedAt
	job.ExpiresAt = job.CreatedAt.Add(30 * 24 * time.Hour)
	result, err := db.Exec(
		`INSERT INTO jobs (task_id, prompt, model, duration, resolution, symlink_path, first_frame_image_webp, status, created_at, updated_at, expires_at, job_type, audio_format, voice_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		job.TaskID, job.Prompt, job.Model, job.Duration, job.Resolution, job.SymlinkPath, nullableBytes(job.FirstFrameWebp), job.Status, job.CreatedAt, job.UpdatedAt, job.ExpiresAt, job.JobType, nullableString(job.AudioFormat), nullableString(job.VoiceID),
	)
	if err != nil {
		return fmt.Errorf("insert job: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return fmt.Errorf("last insert id: %w", err)
	}
	job.ID = id
	return nil
}

func nullableBytes(b []byte) interface{} {
	if len(b) == 0 {
		return nil
	}
	return b
}

func nullableString(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

func (db *DB) GetJobByTaskID(taskID string) (*Job, error) {
	job := &Job{}
	var firstFrame []byte
	err := db.QueryRow(
		`SELECT id, task_id, COALESCE(minimax_task_id, ''), prompt, model, duration, resolution, symlink_path, first_frame_image_webp, status,
		        COALESCE(file_id, ''), COALESCE(video_width, 0), COALESCE(video_height, 0), COALESCE(error_msg, ''), created_at, updated_at, completed_at, expires_at,
		        COALESCE(job_type, 'video'), COALESCE(audio_format, ''), COALESCE(voice_id, '')
		 FROM jobs WHERE task_id = ?`, taskID,
	).Scan(&job.ID, &job.TaskID, &job.MinimaxTaskID, &job.Prompt, &job.Model, &job.Duration, &job.Resolution, &job.SymlinkPath, &firstFrame, &job.Status,
		&job.FileID, &job.VideoWidth, &job.VideoHeight, &job.ErrorMsg, &job.CreatedAt, &job.UpdatedAt, &job.CompletedAt, &job.ExpiresAt,
		&job.JobType, &job.AudioFormat, &job.VoiceID,
	)
	job.FirstFrameWebp = cloneBytes(firstFrame)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get job: %w", err)
	}
	return job, nil
}

func (db *DB) GetJobByID(id int64) (*Job, error) {
	job := &Job{}
	var firstFrame []byte
	err := db.QueryRow(
		`SELECT id, task_id, COALESCE(minimax_task_id, ''), prompt, model, duration, resolution, symlink_path, first_frame_image_webp, status,
		        COALESCE(file_id, ''), COALESCE(video_width, 0), COALESCE(video_height, 0), COALESCE(error_msg, ''), created_at, updated_at, completed_at, expires_at,
		        COALESCE(job_type, 'video'), COALESCE(audio_format, ''), COALESCE(voice_id, '')
		 FROM jobs WHERE id = ?`, id,
	).Scan(&job.ID, &job.TaskID, &job.MinimaxTaskID, &job.Prompt, &job.Model, &job.Duration, &job.Resolution, &job.SymlinkPath, &firstFrame, &job.Status,
		&job.FileID, &job.VideoWidth, &job.VideoHeight, &job.ErrorMsg, &job.CreatedAt, &job.UpdatedAt, &job.CompletedAt, &job.ExpiresAt,
		&job.JobType, &job.AudioFormat, &job.VoiceID,
	)
	job.FirstFrameWebp = cloneBytes(firstFrame)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get job: %w", err)
	}
	return job, nil
}

func cloneBytes(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

func (db *DB) UpdateJobStatus(taskID string, status JobStatus) error {
	_, err := db.Exec(
		`UPDATE jobs SET status = ?, updated_at = ? WHERE task_id = ?`,
		status, time.Now().UTC(), taskID,
	)
	return err
}

func (db *DB) UpdateJobMinimaxTaskID(clientTaskID, minimaxTaskID string) error {
	_, err := db.Exec(
		`UPDATE jobs SET minimax_task_id = ?, updated_at = ? WHERE task_id = ?`,
		minimaxTaskID, time.Now().UTC(), clientTaskID,
	)
	return err
}

func (db *DB) UpdateJobFileReady(clientTaskID, fileID string, width, height int) error {
	_, err := db.Exec(
		`UPDATE jobs SET file_id = ?, video_width = ?, video_height = ?, updated_at = ? WHERE task_id = ?`,
		fileID, width, height, time.Now().UTC(), clientTaskID,
	)
	return err
}

func (db *DB) UpdateJobFileReadyMusic(clientTaskID, fileID, audioFormat string) error {
	_, err := db.Exec(
		`UPDATE jobs SET file_id = ?, audio_format = ?, updated_at = ? WHERE task_id = ?`,
		fileID, audioFormat, time.Now().UTC(), clientTaskID,
	)
	return err
}

func (db *DB) UpdateJobFileReadyTTS(clientTaskID, fileID string) error {
	_, err := db.Exec(
		`UPDATE jobs SET file_id = ?, updated_at = ? WHERE task_id = ?`,
		fileID, time.Now().UTC(), clientTaskID,
	)
	return err
}

func (db *DB) UpdateJobMarkCompleted(clientTaskID string) error {
	now := time.Now().UTC()
	_, err := db.Exec(
		`UPDATE jobs SET status = ?, updated_at = ?, completed_at = ? WHERE task_id = ?`,
		StatusCompleted, now, now, clientTaskID,
	)
	return err
}

func (db *DB) UpdateJobFailed(taskID string, errorMsg string) error {
	_, err := db.Exec(
		`UPDATE jobs SET status = ?, error_msg = ?, updated_at = ? WHERE task_id = ?`,
		StatusFailed, errorMsg, time.Now().UTC(), taskID,
	)
	return err
}

func (db *DB) UpdateJobWaitingForQuota(taskID string, errorMsg string) error {
	_, err := db.Exec(
		`UPDATE jobs SET status = ?, error_msg = ?, minimax_task_id = NULL, updated_at = ? WHERE task_id = ?`,
		StatusWaitingForQuota, errorMsg, time.Now().UTC(), taskID,
	)
	return err
}

// UpdateFailedJobToWaitingForQuota moves a terminal failed job back to the quota
// deferral queue so it can be promoted to pending on the next quota window.
// Clears provider ids and file metadata so the worker will run a fresh create.
func (db *DB) UpdateFailedJobToWaitingForQuota(taskID string) error {
	msg := "moved from failed to waiting_for_quota (manual defer)"
	res, err := db.Exec(
		`UPDATE jobs SET status = ?, error_msg = ?, minimax_task_id = NULL, file_id = NULL,
			video_width = NULL, video_height = NULL, updated_at = ?
		 WHERE task_id = ? AND status = ?`,
		StatusWaitingForQuota, msg, time.Now().UTC(), taskID, StatusFailed,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("no failed job with task_id %q", taskID)
	}
	return nil
}

func (db *DB) GetSubmissionCount(model, periodKey string) (int, error) {
	var n int
	err := db.QueryRow(
		`SELECT COALESCE(count, 0) FROM submission_quota WHERE model = ? AND period_key = ?`,
		model, periodKey,
	).Scan(&n)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return n, nil
}

func (db *DB) IncrementSubmissionCount(model, periodKey string) error {
	_, err := db.Exec(
		`INSERT INTO submission_quota (model, period_key, count) VALUES (?, ?, 1)
		 ON CONFLICT(model, period_key) DO UPDATE SET count = count + 1`,
		model, periodKey,
	)
	return err
}

const metaKeyLastQuotaPeriod = "last_processed_quota_period"

// RunQuotaPeriodMaintenance advances persisted quota-period metadata when the quota
// clock window (see internal/quota) changes. When crossing into a new window, jobs in
// waiting_for_quota are moved back to pending for the worker to retry.
func (db *DB) RunQuotaPeriodMaintenance(periodKey string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}

	var last string
	qerr := tx.QueryRow(`SELECT value FROM worker_meta WHERE key = ?`, metaKeyLastQuotaPeriod).Scan(&last)
	if qerr == sql.ErrNoRows {
		last = ""
	} else if qerr != nil {
		_ = tx.Rollback()
		return qerr
	}

	if last == periodKey {
		return tx.Commit()
	}

	// Real rollover: last meta was a different period. Bootstrap: last is empty but
	// there are still waiting_for_quota rows (e.g. restored DB without worker_meta).
	shouldPromote := last != ""
	if !shouldPromote {
		var n int
		if cerr := tx.QueryRow(`SELECT COUNT(*) FROM jobs WHERE status = ?`, StatusWaitingForQuota).Scan(&n); cerr != nil {
			_ = tx.Rollback()
			return cerr
		}
		shouldPromote = n > 0
	}

	if shouldPromote {
		if _, err = tx.Exec(
			`UPDATE jobs SET status = ?, error_msg = '', minimax_task_id = NULL, updated_at = ? WHERE status = ?`,
			StatusPending, time.Now().UTC(), StatusWaitingForQuota,
		); err != nil {
			_ = tx.Rollback()
			return err
		}
	}

	if _, err = tx.Exec(
		`INSERT INTO worker_meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		metaKeyLastQuotaPeriod, periodKey,
	); err != nil {
		_ = tx.Rollback()
		return err
	}

	return tx.Commit()
}

func (db *DB) UpdateJobCancelled(taskID string) error {
	_, err := db.Exec(
		`UPDATE jobs SET status = ?, updated_at = ? WHERE task_id = ?`,
		StatusCancelled, time.Now().UTC(), taskID,
	)
	return err
}

func (db *DB) GetIncompleteJobs() ([]*Job, error) {
	rows, err := db.Query(
		`SELECT id, task_id, COALESCE(minimax_task_id, ''), prompt, model, duration, resolution, symlink_path, first_frame_image_webp, status,
		        COALESCE(file_id, ''), COALESCE(video_width, 0), COALESCE(video_height, 0), COALESCE(error_msg, ''), created_at, updated_at, completed_at, expires_at,
		        COALESCE(job_type, 'video'), COALESCE(audio_format, ''), COALESCE(voice_id, '')
		 FROM jobs WHERE status IN ('pending', 'queueing', 'processing', 'waiting_for_quota') ORDER BY created_at ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("query incomplete jobs: %w", err)
	}
	defer rows.Close()
	return scanJobs(rows)
}

func (db *DB) GetJobsIncompleteDesc() ([]*Job, error) {
	rows, err := db.Query(
		`SELECT id, task_id, COALESCE(minimax_task_id, ''), prompt, model, duration, resolution, symlink_path, first_frame_image_webp, status,
		        COALESCE(file_id, ''), COALESCE(video_width, 0), COALESCE(video_height, 0), COALESCE(error_msg, ''), created_at, updated_at, completed_at, expires_at,
		        COALESCE(job_type, 'video'), COALESCE(audio_format, ''), COALESCE(voice_id, '')
		 FROM jobs WHERE status IN ('pending', 'queueing', 'processing', 'waiting_for_quota') ORDER BY created_at DESC`,
	)
	if err != nil {
		return nil, fmt.Errorf("query incomplete jobs: %w", err)
	}
	defer rows.Close()
	return scanJobs(rows)
}

func (db *DB) GetJobsByStatus(status JobStatus) ([]*Job, error) {
	rows, err := db.Query(
		`SELECT id, task_id, COALESCE(minimax_task_id, ''), prompt, model, duration, resolution, symlink_path, first_frame_image_webp, status,
		        COALESCE(file_id, ''), COALESCE(video_width, 0), COALESCE(video_height, 0), COALESCE(error_msg, ''), created_at, updated_at, completed_at, expires_at,
		        COALESCE(job_type, 'video'), COALESCE(audio_format, ''), COALESCE(voice_id, '')
		 FROM jobs WHERE status = ? ORDER BY created_at DESC`, status,
	)
	if err != nil {
		return nil, fmt.Errorf("query jobs by status: %w", err)
	}
	defer rows.Close()
	return scanJobs(rows)
}

func (db *DB) GetAllJobs() ([]*Job, error) {
	rows, err := db.Query(
		`SELECT id, task_id, COALESCE(minimax_task_id, ''), prompt, model, duration, resolution, symlink_path, first_frame_image_webp, status,
		        COALESCE(file_id, ''), COALESCE(video_width, 0), COALESCE(video_height, 0), COALESCE(error_msg, ''), created_at, updated_at, completed_at, expires_at,
		        COALESCE(job_type, 'video'), COALESCE(audio_format, ''), COALESCE(voice_id, '')
		 FROM jobs ORDER BY created_at DESC LIMIT 100`,
	)
	if err != nil {
		return nil, fmt.Errorf("query all jobs: %w", err)
	}
	defer rows.Close()
	return scanJobs(rows)
}

func (db *DB) ExpireOldJobs() (int64, error) {
	now := time.Now().UTC()
	result, err := db.Exec(
		`UPDATE jobs SET status = ? WHERE status IN ('pending', 'queueing', 'processing', 'waiting_for_quota') AND expires_at < ?`,
		StatusExpired, now,
	)
	if err != nil {
		return 0, fmt.Errorf("expire jobs: %w", err)
	}
	return result.RowsAffected()
}

type QuotaState struct {
	Model          string
	Period5hUsed  int64
	Period5hLimit  int64
	Period5hReset  time.Time
	PeriodWkUsed  int64
	PeriodWkLimit  int64
	PeriodWkReset  time.Time
	LastFetched    time.Time
}

func (db *DB) UpsertQuotaState(s *QuotaState) error {
	_, err := db.Exec(
		`INSERT INTO quota_state (model, period_5h_used, period_5h_limit, period_5h_reset_at, period_wk_used, period_wk_limit, period_wk_reset_at, last_fetched)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(model) DO UPDATE SET
		 	period_5h_used = excluded.period_5h_used,
		 	period_5h_limit = excluded.period_5h_limit,
		 	period_5h_reset_at = excluded.period_5h_reset_at,
		 	period_wk_used = excluded.period_wk_used,
		 	period_wk_limit = excluded.period_wk_limit,
		 	period_wk_reset_at = excluded.period_wk_reset_at,
		 	last_fetched = excluded.last_fetched`,
		s.Model, s.Period5hUsed, s.Period5hLimit, s.Period5hReset, s.PeriodWkUsed, s.PeriodWkLimit, s.PeriodWkReset, s.LastFetched,
	)
	return err
}

func (db *DB) GetAllQuotaState() ([]*QuotaState, error) {
	rows, err := db.Query(`SELECT model, period_5h_used, period_5h_limit, period_5h_reset_at, period_wk_used, period_wk_limit, period_wk_reset_at, last_fetched FROM quota_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var states []*QuotaState
	for rows.Next() {
		s := &QuotaState{}
		var period5hReset, periodWkReset, lastFetched sql.NullTime
		err := rows.Scan(&s.Model, &s.Period5hUsed, &s.Period5hLimit, &period5hReset, &s.PeriodWkUsed, &s.PeriodWkLimit, &periodWkReset, &lastFetched)
		if err != nil {
			return nil, err
		}
		if period5hReset.Valid {
			s.Period5hReset = period5hReset.Time
		}
		if periodWkReset.Valid {
			s.PeriodWkReset = periodWkReset.Time
		}
		if lastFetched.Valid {
			s.LastFetched = lastFetched.Time
		}
		states = append(states, s)
	}
	return states, rows.Err()
}

func (db *DB) PromoteWaitingJobsToPending(model string) error {
	_, err := db.Exec(
		`UPDATE jobs SET status = ?, error_msg = '', minimax_task_id = NULL, updated_at = ? WHERE status = ? AND model = ?`,
		StatusPending, time.Now().UTC(), StatusWaitingForQuota, model,
	)
	return err
}

func scanJobs(rows *sql.Rows) ([]*Job, error) {
	var jobs []*Job
	for rows.Next() {
		job := &Job{}
		var firstFrame []byte
		err := rows.Scan(&job.ID, &job.TaskID, &job.MinimaxTaskID, &job.Prompt, &job.Model, &job.Duration, &job.Resolution, &job.SymlinkPath, &firstFrame, &job.Status,
			&job.FileID, &job.VideoWidth, &job.VideoHeight, &job.ErrorMsg, &job.CreatedAt, &job.UpdatedAt, &job.CompletedAt, &job.ExpiresAt,
			&job.JobType, &job.AudioFormat, &job.VoiceID,
		)
		if err != nil {
			return nil, fmt.Errorf("scan job: %w", err)
		}
		job.FirstFrameWebp = cloneBytes(firstFrame)
		jobs = append(jobs, job)
	}
	return jobs, nil
}
