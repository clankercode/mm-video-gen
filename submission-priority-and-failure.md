# Submission Priority, Queueing, and Failure Handling

**Status:** Implemented in the daemon (`internal/quota`, `internal/worker`, `internal/db`): `waiting_for_quota` jobs, SQLite `submission_quota` + `worker_meta`, pre-submit cap, API quota/rate-limit deferral, and 01:05 local period rollover with promotion back to `pending`.

## The Problem
Currently, when the `mm-video-gend` daemon hits the daily API limit, jobs immediately enter a `failed` state. Since our workflow for the short film requires generating many clips spread over several days, we need the daemon to handle quota limits more gracefully. Instead of hard-failing, it should queue the jobs and automatically retry them when the daily quota resets.

## Quota Tracking (Hardcoded Limits)
For the current scope, we can simply hardcode the daily limits into the daemon's logic:
- `MiniMax-Hailuo-2.3` (Standard T2V/I2V): **Max 2 clips per day**
- `MiniMax-Hailuo-2.3-Fast` (Fast I2V): **Max 2 clips per day**

The daemon should maintain a simple counter in its state (e.g., in memory or a lightweight JSON/SQLite store) of successful submissions per model for the current calendar day.

## Reset Time & Daily Retry Logic
**CRITICAL NOTE:** The API usage resets at approximately **1:00 AM local time** (which is roughly 2 hours and 45 minutes from the time of this writing). 

Because of this predictable reset window, jobs that exceed the quota should NOT be permanently failed.

### Proposed Workflow:
1. **New Job State:** Introduce a `waiting_for_quota` (or `deferred`) state, distinct from `failed` or `pending`.
2. **Quota Check on Submission:** 
   - Before firing the API request, check the daily counter for the requested model.
   - If `count >= 2`, immediately place the job into the `waiting_for_quota` state.
3. **API Quota Error Handling:** 
   - If the API returns a rate-limit/quota-exceeded error, catch it. Do not mark the job as `failed`. Move it to `waiting_for_quota`.
4. **The 1:00 AM Reset:**
   - The daemon should have a background timer or cron-like check.
   - Shortly after 1:00 AM (e.g., at 1:05 AM to account for slight server clock drift), the daemon must reset the daily counters for both models to `0`.
   - All jobs in the `waiting_for_quota` state should be transitioned back to `pending`.
   - The submission loop will then naturally pick them up and start generating using the fresh daily quota.

## Priority and Ordering
- **Default Priority:** Simple FIFO (First In, First Out). The oldest `pending` job gets submitted first when quota is available.
- **Dependency Awareness:** (Optional) If we batch queue jobs that depend on outputs of other jobs (e.g., extracting a frame from S02 to use in S03), the queue should ideally wait for the dependency to finish. For now, since we queue manually after extracting, strict FIFO is sufficient.

## Error Differentiation
The daemon needs to distinguish between:
- **Quota Exceeded:** Transition to `waiting_for_quota` and wait for 1:00 AM.
- **Other Errors:** (e.g., prompt rejected by safety filter, invalid image format, network timeout). These should still immediately transition the job to `failed` so the user is alerted to fix the issue.