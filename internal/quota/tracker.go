package quota

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/art-experiments/mm-video-gen/internal/db"
)

type Tracker struct {
	db        *db.DB
	apiClient *APIClient
	lastFetch time.Time
	state     map[string]*db.QuotaState
	mu        sync.RWMutex
}

func NewTracker(database *db.DB, apiKey string) *Tracker {
	return &Tracker{
		db:        database,
		apiClient: NewAPIClient(apiKey),
		lastFetch: time.Time{},
		state:     make(map[string]*db.QuotaState),
	}
}

func (t *Tracker) ShouldRefresh() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.lastFetch.IsZero() {
		return true
	}
	since := time.Since(t.lastFetch)
	if since > time.Hour {
		return true
	}
	if since > 5*time.Minute {
		pending, _ := t.db.GetJobsIncompleteDesc()
		if len(pending) > 0 {
			return true
		}
	}
	return false
}

func (t *Tracker) CheckAndUpdate(ctx context.Context) error {
	if !t.ShouldRefresh() {
		return nil
	}
	resp, err := t.apiClient.FetchQuota(ctx)
	if err != nil {
		return err
	}
	return t.updateFromResponse(resp)
}

func (t *Tracker) updateFromResponse(resp *QuotaAPIResponse) error {
	t.mu.Lock()

	now := time.Now()
	for _, mr := range resp.ModelRemains {
		modelName := mr.ModelName
		if modelName == "MiniMax-Hailuo-2.3-Fast-6s-768p" {
			modelName = "MiniMax-Hailuo-2.3-Fast"
		}
		if modelName == "MiniMax-Hailuo-2.3-6s-768p" {
			modelName = "MiniMax-Hailuo-2.3"
		}
		if modelName == "speech-hd" {
			modelName = "speech-2.8-hd"
		}

		prev, exists := t.state[modelName]

		newState := &db.QuotaState{
			Model:         modelName,
			Period5hLimit: mr.TotalCount,
			Period5hUsed:  mr.TotalCount - mr.RemainingCount, // Actually usage_count in API
			Period5hReset: unixMillisToTime(mr.EndTime),
			PeriodWkLimit: mr.WeeklyTotal,
			PeriodWkUsed:  mr.WeeklyTotal - mr.WeeklyRemaining, // Actually weekly_usage_count in API
			PeriodWkReset: unixMillisToTime(mr.WeeklyEndTime),
			LastFetched:   now,
		}

		if exists && !prev.Period5hReset.IsZero() && !newState.Period5hReset.IsZero() {
			if !prev.Period5hReset.Equal(newState.Period5hReset) {
				log.Printf("quota reset detected for %s: 5h window reset from %v to %v", modelName, prev.Period5hReset, newState.Period5hReset)
				if err := t.db.PromoteWaitingJobsToPending(modelName); err != nil {
					log.Printf("promote waiting jobs for %s: %v", modelName, err)
				}
			}
		}

		t.state[modelName] = newState
	}

	t.lastFetch = now

	// Copy state to persist without holding lock
	stateCopy := make([]*db.QuotaState, 0, len(t.state))
	for _, s := range t.state {
		stateCopy = append(stateCopy, s)
	}

	t.mu.Unlock()

	for _, s := range stateCopy {
		if err := t.db.UpsertQuotaState(s); err != nil {
			return err
		}
	}

	return nil
}

func (t *Tracker) persistState() error {
	t.mu.RLock()
	defer t.mu.RUnlock()
	for _, s := range t.state {
		if err := t.db.UpsertQuotaState(s); err != nil {
			return err
		}
	}
	return nil
}

func (t *Tracker) CheckQuota(model string) (allowed bool, remaining int64) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	state, ok := t.state[model]
	if !ok {
		return true, 0
	}
	remaining = state.Period5hLimit - state.Period5hUsed
	return remaining > 0, remaining
}

func (t *Tracker) LoadState() error {
	states, err := t.db.GetAllQuotaState()
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range states {
		t.state[s.Model] = s
	}
	return nil
}

func unixMillisToTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}
