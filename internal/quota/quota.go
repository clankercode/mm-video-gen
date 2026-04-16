package quota

import (
	"strings"
	"time"

	"github.com/art-experiments/mm-video-gen/internal/api"
)

// MaxClipsPerModelPerPeriod is the local hard cap per spec for tracked Hailuo 2.3 models.
const MaxClipsPerModelPerPeriod = 2

// PeriodAnchor returns the start of the current quota window in loc: each window
// begins at 01:05 local (per submission-priority-and-failure.md).
func PeriodAnchor(t time.Time) time.Time {
	loc := t.Location()
	y, m, d := t.Date()
	todayStart := time.Date(y, m, d, 1, 5, 0, 0, loc)
	if t.Before(todayStart) {
		return todayStart.Add(-24 * time.Hour)
	}
	return todayStart
}

// PeriodKey is a stable id for the quota window containing t, using t's location
// for the 01:05 boundary (call with time.Now() for the host's local zone).
func PeriodKey(t time.Time) string {
	return PeriodAnchor(t).Format("2006-01-02")
}

// ModelHasDailyCap reports whether the local submission counter applies.
func ModelHasDailyCap(model string) bool {
	return model == string(api.ModelHailuo23) || model == string(api.ModelHailuo23Fast)
}

// IsAPISubmissionQuotaExhausted classifies MiniMax base_resp values that should
// defer the job (waiting_for_quota), not hard-fail.
func IsAPISubmissionQuotaExhausted(statusCode int, statusMsg string) bool {
	switch statusCode {
	case 1002: // documented rate limit (query doc; treat create the same)
		return true
	case 1008: // insufficient balance / quota (seen in the wild)
		return true
	}
	low := strings.ToLower(statusMsg)
	if strings.Contains(low, "quota") {
		return true
	}
	if strings.Contains(low, "rate limit") {
		return true
	}
	if strings.Contains(low, "insufficient balance") {
		return true
	}
	return false
}

// NetworkErrSuggestsQuota is for transport-layer errors where the body was not parsed.
func NetworkErrSuggestsQuota(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "1008") ||
		strings.Contains(s, "insufficient balance") ||
		strings.Contains(s, "quota")
}
