package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

type ModelRemain struct {
	ModelName       string
	TotalCount      int64
	RemainingCount  int64
	WeeklyTotal     int64
	WeeklyRemaining int64
	StartTime      int64
	EndTime        int64
	WeeklyStartTime int64
	WeeklyEndTime  int64
}

type QuotaAPIResponse struct {
	ModelRemains []ModelRemain
}

type httpClient interface {
	Do(req *http.Request) (*http.Response, error)
}

type APIClient struct {
	httpClient
	apiKey string
}

func NewAPIClient(apiKey string) *APIClient {
	return &APIClient{
		httpClient: &http.Client{Timeout: 30 * time.Second},
		apiKey:     apiKey,
	}
}

func (c *APIClient) FetchQuota(ctx context.Context) (*QuotaAPIResponse, error) {
	url := "https://api.minimax.io/v1/api/openplatform/coding_plan/remains"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("non-200 response: %d", resp.StatusCode)
	}

	var raw struct {
		BaseResp struct {
			StatusCode int    `json:"status_code"`
			StatusMsg  string `json:"status_msg"`
		} `json:"base_resp"`
		ModelRemains []struct {
			ModelName            string `json:"model_name"`
			StartTime            int64  `json:"start_time"`
			EndTime              int64  `json:"end_time"`
			RemainsTime          int64  `json:"remains_time"`
			TotalCount           int64  `json:"current_interval_total_count"`
			RemainingCount       int64  `json:"current_interval_usage_count"`
			WeeklyTotal          int64  `json:"current_weekly_total_count"`
			WeeklyRemaining      int64  `json:"current_weekly_usage_count"`
			WeeklyEndTime        int64  `json:"weekly_end_time"`
			WeeklyStartTime      int64  `json:"weekly_start_time"`
		} `json:"model_remains"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	if raw.BaseResp.StatusCode != 0 {
		return nil, fmt.Errorf("API error: %d - %s", raw.BaseResp.StatusCode, raw.BaseResp.StatusMsg)
	}

	result := &QuotaAPIResponse{
		ModelRemains: make([]ModelRemain, len(raw.ModelRemains)),
	}
	for i, m := range raw.ModelRemains {
		result.ModelRemains[i] = ModelRemain{
			ModelName:        m.ModelName,
			TotalCount:       m.TotalCount,
			RemainingCount:   m.RemainingCount,
			WeeklyTotal:      m.WeeklyTotal,
			WeeklyRemaining:  m.WeeklyRemaining,
			StartTime:        m.StartTime,
			EndTime:         m.EndTime,
			WeeklyStartTime:  m.WeeklyStartTime,
			WeeklyEndTime:    m.WeeklyEndTime,
		}
	}

	return result, nil
}
