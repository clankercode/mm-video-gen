package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCreateMusicGeneration_Success(t *testing.T) {
	var receivedBody CreateMusicReq
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method: got %s want POST", r.Method)
		}
		if r.URL.Path != "/v1/music_generation" {
			t.Errorf("path: got %s want /v1/music_generation", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("auth: got %s", r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&receivedBody); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		json.NewEncoder(w).Encode(CreateMusicResp{
			Data: struct {
				Audio string `json:"audio"`
			}{Audio: "66616b652d6d7033"}, // hex("fake-mp3")
			BaseResp: BaseResp{StatusCode: 0, StatusMsg: "success"},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.CreateMusicGeneration(context.Background(), CreateMusicReq{
		Model:  ModelMusic25,
		Prompt: "a happy song",
	})
	if err != nil {
		t.Fatalf("create music: %v", err)
	}
	audio := resp.Data.Audio
	if audio != "66616b652d6d7033" {
		t.Errorf("audio: got %s", audio)
	}
	if receivedBody.Model != ModelMusic25 {
		t.Errorf("model in body: got %s", receivedBody.Model)
	}
}

func TestCreateMusicGeneration_APIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	_, err := client.CreateMusicGeneration(context.Background(), CreateMusicReq{
		Model:  ModelMusic25,
		Prompt: "test",
	})
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestQueryMusicGeneration_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/query/music_generation" {
			t.Errorf("path: got %s", r.URL.Path)
		}
		if r.URL.Query().Get("task_id") != "music-task-abc" {
			t.Errorf("task_id query: got %s", r.URL.Query().Get("task_id"))
		}
		json.NewEncoder(w).Encode(QueryMusicResp{
			TaskID:      "music-task-abc",
			Status:      2,
			FileID:      "file-123",
			AudioFormat: "mp3",
			BaseResp:    QueryBaseResp{StatusCode: 0, StatusMsg: "success"},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.QueryMusicGeneration(context.Background(), "music-task-abc")
	if err != nil {
		t.Fatalf("query music: %v", err)
	}
	if resp.FileID != "file-123" {
		t.Errorf("file id: got %s", resp.FileID)
	}
	if resp.AudioFormat != "mp3" {
		t.Errorf("audio format: got %s", resp.AudioFormat)
	}
}

func TestQueryMusicGeneration_NotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(QueryMusicResp{
			BaseResp: QueryBaseResp{StatusCode: 1003, StatusMsg: "task not found"},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.QueryMusicGeneration(context.Background(), "nonexistent")
	if err != nil {
		t.Fatalf("query music: %v", err)
	}
	if resp.BaseResp.StatusCode != 1003 {
		t.Errorf("status code: got %d", resp.BaseResp.StatusCode)
	}
}

func TestCreateImageGeneration_Success(t *testing.T) {
	var receivedBody CreateImageReq
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/image_generation" {
			t.Errorf("path: got %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&receivedBody); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		json.NewEncoder(w).Encode(CreateImageResp{
			BaseResp: BaseResp{StatusCode: 0, StatusMsg: "success"},
			Data: ImageData{
				ImageURLs:   []string{"https://cdn.example.com/image.png"},
				ImageBase64: nil,
			},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.CreateImageGeneration(context.Background(), CreateImageReq{
		Model:  ModelImage01,
		Prompt: "a beautiful sunset",
	})
	if err != nil {
		t.Fatalf("create image: %v", err)
	}
	if len(resp.Data.ImageURLs) != 1 {
		t.Fatalf("image urls: got %d", len(resp.Data.ImageURLs))
	}
	if receivedBody.Model != ModelImage01 {
		t.Errorf("model: got %s", receivedBody.Model)
	}
}

func TestCreateImageGeneration_Base64Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(CreateImageResp{
			BaseResp: BaseResp{StatusCode: 0, StatusMsg: "success"},
			Data: ImageData{
				ImageURLs:   nil,
				ImageBase64: []string{"data:image/png;base64,SGVsbG8="},
			},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.CreateImageGeneration(context.Background(), CreateImageReq{
		Model:  ModelImage01,
		Prompt: "test",
	})
	if err != nil {
		t.Fatalf("create image: %v", err)
	}
	if len(resp.Data.ImageBase64) != 1 {
		t.Fatalf("image base64: got %d", len(resp.Data.ImageBase64))
	}
}

func TestCreateTTS_Success(t *testing.T) {
	var receivedBody CreateTTSReq
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/t2a_v2" {
			t.Errorf("path: got %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&receivedBody); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		json.NewEncoder(w).Encode(CreateTTSResp{
			Data: struct {
				Audio string `json:"audio"`
			}{Audio: "66616b652d747473"}, // hex("fake-tts")
			BaseResp: BaseResp{StatusCode: 0, StatusMsg: "success"},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.CreateTTS(context.Background(), CreateTTSReq{
		Model: ModelSpeech02HD,
		Text:  "Hello world",
		VoiceSetting: TTSVoiceSetting{
			VoiceID: "male-qnq",
		},
	})
	if err != nil {
		t.Fatalf("create tts: %v", err)
	}
	audio := resp.Data.Audio
	if audio != "66616b652d747473" {
		t.Errorf("audio: got %s", audio)
	}
	if receivedBody.Model != ModelSpeech02HD {
		t.Errorf("model: got %s", receivedBody.Model)
	}
}

func TestCreateTTS_ImmediateCompletion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(CreateTTSResp{
			Data: struct {
				Audio string `json:"audio"`
			}{Audio: "aabbcc"},
			BaseResp: BaseResp{StatusCode: 0, StatusMsg: "success"},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.CreateTTS(context.Background(), CreateTTSReq{
		Model: ModelSpeech02HD,
		Text:  "short text",
		VoiceSetting: TTSVoiceSetting{
			VoiceID: "male-qnq",
		},
	})
	if err != nil {
		t.Fatalf("create tts: %v", err)
	}
	if resp.Data.Audio != "aabbcc" {
		t.Errorf("audio: got %s", resp.Data.Audio)
	}
}

func TestQueryTTS_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/query/t2a_async_query_v2" {
			t.Errorf("path: got %s", r.URL.Path)
		}
		if r.URL.Query().Get("task_id") != "12345" {
			t.Errorf("task_id query: got %s", r.URL.Query().Get("task_id"))
		}
		json.NewEncoder(w).Encode(QueryTTSResp{
			TaskID:   12345,
			Status:   TTSStatusSuccess,
			FileID:   55555,
			BaseResp: QueryBaseResp{StatusCode: 0, StatusMsg: "success"},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.QueryTTS(context.Background(), "12345")
	if err != nil {
		t.Fatalf("query tts: %v", err)
	}
	if resp.Status != TTSStatusSuccess {
		t.Errorf("status: got %s", resp.Status)
	}
	if resp.FileID != 55555 {
		t.Errorf("file id: got %d", resp.FileID)
	}
}

func TestQueryTTS_Processing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(QueryTTSResp{
			TaskID:   12345,
			Status:   TTSStatusProcessing,
			FileID:   0,
			BaseResp: QueryBaseResp{StatusCode: 0, StatusMsg: "processing"},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.QueryTTS(context.Background(), "12345")
	if err != nil {
		t.Fatalf("query tts: %v", err)
	}
	if resp.Status != TTSStatusProcessing {
		t.Errorf("status: got %s want Processing", resp.Status)
	}
}

func TestMusicCover_IsValidModel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body CreateMusicReq
		json.NewDecoder(r.Body).Decode(&body)
		if body.Model != ModelMusicCover {
			t.Errorf("model: got %s want %s", body.Model, ModelMusicCover)
		}
		json.NewEncoder(w).Encode(CreateMusicResp{
			Data: struct {
				Audio string `json:"audio"`
			}{Audio: "636f766572"}, // hex("cover")
			BaseResp: BaseResp{StatusCode: 0, StatusMsg: "success"},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.CreateMusicGeneration(context.Background(), CreateMusicReq{
		Model:  ModelMusicCover,
		Prompt: "make it sound like a cover",
	})
	if err != nil {
		t.Fatalf("create music cover: %v", err)
	}
	if resp.Data.Audio != "636f766572" {
		t.Errorf("audio: got %s", resp.Data.Audio)
	}
}

func TestMusicStatusValues(t *testing.T) {
	if MusicStatusProcessing != 1 {
		t.Errorf("MusicStatusProcessing: got %d want 1", MusicStatusProcessing)
	}
	if MusicStatusSuccess != 2 {
		t.Errorf("MusicStatusSuccess: got %d want 2", MusicStatusSuccess)
	}
}

func TestTTSStatusValues(t *testing.T) {
	if TTSStatusProcessing != "Processing" {
		t.Errorf("TTSStatusProcessing: got %s", TTSStatusProcessing)
	}
	if TTSStatusSuccess != "Success" {
		t.Errorf("TTSStatusSuccess: got %s", TTSStatusSuccess)
	}
	if TTSStatusFailed != "Failed" {
		t.Errorf("TTSStatusFailed: got %s", TTSStatusFailed)
	}
}

func TestImageModel_Values(t *testing.T) {
	if ModelImage01 != "image-01" {
		t.Errorf("ModelImage01: got %s", ModelImage01)
	}
}

func TestTTSModel_Values(t *testing.T) {
	if ModelSpeech02HD != "speech-02-hd" {
		t.Errorf("ModelSpeech02HD: got %s", ModelSpeech02HD)
	}
}

func TestMusicModel_Values(t *testing.T) {
	if ModelMusic25 != "music-2.5" {
		t.Errorf("ModelMusic25: got %s", ModelMusic25)
	}
	if ModelMusic26 != "music-2.6" {
		t.Errorf("ModelMusic26: got %s", ModelMusic26)
	}
	if ModelMusicCover != "music-cover" {
		t.Errorf("ModelMusicCover: got %s", ModelMusicCover)
	}
}

func TestCreateVideoGeneration_CallsCorrectEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/video_generation" {
			t.Errorf("path: got %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(CreateVideoResp{
			TaskID:   "video-task-1",
			BaseResp: BaseResp{StatusCode: 0, StatusMsg: "success"},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.CreateVideoGeneration(context.Background(), CreateVideoReq{
		Model:    ModelHailuo23Fast,
		Prompt:   "test",
		Duration: 6,
	})
	if err != nil {
		t.Fatalf("create video: %v", err)
	}
	if resp.TaskID != "video-task-1" {
		t.Errorf("task id: got %s", resp.TaskID)
	}
}

func TestQueryVideoGeneration_CallsCorrectEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/query/video_generation" {
			t.Errorf("path: got %s", r.URL.Path)
		}
		if r.URL.Query().Get("task_id") != "video-task-abc" {
			t.Errorf("task_id: got %s", r.URL.Query().Get("task_id"))
		}
		json.NewEncoder(w).Encode(QueryResp{
			TaskID:   "video-task-abc",
			Status:   StatusSuccess,
			BaseResp: QueryBaseResp{StatusCode: 0, StatusMsg: "success"},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.QueryVideoGeneration(context.Background(), "video-task-abc")
	if err != nil {
		t.Fatalf("query video: %v", err)
	}
	if resp.TaskID != "video-task-abc" {
		t.Errorf("task id: got %s", resp.TaskID)
	}
}

func TestRetrieveFile_CallsCorrectEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/files/retrieve" {
			t.Errorf("path: got %s", r.URL.Path)
		}
		if r.URL.Query().Get("file_id") != "12345" {
			t.Errorf("file_id: got %s", r.URL.Query().Get("file_id"))
		}
		json.NewEncoder(w).Encode(DownloadResp{
			File:     FileObject{FileID: 12345, Bytes: 1024, Filename: "test.mp4"},
			BaseResp: BaseResp{StatusCode: 0, StatusMsg: "success"},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.RetrieveFile(context.Background(), 12345)
	if err != nil {
		t.Fatalf("retrieve file: %v", err)
	}
	if resp.File.FileID != 12345 {
		t.Errorf("file id: got %d", resp.File.FileID)
	}
}

func TestCreateImageGeneration_QuotaExhaustedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(CreateImageResp{
			BaseResp: BaseResp{StatusCode: 1002, StatusMsg: "rate limit"},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.CreateImageGeneration(context.Background(), CreateImageReq{
		Model:  ModelImage01,
		Prompt: "test",
	})
	if err != nil {
		t.Fatalf("create image: %v", err)
	}
	if resp.BaseResp.StatusCode != 1002 {
		t.Errorf("status code: got %d", resp.BaseResp.StatusCode)
	}
}

func TestCreateTTS_QuotaExhaustedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(CreateTTSResp{
			BaseResp: BaseResp{StatusCode: 1002, StatusMsg: "rate limit"},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.CreateTTS(context.Background(), CreateTTSReq{
		Model: ModelSpeech02HD,
		Text:  "test",
		VoiceSetting: TTSVoiceSetting{
			VoiceID: "male-qnq",
		},
	})
	if err != nil {
		t.Fatalf("create tts: %v", err)
	}
	if resp.BaseResp.StatusCode != 1002 {
		t.Errorf("status code: got %d", resp.BaseResp.StatusCode)
	}
}

func TestCreateVideoGenerationV2_Success(t *testing.T) {
	var received CreateVideoV2Req
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/video_generation" {
			t.Errorf("path: got %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatalf("decode: %v", err)
		}
		json.NewEncoder(w).Encode(CreateVideoV2Resp{TaskID: "h3-task-1"})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.CreateVideoGenerationV2(context.Background(), CreateVideoV2Req{
		Model: ModelH3,
		Content: []VideoContentItem{
			{Type: ContentTypeText, Text: "a dancer on a drone"},
		},
		Resolution: "2K",
		Duration:   5,
		Ratio:      "16:9",
	})
	if err != nil {
		t.Fatalf("create v2: %v", err)
	}
	if resp.TaskID != "h3-task-1" {
		t.Errorf("task id: got %s", resp.TaskID)
	}
	if received.Model != ModelH3 {
		t.Errorf("model: got %s", received.Model)
	}
	if len(received.Content) != 1 || received.Content[0].Text != "a dancer on a drone" {
		t.Errorf("content: %+v", received.Content)
	}
	if received.Ratio != "16:9" || received.Duration != 5 || received.Resolution != "2K" {
		t.Errorf("params: ratio=%s duration=%d res=%s", received.Ratio, received.Duration, received.Resolution)
	}
}

func TestCreateVideoGenerationV2_HTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]string{"message": "invalid ratio", "code": "invalid_request"},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	_, err := client.CreateVideoGenerationV2(context.Background(), CreateVideoV2Req{
		Model:      ModelH3,
		Content:    []VideoContentItem{{Type: ContentTypeText, Text: "x"}},
		Resolution: "2K",
		Duration:   5,
		Ratio:      "adaptive",
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "invalid ratio") {
		t.Errorf("error should include message: %v", err)
	}
}

func TestQueryVideoGenerationV2_Succeeded(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/query/video_generation/h3-task-1" {
			t.Errorf("path: got %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(QueryVideoV2Resp{
			Task: VideoV2Task{
				ID:     "h3-task-1",
				Model:  string(ModelH3),
				Status: V2StatusSucceeded,
				Content: &VideoV2TaskContent{
					URL: "https://cdn.example.com/out.mp4",
				},
				Resolution: "2K",
				Duration:   5,
				Ratio:      "16:9",
			},
		})
	}))
	defer server.Close()

	client := NewClient("test-key")
	client.BaseURL = server.URL
	resp, err := client.QueryVideoGenerationV2(context.Background(), "h3-task-1")
	if err != nil {
		t.Fatalf("query v2: %v", err)
	}
	if resp.Task.Status != V2StatusSucceeded {
		t.Errorf("status: got %s", resp.Task.Status)
	}
	if resp.Task.Content == nil || resp.Task.Content.URL != "https://cdn.example.com/out.mp4" {
		t.Errorf("content url: %+v", resp.Task.Content)
	}
}

func TestVideoModel_H3Helpers(t *testing.T) {
	if !ModelH3.UsesVideoV2() {
		t.Error("H3 should use V2")
	}
	if ModelHailuo23Fast.UsesVideoV2() {
		t.Error("Hailuo Fast should not use V2")
	}
	if !ModelH3.SupportsDuration(5) || !ModelH3.SupportsDuration(15) || ModelH3.SupportsDuration(3) {
		t.Error("H3 duration range wrong")
	}
	if ModelH3.DefaultDuration() != 5 {
		t.Errorf("default duration: %d", ModelH3.DefaultDuration())
	}
	if !ModelH3.SupportsResolution("2K") || !ModelH3.SupportsResolution("768P") {
		t.Error("H3 resolution support wrong")
	}
	if ModelH3.DefaultRatio() != "16:9" {
		t.Errorf("default ratio: %s", ModelH3.DefaultRatio())
	}
	if !ModelH3.SupportsRatio("9:16") || ModelH3.SupportsRatio("banana") {
		t.Error("H3 ratio support wrong")
	}
}
