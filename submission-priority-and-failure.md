# Submission Priority, Queueing, and Failure Handling

**Status:** Implemented in the daemon (`internal/quota`, `internal/worker`, `internal/db`): `waiting_for_quota` jobs, SQLite `submission_quota` + `worker_meta`, pre-submit cap, API quota/rate-limit deferral, and **01:05 in a single global IANA zone** (default `Australia/Sydney`, override `MM_VIDEO_GEN_QUOTA_TZ`) for period rollover and promotion back to `pending`. **`mm-video-gen defer-failed {job_id}`** moves a **failed** job to `waiting_for_quota` (clears provider ids) so it follows the same retry path.

## The Problem
Currently, when the `mm-video-gend` daemon hits the daily API limit, jobs immediately enter a `failed` state. Since our workflow for the short film requires generating many clips spread over several days, we need the daemon to handle quota limits more gracefully. Instead of hard-failing, it should queue the jobs and automatically retry them when the daily quota resets.

## Quota Tracking (Hardcoded Limits)
For the current scope, we can simply hardcode the daily limits into the daemon's logic:
- `MiniMax-Hailuo-2.3` (Standard T2V/I2V): **Max 2 clips per day**
- `MiniMax-Hailuo-2.3-Fast` (Fast I2V): **Max 2 clips per day**

The daemon should maintain a simple counter in its state (e.g., in memory or a lightweight JSON/SQLite store) of successful submissions per model for the current calendar day.

## Reset Time & Daily Retry Logic
**CRITICAL NOTE:** Provider usage resets on a **single global schedule** (aligned with **~1:00 AM in the provider’s region**, e.g. Sydney for MiniMax in this workflow), **not** at 1:00 AM in every end-user’s local timezone. The daemon therefore keys quota windows to **one IANA zone** (default **`Australia/Sydney`**; set **`MM_VIDEO_GEN_QUOTA_TZ`** if that ever needs to change).

Because of this predictable reset window, jobs that exceed the quota should NOT be permanently failed.

### Proposed Workflow:
1. **New Job State:** Introduce a `waiting_for_quota` (or `deferred`) state, distinct from `failed` or `pending`.
2. **Quota Check on Submission:** 
   - Before firing the API request, check the daily counter for the requested model.
   - If `count >= 2`, immediately place the job into the `waiting_for_quota` state.
3. **API Quota Error Handling:** 
   - If the API returns a rate-limit/quota-exceeded error, catch it. Do not mark the job as `failed`. Move it to `waiting_for_quota`.
4. **The ~1:00 AM reset (global clock):**
   - The daemon runs a check on its main loop (e.g. every few seconds).
   - Shortly after **01:05 on the quota clock** (see `MM_VIDEO_GEN_QUOTA_TZ`, default Sydney), when the period id rolls over, the daemon resets the in-app daily counters for tracked models and transitions all **`waiting_for_quota`** jobs back to **`pending`**.
   - The submission loop then picks them up in FIFO order.

## Priority and Ordering
- **Default Priority:** Simple FIFO (First In, First Out). The oldest `pending` job gets submitted first when quota is available.
- **Dependency Awareness:** (Optional) If we batch queue jobs that depend on outputs of other jobs (e.g., extracting a frame from S02 to use in S03), the queue should ideally wait for the dependency to finish. For now, since we queue manually after extracting, strict FIFO is sufficient.

## Error Differentiation
The daemon needs to distinguish between:
- **Quota Exceeded:** Transition to `waiting_for_quota` and wait for 1:00 AM.
- **Other Errors:** (e.g., prompt rejected by safety filter, invalid image format, network timeout). These should still immediately transition the job to `failed` so the user is alerted to fix the issue.