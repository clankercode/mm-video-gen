package db

import (
	"time"
)

type JobStatus string

const (
	StatusPending         JobStatus = "pending"
	StatusQueueing        JobStatus = "queueing"
	StatusProcessing      JobStatus = "processing"
	StatusWaitingForQuota JobStatus = "waiting_for_quota"
	StatusCompleted       JobStatus = "completed"
	StatusFailed          JobStatus = "failed"
	StatusExpired         JobStatus = "expired"
	StatusCancelled       JobStatus = "cancelled"
)

type JobType string

const (
	JobTypeVideo JobType = "video"
	JobTypeMusic JobType = "music"
	JobTypeImage JobType = "image"
	JobTypeTTS   JobType = "tts"
)

type Job struct {
	ID             int64      `json:"id"`
	TaskID         string     `json:"task_id"`
	MinimaxTaskID  string     `json:"minimax_task_id,omitempty"`
	Prompt         string     `json:"prompt"`
	Model          string     `json:"model"`
	Duration       int        `json:"duration"`
	Resolution     string     `json:"resolution"`
	Ratio          string     `json:"ratio,omitempty"`
	SymlinkPath    string     `json:"symlink_path"`
	FirstFrameWebp []byte     `json:"-"` // lossy WebP for I2V; omitted from list/status JSON
	LastFrameWebp  []byte     `json:"-"` // optional last-frame WebP for H3 fl2v
	Status         JobStatus  `json:"status"`
	FileID         string     `json:"file_id,omitempty"`
	VideoWidth     int        `json:"video_width,omitempty"`
	VideoHeight    int        `json:"video_height,omitempty"`
	ErrorMsg       string     `json:"error_msg,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
	ExpiresAt      time.Time  `json:"expires_at"`
	JobType        JobType    `json:"job_type"`
	AudioFormat    string     `json:"audio_format,omitempty"`
	VoiceID        string     `json:"voice_id,omitempty"`
}
