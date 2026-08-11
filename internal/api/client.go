package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Client struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

func NewClient(apiKey string) *Client {
	return &Client{
		APIKey:  apiKey,
		BaseURL: "https://api.minimax.io",
		HTTPClient: &http.Client{
			Timeout: 300 * time.Second,
		},
	}
}

func (c *Client) CreateVideoGeneration(ctx context.Context, req CreateVideoReq) (*CreateVideoResp, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal create req: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/video_generation", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	var createResp CreateVideoResp
	if err := json.Unmarshal(respBody, &createResp); err != nil {
		return nil, fmt.Errorf("unmarshal create resp: %w", err)
	}

	c.logAPI("POST", "/v1/video_generation", req, createResp, resp.StatusCode)

	return &createResp, nil
}

// CreateVideoGenerationV2 creates a MiniMax-H3 (and future V2) video task.
// Errors from non-2xx responses are returned as Go errors (V2 uses HTTP status + OAI error body).
func (c *Client) CreateVideoGenerationV2(ctx context.Context, req CreateVideoV2Req) (*CreateVideoV2Resp, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal create v2 req: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v2/video_generation", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.logAPI("POST", "/v2/video_generation", redactVideoV2Req(req), string(respBody), resp.StatusCode)
		return nil, fmt.Errorf("create v2 video: HTTP %d: %s", resp.StatusCode, formatAPIErrorBody(respBody))
	}

	var createResp CreateVideoV2Resp
	if err := json.Unmarshal(respBody, &createResp); err != nil {
		return nil, fmt.Errorf("unmarshal create v2 resp: %w", err)
	}

	c.logAPI("POST", "/v2/video_generation", redactVideoV2Req(req), createResp, resp.StatusCode)
	return &createResp, nil
}

func (c *Client) QueryVideoGeneration(ctx context.Context, taskID string) (*QueryResp, error) {
	endpoint := fmt.Sprintf("/v1/query/video_generation?task_id=%s", url.QueryEscape(taskID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)

	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	var queryResp QueryResp
	if err := json.Unmarshal(respBody, &queryResp); err != nil {
		return nil, fmt.Errorf("unmarshal query resp: %w", err)
	}

	c.logAPI("GET", endpoint, nil, queryResp, resp.StatusCode)

	return &queryResp, nil
}

// QueryVideoGenerationV2 polls a V2 video task by path parameter task_id.
func (c *Client) QueryVideoGenerationV2(ctx context.Context, taskID string) (*QueryVideoV2Resp, error) {
	endpoint := fmt.Sprintf("/v2/query/video_generation/%s", url.PathEscape(taskID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)

	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.logAPI("GET", endpoint, nil, string(respBody), resp.StatusCode)
		return nil, fmt.Errorf("query v2 video: HTTP %d: %s", resp.StatusCode, formatAPIErrorBody(respBody))
	}

	var queryResp QueryVideoV2Resp
	if err := json.Unmarshal(respBody, &queryResp); err != nil {
		return nil, fmt.Errorf("unmarshal query v2 resp: %w", err)
	}

	c.logAPI("GET", endpoint, nil, queryResp, resp.StatusCode)
	return &queryResp, nil
}

func formatAPIErrorBody(body []byte) string {
	var env OAIErrorBody
	if err := json.Unmarshal(body, &env); err == nil {
		if env.Error != nil && env.Error.Message != "" {
			if env.Error.Code != "" {
				return fmt.Sprintf("%s (%s)", env.Error.Message, env.Error.Code)
			}
			return env.Error.Message
		}
		if env.BaseResp.StatusMsg != "" {
			return fmt.Sprintf("status_code=%d status_msg=%s", env.BaseResp.StatusCode, env.BaseResp.StatusMsg)
		}
		if env.Message != "" {
			return env.Message
		}
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 400 {
		s = s[:400] + "..."
	}
	if s == "" {
		return "(empty body)"
	}
	return s
}

func redactVideoV2Req(req CreateVideoV2Req) CreateVideoV2Req {
	out := req
	if len(req.Content) == 0 {
		return out
	}
	out.Content = make([]VideoContentItem, len(req.Content))
	copy(out.Content, req.Content)
	for i := range out.Content {
		item := &out.Content[i]
		if item.ImageURL != nil && len(item.ImageURL.URL) > 64 && strings.HasPrefix(item.ImageURL.URL, "data:") {
			item.ImageURL = &MediaURL{URL: fmt.Sprintf("[data url, %d chars omitted]", len(item.ImageURL.URL))}
		}
		if item.VideoURL != nil && len(item.VideoURL.URL) > 64 && strings.HasPrefix(item.VideoURL.URL, "data:") {
			item.VideoURL = &MediaURL{URL: fmt.Sprintf("[data url, %d chars omitted]", len(item.VideoURL.URL))}
		}
		if item.AudioURL != nil && len(item.AudioURL.URL) > 64 && strings.HasPrefix(item.AudioURL.URL, "data:") {
			item.AudioURL = &MediaURL{URL: fmt.Sprintf("[data url, %d chars omitted]", len(item.AudioURL.URL))}
		}
	}
	return out
}

func (c *Client) RetrieveFile(ctx context.Context, fileID int64) (*DownloadResp, error) {
	endpoint := fmt.Sprintf("/v1/files/retrieve?file_id=%d", fileID)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)

	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	var dlResp DownloadResp
	if err := json.Unmarshal(respBody, &dlResp); err != nil {
		return nil, fmt.Errorf("unmarshal download resp: %w", err)
	}

	c.logAPI("GET", endpoint, map[string]int64{"file_id": fileID}, dlResp, resp.StatusCode)

	return &dlResp, nil
}

func (c *Client) CreateMusicGeneration(ctx context.Context, req CreateMusicReq) (*CreateMusicResp, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal create req: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/music_generation", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	var createResp CreateMusicResp
	if err := json.Unmarshal(respBody, &createResp); err != nil {
		return nil, fmt.Errorf("unmarshal create resp: %w", err)
	}

	c.logAPI("POST", "/v1/music_generation", req, createResp, resp.StatusCode)

	return &createResp, nil
}

func (c *Client) QueryMusicGeneration(ctx context.Context, taskID string) (*QueryMusicResp, error) {
	endpoint := fmt.Sprintf("/v1/query/music_generation?task_id=%s", url.QueryEscape(taskID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)

	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	var queryResp QueryMusicResp
	if err := json.Unmarshal(respBody, &queryResp); err != nil {
		return nil, fmt.Errorf("unmarshal query resp: %w", err)
	}

	c.logAPI("GET", endpoint, nil, queryResp, resp.StatusCode)

	return &queryResp, nil
}

func (c *Client) CreateImageGeneration(ctx context.Context, req CreateImageReq) (*CreateImageResp, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal create req: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/image_generation", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	var createResp CreateImageResp
	if err := json.Unmarshal(respBody, &createResp); err != nil {
		return nil, fmt.Errorf("unmarshal create resp: %w", err)
	}

	c.logAPI("POST", "/v1/image_generation", req, createResp, resp.StatusCode)

	return &createResp, nil
}

func (c *Client) QueryImageGeneration(ctx context.Context, taskID string) (*QueryImageResp, error) {
	return nil, nil
}

func (c *Client) CreateTTS(ctx context.Context, req CreateTTSReq) (*CreateTTSResp, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal create req: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/t2a_v2", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	var createResp CreateTTSResp
	if err := json.Unmarshal(respBody, &createResp); err != nil {
		return nil, fmt.Errorf("unmarshal create resp: %w", err)
	}

	c.logAPI("POST", "/v1/t2a_v2", req, createResp, resp.StatusCode)

	return &createResp, nil
}

func (c *Client) QueryTTS(ctx context.Context, taskID string) (*QueryTTSResp, error) {
	endpoint := fmt.Sprintf("/v1/query/t2a_async_query_v2?task_id=%s", url.QueryEscape(taskID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)

	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	var queryResp QueryTTSResp
	if err := json.Unmarshal(respBody, &queryResp); err != nil {
		return nil, fmt.Errorf("unmarshal query resp: %w", err)
	}

	c.logAPI("GET", endpoint, nil, queryResp, resp.StatusCode)

	return &queryResp, nil
}

func (c *Client) logAPI(method, endpoint string, req, resp interface{}, statusCode int) {
	dir := c.logDir(method, endpoint)
	if dir == "" {
		return
	}

	var taskID string
	switch r := req.(type) {
	case CreateVideoReq:
		taskID = ""
		if r.Model != "" {
			filename := sanitizeFilename(string(r.Model)) + ".json"
			full := filepath.Join(dir, filename)
			logReq := interface{}(req)
			if len(r.FirstFrameImage) > 0 {
				r2 := r
				r2.FirstFrameImage = fmt.Sprintf("[first_frame_image data url, %d chars omitted]", len(r.FirstFrameImage))
				logReq = r2
			}
			entry := APILogEntry{
				Timestamp: time.Now().UTC(),
				Method:    method,
				Endpoint:  endpoint,
				Request:   logReq,
				Response:  resp,
			}
			data, _ := json.MarshalIndent(entry, "", "  ")
			os.WriteFile(full+".tmp", data, 0644)
			os.Rename(full+".tmp", full)
		}
	case CreateVideoV2Req:
		if r.Model != "" {
			filename := sanitizeFilename(string(r.Model)) + ".json"
			full := filepath.Join(dir, filename)
			entry := APILogEntry{
				Timestamp: time.Now().UTC(),
				Method:    method,
				Endpoint:  endpoint,
				Request:   r, // already redacted by caller
				Response:  resp,
			}
			data, _ := json.MarshalIndent(entry, "", "  ")
			os.WriteFile(full+".tmp", data, 0644)
			os.Rename(full+".tmp", full)
		}
	case map[string]interface{}:
		if v, ok := r["file_id"]; ok {
			taskID = fmt.Sprintf("%v", v)
		}
	}

	// Prefer provider task ids from responses for query logs.
	switch r := resp.(type) {
	case QueryResp:
		if r.TaskID != "" {
			taskID = r.TaskID
		}
	case QueryVideoV2Resp:
		if r.Task.ID != "" {
			taskID = r.Task.ID
		}
	case CreateVideoV2Resp:
		if r.TaskID != "" {
			taskID = r.TaskID
		}
	}

	if taskID != "" {
		filename := fmt.Sprintf("%s.json", taskID)
		full := filepath.Join(dir, filename)
		entry := APILogEntry{
			Timestamp: time.Now().UTC(),
			Method:    method,
			Endpoint:  endpoint,
			Request:   req,
			Response:  resp,
		}
		data, _ := json.MarshalIndent(entry, "", "  ")
		os.WriteFile(full+".tmp", data, 0644)
		os.Rename(full+".tmp", full)
	}
}

func (c *Client) logDir(method, endpoint string) string {
	dir := os.ExpandEnv("$HOME/.local/share/mm-video-gen/api-log")
	switch {
	case strings.HasPrefix(endpoint, "/v1/video_generation") && method == http.MethodPost:
		dir = filepath.Join(dir, "create")
	case strings.HasPrefix(endpoint, "/v2/video_generation") && method == http.MethodPost:
		dir = filepath.Join(dir, "create-v2")
	case strings.HasPrefix(endpoint, "/v1/query/video_generation"):
		dir = filepath.Join(dir, "query")
	case strings.HasPrefix(endpoint, "/v2/query/video_generation"):
		dir = filepath.Join(dir, "query-v2")
	case strings.HasPrefix(endpoint, "/v1/files/retrieve"):
		dir = filepath.Join(dir, "download")
	default:
		return ""
	}
	os.MkdirAll(dir, 0755)
	return dir
}

func sanitizeFilename(s string) string {
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.ReplaceAll(s, " ", "_")
	return s
}
