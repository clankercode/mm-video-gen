# Bug: Symlink Path Resolution Failure in Daemon

## Description
When the `mm-video-gen` CLI is called with a relative path (e.g., `clips/s01.mp4`), it may send that relative path to the daemon. The daemon then attempts to resolve this path relative to *its own* working directory, which often differs from the user's current working directory (PWD). This results in symlinks being created in incorrect locations or failing entirely due to missing parent directories.

## Observed Behavior
1. Jobs marked as `completed` in the database show correct source paths in `~/.local/share/mm-video-gen/videos/`.
2. The target `symlink_path` in the database is often relative (e.g., `./clips/s00_mira_portrait.mp4`).
3. The expected file does not appear in the user's project directory.
4. Daemon logs show successful completion but the link is lost or misresolved.

## Proposed Fix
The CLI should resolve the output path to an absolute path before sending the `enqueue` command to the daemon. This ensures the daemon always has an unambiguous target location regardless of its own CWD.

## Workaround
Use the `sync_clips.sh` script which manually maps job IDs to their intended absolute paths by querying the database.
