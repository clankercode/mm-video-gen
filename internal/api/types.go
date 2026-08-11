package api

import "time"

type VideoModel string

const (
	ModelH3            VideoModel = "MiniMax-H3"
	ModelHailuo23Fast  VideoModel = "MiniMax-Hailuo-2.3-Fast"
	ModelHailuo23      VideoModel = "MiniMax-Hailuo-2.3"
	ModelHailuo02      VideoModel = "MiniMax-Hailuo-02"
	ModelT2V01         VideoModel = "T2V-01"
	ModelT2V01Director VideoModel = "T2V-01-Director"
)

// UsesVideoV2 reports whether the model must use /v2/video_generation.
func (m VideoModel) UsesVideoV2() bool {
	return m == ModelH3
}

func (m VideoModel) SupportsDuration(duration int) bool {
	switch m {
	case ModelH3:
		return duration >= 4 && duration <= 15
	case ModelHailuo23Fast:
		return duration == 6
	case ModelHailuo23, ModelHailuo02:
		return duration == 6 || duration == 10
	default:
		return duration == 6
	}
}

func (m VideoModel) DefaultDuration() int {
	switch m {
	case ModelH3:
		return 5
	default:
		return 6
	}
}

func (m VideoModel) DefaultResolution() string {
	switch m {
	case ModelH3:
		return "768P"
	case ModelHailuo23Fast, ModelHailuo23, ModelHailuo02:
		return "768P"
	default:
		return "720P"
	}
}

func (m VideoModel) SupportsResolution(res string) bool {
	switch m {
	case ModelH3:
		return res == "768P" || res == "2K"
	case ModelHailuo23Fast, ModelHailuo23, ModelHailuo02:
		return res == "768P" || res == "1080P"
	default:
		return res == "720P" || res == "768P"
	}
}

// DefaultRatio returns the default aspect ratio for text-to-video.
// Empty means "not sent" (v1 models).
func (m VideoModel) DefaultRatio() string {
	if m == ModelH3 {
		return "16:9"
	}
	return ""
}

func (m VideoModel) SupportsRatio(ratio string) bool {
	if m != ModelH3 {
		return ratio == ""
	}
	switch ratio {
	case "adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16":
		return true
	default:
		return false
	}
}

type CreateVideoReq struct {
	Model            VideoModel `json:"model"`
	Prompt           string     `json:"prompt"`
	FirstFrameImage  string     `json:"first_frame_image,omitempty"`
	PromptOptimizer  *bool      `json:"prompt_optimizer,omitempty"`
	FastPretreatment *bool      `json:"fast_pretreatment,omitempty"`
	Duration         int        `json:"duration"`
	Resolution       string     `json:"resolution"`
	CallbackURL      string     `json:"callback_url,omitempty"`
}

// --- Video Generation V2 (MiniMax-H3) ---

type VideoContentType string

const (
	ContentTypeText     VideoContentType = "text"
	ContentTypeImageURL VideoContentType = "image_url"
	ContentTypeVideoURL VideoContentType = "video_url"
	ContentTypeAudioURL VideoContentType = "audio_url"
)

type VideoContentRole string

const (
	RoleFirstFrame     VideoContentRole = "first_frame"
	RoleLastFrame      VideoContentRole = "last_frame"
	RoleReferenceImage VideoContentRole = "reference_image"
	RoleReferenceVideo VideoContentRole = "reference_video"
	RoleReferenceAudio VideoContentRole = "reference_audio"
)

type MediaURL struct {
	URL string `json:"url"`
}

type VideoContentItem struct {
	Type     VideoContentType `json:"type"`
	Text     string           `json:"text,omitempty"`
	ImageURL *MediaURL        `json:"image_url,omitempty"`
	VideoURL *MediaURL        `json:"video_url,omitempty"`
	AudioURL *MediaURL        `json:"audio_url,omitempty"`
	Role     VideoContentRole `json:"role,omitempty"`
}

type CreateVideoV2Req struct {
	Model       VideoModel         `json:"model"`
	Content     []VideoContentItem `json:"content"`
	Resolution  string             `json:"resolution"`
	Duration    int                `json:"duration"`
	Ratio       string             `json:"ratio,omitempty"`
	CallbackURL string             `json:"callback_url,omitempty"`
}

type CreateVideoV2Resp struct {
	TaskID string `json:"task_id"`
	// Some gateways still wrap errors in base_resp.
	BaseResp BaseResp `json:"base_resp"`
}

type VideoV2TaskStatus string

const (
	V2StatusQueued    VideoV2TaskStatus = "queued"
	V2StatusRunning   VideoV2TaskStatus = "running"
	V2StatusSucceeded VideoV2TaskStatus = "succeeded"
	V2StatusFailed    VideoV2TaskStatus = "failed"
	V2StatusCancelled VideoV2TaskStatus = "cancelled"
)

type VideoV2TaskError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type VideoV2TaskContent struct {
	URL    string `json:"url,omitempty"`
	Prompt string `json:"prompt,omitempty"`
}

type VideoV2TaskUsage struct {
	TotalSeconds      int `json:"total_seconds,omitempty"`
	InputSeconds      int `json:"input_seconds,omitempty"`
	OutputSeconds     int `json:"output_seconds,omitempty"`
	InputImageCount   int `json:"input_image_count,omitempty"`
	TotalTokens       int `json:"total_tokens,omitempty"`
	PromptTokens      int `json:"prompt_tokens,omitempty"`
	CompletionTokens  int `json:"completion_tokens,omitempty"`
}

type VideoV2Task struct {
	ID         string              `json:"id"`
	Model      string              `json:"model"`
	Status     VideoV2TaskStatus   `json:"status"`
	Error      *VideoV2TaskError   `json:"error,omitempty"`
	CreatedAt  int64               `json:"created_at,omitempty"`
	UpdatedAt  int64               `json:"updated_at,omitempty"`
	Content    *VideoV2TaskContent `json:"content,omitempty"`
	Resolution string              `json:"resolution,omitempty"`
	Duration   int                 `json:"duration,omitempty"`
	Usage      *VideoV2TaskUsage   `json:"usage,omitempty"`
	Ratio      string              `json:"ratio,omitempty"`
	TaskType   string              `json:"task_type,omitempty"`
	Modality   string              `json:"modality,omitempty"`
}

type QueryVideoV2Resp struct {
	Task VideoV2Task `json:"task"`
}

// OAI-style error envelope used by V2 endpoints on non-2xx.
type OAIErrorBody struct {
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    string `json:"code"`
	} `json:"error"`
	// Fallback fields some MiniMax responses use
	BaseResp BaseResp `json:"base_resp"`
	Message  string   `json:"message"`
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
	ModelMusic25    MusicModel = "music-2.5"
	ModelMusic26    MusicModel = "music-2.6"
	ModelMusicCover MusicModel = "music-cover"
)

type CreateMusicReq struct {
	Model          MusicModel `json:"model"`
	Prompt         string     `json:"prompt"`
	Lyrics         string     `json:"lyrics,omitempty"`
	Callback       string     `json:"callback_url,omitempty"`
	IsInstrumental bool       `json:"is_instrumental,omitempty"`
	OutputFormat   string     `json:"output_format,omitempty"`
}

type CreateMusicResp struct {
	Data struct {
		Audio string `json:"audio"`
	} `json:"data"`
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

type ImageModel string

const (
	ModelImage01 ImageModel = "image-01"
)

type CreateImageReq struct {
	Model          ImageModel `json:"model"`
	Prompt         string     `json:"prompt"`
	AspectRatio    string     `json:"aspect_ratio,omitempty"`
	Width         int        `json:"width,omitempty"`
	Height        int        `json:"height,omitempty"`
	ResponseFormat string     `json:"response_format,omitempty"`
	Seed          int64      `json:"seed,omitempty"`
	N             int        `json:"n,omitempty"`
	PromptOptimizer bool      `json:"prompt_optimizer,omitempty"`
}

type CreateImageResp struct {
	Data   ImageData   `json:"data"`
	Meta   ImageMeta   `json:"metadata,omitempty"`
	ID     string     `json:"id,omitempty"`
	BaseResp BaseResp  `json:"base_resp"`
}

type ImageData struct {
	ImageURLs   []string `json:"image_urls,omitempty"`
	ImageBase64 []string `json:"image_base64,omitempty"`
}

type ImageMeta struct {
	SuccessCount interface{} `json:"success_count"`
	FailedCount  interface{} `json:"failed_count"`
}

type QueryImageResp struct {
	Data   ImageData   `json:"data,omitempty"`
	Meta   ImageMeta   `json:"metadata,omitempty"`
	BaseResp QueryBaseResp `json:"base_resp"`
}

type TTSModel string

const (
	ModelSpeech28HD   TTSModel = "speech-2.8-hd"
	ModelSpeech28Turbo TTSModel = "speech-2.8-turbo"
	ModelSpeech26HD   TTSModel = "speech-2.6-hd"
	ModelSpeech26Turbo TTSModel = "speech-2.6-turbo"
	ModelSpeech02HD   TTSModel = "speech-02-hd"
	ModelSpeech02Turbo TTSModel = "speech-02-turbo"
	ModelSpeech01HD   TTSModel = "speech-01-hd"
	ModelSpeech01Turbo TTSModel = "speech-01-turbo"
)

type CreateTTSReq struct {
	Model          TTSModel       `json:"model"`
	Text          string         `json:"text,omitempty"`
	TextFileID    int64          `json:"text_file_id,omitempty"`
	VoiceSetting  TTSVoiceSetting `json:"voice_setting"`
	AudioSetting  TTSAudioSetting `json:"audio_setting,omitempty"`
	LanguageBoost string          `json:"language_boost,omitempty"`
}

type TTSVoiceSetting struct {
	VoiceID           string  `json:"voice_id"`
	Speed             float64 `json:"speed,omitempty"`
	Vol               float64 `json:"vol,omitempty"`
	Pitch             int     `json:"pitch,omitempty"`
	Emotion           string  `json:"emotion,omitempty"`
	EnglishNormalization bool   `json:"english_normalization,omitempty"`
	LatexRead         bool    `json:"latex_read,omitempty"`
}

type TTSAudioSetting struct {
	AudioSampleRate int    `json:"audio_sample_rate,omitempty"`
	Bitrate         int    `json:"bitrate,omitempty"`
	Format          string `json:"format,omitempty"`
	Channel         int    `json:"channel,omitempty"`
}

type CreateTTSResp struct {
	Data struct {
		Audio string `json:"audio"`
	} `json:"data"`
	BaseResp BaseResp `json:"base_resp"`
}

type TTSStatus string

const (
	TTSStatusProcessing TTSStatus = "Processing"
	TTSStatusSuccess   TTSStatus = "Success"
	TTSStatusFailed    TTSStatus = "Failed"
	TTSStatusExpired   TTSStatus = "Expired"
)

type QueryTTSResp struct {
	TaskID   int64         `json:"task_id"`
	Status   TTSStatus     `json:"status"`
	FileID   int64         `json:"file_id,omitempty"`
	BaseResp QueryBaseResp `json:"base_resp"`
}

type APILogEntry struct {
	Timestamp time.Time   `json:"timestamp"`
	Method    string      `json:"method"`
	Endpoint  string      `json:"endpoint"`
	Request   interface{} `json:"request"`
	Response  interface{} `json:"response"`
}
