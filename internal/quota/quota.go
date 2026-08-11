package quota

import (
	"os"
	"strings"
	"sync"
	"time"

	"github.com/art-experiments/mm-video-gen/internal/api"
)

// MaxClipsPerModelPerPeriod is the local hard cap per spec for tracked Hailuo 2.3 models.
const MaxClipsPerModelPerPeriod = 3

// EnvQuotaTZ is the environment variable naming the IANA timezone used for quota
// window boundaries (MiniMax daily reset tracks a single global window, not each
// machine's local midnight). Default: Australia/Sydney.
const EnvQuotaTZ = "MM_VIDEO_GEN_QUOTA_TZ"

var (
	quotaLocOnce sync.Once
	quotaLoc     *time.Location
	quotaLocName string
)

// QuotaClockLocation returns the timezone used for 01:15 quota window boundaries.
// It is loaded once from MM_VIDEO_GEN_QUOTA_TZ (default Australia/Sydney).
func QuotaClockLocation() *time.Location {
	quotaLocOnce.Do(func() {
		name := strings.TrimSpace(os.Getenv(EnvQuotaTZ))
		if name == "" {
			name = "Australia/Sydney"
		}
		loc, err := time.LoadLocation(name)
		if err != nil {
			loc, _ = time.LoadLocation("Australia/Sydney")
			quotaLocName = "Australia/Sydney"
			if loc == nil {
				loc = time.UTC
				quotaLocName = "UTC"
			}
		} else {
			quotaLocName = name
		}
		quotaLoc = loc
	})
	return quotaLoc
}

// QuotaClockZoneName returns the effective IANA zone name after env resolution.
func QuotaClockZoneName() string {
	_ = QuotaClockLocation()
	return quotaLocName
}

// periodAnchorInLocation returns the start of the quota window containing now,
// when interpreting wall time in loc. Each window begins at 01:15 on the clock in loc.
func periodAnchorInLocation(now time.Time, loc *time.Location) time.Time {
	z := now.In(loc)
	y, m, d := z.Date()
	todayStart := time.Date(y, m, d, 1, 15, 0, 0, loc)
	if z.Before(todayStart) {
		return todayStart.Add(-24 * time.Hour)
	}
	return todayStart
}

// PeriodKey returns a stable YYYY-MM-DD id for the quota window containing now,
// using the global quota clock (Sydney by default), not the host's local zone.
func PeriodKey(now time.Time) string {
	loc := QuotaClockLocation()
	return periodAnchorInLocation(now, loc).In(loc).Format("2006-01-02")
}

// PeriodKeyInLocation is like PeriodKey but uses an explicit zone (tests).
func PeriodKeyInLocation(now time.Time, loc *time.Location) string {
	return periodAnchorInLocation(now, loc).In(loc).Format("2006-01-02")
}

// ModelHasDailyCap reports whether the model has a submission quota that should be tracked.
func ModelHasDailyCap(model string) bool {
	switch model {
	case string(api.ModelH3),
		string(api.ModelHailuo23), string(api.ModelHailuo23Fast),
		"music-2.5", "music-2.6", "music-cover",
		"image-01",
		"speech-2.8-hd", "speech-2.8-turbo",
		"speech-2.6-hd", "speech-2.6-turbo",
		"speech-02-hd", "speech-02-turbo",
		"speech-01-hd", "speech-01-turbo":
		return true
	default:
		return false
	}
}

// IsAPISubmissionQuotaExhausted classifies MiniMax base_resp values that should
// defer the job (waiting_for_quota), not hard-fail.
func IsAPISubmissionQuotaExhausted(statusCode int, statusMsg string) bool {
	switch statusCode {
	case 1002: // documented rate limit (query doc; treat create the same)
		return true
	case 1008, 2056: // insufficient balance / quota (seen in the wild)
		return true
	}
	low := strings.ToLower(statusMsg)
	if strings.Contains(low, "quota") {
		return true
	}
	if strings.Contains(low, "rate limit") {
		return true
	}
	if strings.Contains(low, "insufficient balance") || strings.Contains(low, "usage limit exceeded") {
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
