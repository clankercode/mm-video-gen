package api

import "time"

type VideoModel string

const (
	ModelHailuo23Fast  VideoModel = "MiniMax-Hailuo-2.3-Fast"
	ModelHailuo23      VideoModel = "MiniMax-Hailuo-2.3"
	ModelHailuo02      VideoModel = "MiniMax-Hailuo-02"
	ModelT2V01         VideoModel = "T2V-01"
	ModelT2V01Director VideoModel = "T2V-01-Director"
)

func (m VideoModel) SupportsDuration(duration int) bool {
	switch m {
	case ModelHailuo23Fast:
		return duration == 6
	case ModelHailuo23, ModelHailuo02:
		return duration == 6 || duration == 10
	default:
		return duration == 6
	}
}

func (m VideoModel) DefaultResolution() string {
	switch m {
	case ModelHailuo23Fast, ModelHailuo23, ModelHailuo02:
		return "768P"
	default:
		return "720P"
	}
}

type CreateVideoReq struct {
	Model             VideoModel `json:"model"`
	Prompt            string     `json:"prompt"`
	FirstFrameImage   string     `json:"first_frame_image,omitempty"`
	PromptOptimizer   *bool      `json:"prompt_optimizer,omitempty"`
	FastPretreatment  *bool      `json:"fast_pretreatment,omitempty"`
	Duration          int        `json:"duration"`
	Resolution        string     `json:"resolution"`
	CallbackURL       string     `json:"callback_url,omitempty"`
}

type CreateVideoResp struct {
	TaskID   string   `json:"task_id"`
	BaseResp BaseResp `json:"base_resp"`
}

type QueryReq struct {
	TaskID string `json:"task_id"`
}

type QueryResp struct {
	TaskID      string          `json:"task_id"`
	Status      VideoTaskStatus `json:"status"`
	FileID      string          `json:"file_id,omitempty"`
	VideoWidth  int             `json:"video_width,omitempty"`
	VideoHeight int             `json:"video_height,omitempty"`
	BaseResp    QueryBaseResp   `json:"base_resp"`
}

type DownloadReq struct {
	FileID int64 `json:"file_id"`
}

type DownloadResp struct {
	File     FileObject `json:"file"`
	BaseResp BaseResp   `json:"base_resp"`
}

type FileObject struct {
	FileID      int64  `json:"file_id"`
	Bytes       int64  `json:"bytes"`
	CreatedAt   int64  `json:"created_at"`
	Filename    string `json:"filename"`
	Purpose     string `json:"purpose"`
	DownloadURL string `json:"download_url"`
}

type BaseResp struct {
	StatusCode int    `json:"status_code"`
	StatusMsg  string `json:"status_msg"`
}

type QueryBaseResp struct {
	StatusCode int    `json:"status_code"`
	StatusMsg  string `json:"status_msg"`
}

type VideoTaskStatus string

const (
	StatusPreparing  VideoTaskStatus = "Preparing"
	StatusQueueing   VideoTaskStatus = "Queueing"
	StatusProcessing VideoTaskStatus = "Processing"
	StatusSuccess    VideoTaskStatus = "Success"
	StatusFail       VideoTaskStatus = "Fail"
)

type MusicModel string

const (
	ModelMusic25 MusicModel = "music-2.5"
	ModelMusic26 MusicModel = "music-2.6"
)

type CreateMusicReq struct {
	Model    MusicModel `json:"model"`
	Prompt   string     `json:"prompt"`
	Lyrics   string     `json:"lyrics,omitempty"`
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

type MusicTaskStatus int

const (
	MusicStatusProcessing MusicTaskStatus = 1
	MusicStatusSuccess   MusicTaskStatus = 2
)

type APILogEntry struct {
	Timestamp time.Time   `json:"timestamp"`
	Method    string      `json:"method"`
	Endpoint  string      `json:"endpoint"`
	Request   interface{} `json:"request"`
	Response  interface{} `json:"response"`
}
