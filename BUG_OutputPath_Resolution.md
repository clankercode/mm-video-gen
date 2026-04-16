# BUG: Output Path Resolution and File Delivery Failure

**Status:** Fixed. The CLI now resolves the output path with `filepath.Abs` before enqueue; the worker no longer prefixes `$HOME` to relative paths (see `cmd/cli/main.go`, `internal/worker/worker.go`).

## Issue Description
When a user queues a video generation job using a relative output path (e.g., `./clips/s02_compote.mp4`), the downloaded video is successfully saved to the daemon's internal storage (`~/.local/share/mm-video-gen/videos/job-XYZ.mp4`), but it is never copied or symlinked to the requested output path.

## Steps to Reproduce
1. Start the daemon in the background.
2. From a project directory, run: `mm-video-gen queue "A prompt" ./clips/my_video.mp4`
3. Wait for the job to complete.
4. Check `./clips/my_video.mp4` - the file does not exist.
5. Check `~/.local/share/mm-video-gen/videos/` - the downloaded file is there.

## Root Cause Analysis
There are likely two related issues here:
1. **Relative Path Context:** The CLI sends the raw string `./clips/my_video.mp4` to the daemon. The daemon (running as a systemd service or background process) has a different current working directory (CWD) than the CLI. Therefore, `./clips/my_video.mp4` resolves to somewhere relative to the daemon's CWD, not the user's project directory.
2. **Missing Symlink/Copy Logic:** Even if the path was correct, the daemon may be failing to execute the final step of copying or symlinking the downloaded file from its internal storage to the requested `OutputPath`.

## Proposed Fix
1. **CLI Modification (`cmd/cli/main.go`):** 
   Update the CLI to convert the user-provided output path to an absolute path using `filepath.Abs()` *before* sending the payload to the daemon over the Unix socket.
   ```go
   absPath, err := filepath.Abs(outputPath)
   if err != nil { ... }
   req.OutputPath = absPath
   ```

2. **Daemon Modification (`internal/worker/worker.go`):**
   Ensure that after the video is successfully downloaded to `~/.local/share/mm-video-gen/videos/job-XYZ.mp4`, the daemon attempts to copy or symlink it to the absolute `OutputPath` specified in the job payload.
   ```go
   // After download succeeds:
   err = os.MkdirAll(filepath.Dir(job.OutputPath), 0755)
   // Optional: try os.Symlink first, fallback to io.Copy
   err = copyFile(downloadedFile, job.OutputPath)
   ```