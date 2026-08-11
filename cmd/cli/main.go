package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/art-experiments/mm-video-gen/internal/images"
)

// maxSocketResponseBytes matches the daemon line scanner cap (see internal/socket).
const maxSocketResponseBytes = 32 << 20

var version = "dev"

func main() {
	log.SetFlags(0)
	log.SetOutput(os.Stderr)

	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	socketPath := os.Getenv("MM_VIDEO_GEN_SOCKET")
	if socketPath == "" {
		socketPath = os.ExpandEnv("$HOME/.local/share/mm-video-gen/mm-video-gen.sock")
	}

	cmd := os.Args[1]

	switch cmd {
	case "queue", "queue-video":
                doQueue(os.Args[2:], socketPath, "video")
        case "queue-image":
                doQueue(os.Args[2:], socketPath, "image")
        case "queue-music":
                doQueue(os.Args[2:], socketPath, "music")
        case "queue-tts":
                doQueue(os.Args[2:], socketPath, "tts")
	case "status":
		doStatus(os.Args[2:], socketPath)
	case "list":
		doList(os.Args[2:], socketPath)
	case "wait":
		doWait(os.Args[2:], socketPath)
	case "cancel":
		doCancel(os.Args[2:], socketPath)
	case "defer-failed":
			doDeferFailed(os.Args[2:], socketPath)
		case "dashboard", "dash":
			doDashboard(socketPath)
	case "daemon":
		doDaemon(os.Args[2:])
	case "logs":
		doLogs()
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", cmd)
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `mm-video-gen — MiniMax video generation queue manager

Usage:
  mm-video-gen queue-video [options] "prompt" ./output.mp4
  mm-video-gen queue-image "prompt" ./output.png
  mm-video-gen queue-music "prompt" ./output.mp3
  mm-video-gen queue-tts [--voice VOICE] "text" ./output.mp3
  mm-video-gen dashboard|dash         (show current queue and quota status)
  mm-video-gen status {job_id}
  mm-video-gen list [pending|completed|failed|all]  (pending = not finished, includes waiting_for_quota)
  mm-video-gen wait {job_id}
  mm-video-gen cancel {job_id}
  mm-video-gen defer-failed {job_id}   (failed → waiting_for_quota; clears provider ids for retry)
  mm-video-gen daemon start|stop|restart|status
  mm-video-gen logs

Video options:
  --model MODEL          Default: MiniMax-H3 (also: MiniMax-Hailuo-2.3-Fast, MiniMax-Hailuo-2.3, ...)
  --image path_or_URL    First-frame image (I2V)
  --last-image path_or_URL  Last-frame image (H3 first+last frame)
  --duration SECONDS     H3: 4-15 (default 5). Hailuo-2.3-Fast: 6. Hailuo-2.3: 6|10
  --resolution RES       H3: 768P|2K (default 768P). Hailuo: 768P
  --ratio RATIO          H3 t2v required: 16:9|9:16|1:1|4:3|3:4|21:9 (default 16:9). I2V uses adaptive.

Environment:
  MINIMAX_API_KEY        MiniMax API key (also written to ~/.config/mm-video-gen/environment for systemd)
  MM_VIDEO_GEN_SOCKET    Unix socket path (default: ~/.local/share/mm-video-gen/mm-video-gen.sock)
  MM_VIDEO_GEN_QUOTA_TZ  IANA timezone for daily quota windows (default: Australia/Sydney; same instant globally)
`)
}

func send(socketPath string, req map[string]interface{}) map[string]interface{} {
	conn, err := net.DialTimeout("unix", socketPath, 5*time.Second)
	if err != nil {
		log.Fatalf("connect to daemon: %v", err)
	}
	defer conn.Close()

	data, err := json.Marshal(req)
	if err != nil {
		log.Fatalf("marshal request: %v", err)
	}
	if _, err := conn.Write(append(data, '\n')); err != nil {
		log.Fatalf("write request: %v", err)
	}

	line, err := readLineCapped(conn, maxSocketResponseBytes)
	if err != nil {
		log.Fatalf("read response: %v", err)
	}

	var out map[string]interface{}
	if err := json.Unmarshal(line, &out); err != nil {
		log.Fatalf("parse response: %v", err)
	}
	return out
}

// readLineCapped reads until '\n' without retaining more than max bytes (excluding the newline).
func readLineCapped(r io.Reader, max int) ([]byte, error) {
	br := bufio.NewReaderSize(r, 64*1024)
	var out []byte
	for {
		b, err := br.ReadByte()
		if err != nil {
			return nil, err
		}
		if b == '\n' {
			break
		}
		if len(out) >= max {
			return nil, fmt.Errorf("response line exceeds %d bytes before newline", max)
		}
		out = append(out, b)
	}
	return out, nil
}

func shortJobID(id string, maxLen int) string {
	if len(id) <= maxLen {
		return id
	}
	return id[:maxLen]
}

func writeDaemonEnvFile(apiKey string) error {
	dir := filepath.Join(os.Getenv("HOME"), ".config", "mm-video-gen")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	path := filepath.Join(dir, "environment")
	line := "MINIMAX_API_KEY=" + quoteForSystemdEnv(apiKey) + "\n"
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(line), 0600); err != nil {
		return fmt.Errorf("write temp env: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename env file: %w", err)
	}
	return nil
}

func quoteForSystemdEnv(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '"' || c == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	b.WriteByte('"')
	return b.String()
}

func parseQueueArgs(args []string) (prompt, symlinkPath, imageRef, lastImageRef, model, voice, resolution, ratio string, duration int, err error) {
	var pos []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--voice":
			if i+1 >= len(args) {
				return "", "", "", "", "", "", "", "", 0, fmt.Errorf("--voice needs a value")
			}
			voice = args[i+1]
			i++
		case "--model":
			if i+1 >= len(args) {
				return "", "", "", "", "", "", "", "", 0, fmt.Errorf("--model needs a value")
			}
			model = args[i+1]
			i++
		case "--image":
			if i+1 >= len(args) {
				return "", "", "", "", "", "", "", "", 0, fmt.Errorf("--image needs a path or URL")
			}
			imageRef = args[i+1]
			i++
		case "--last-image":
			if i+1 >= len(args) {
				return "", "", "", "", "", "", "", "", 0, fmt.Errorf("--last-image needs a path or URL")
			}
			lastImageRef = args[i+1]
			i++
		case "--duration":
			if i+1 >= len(args) {
				return "", "", "", "", "", "", "", "", 0, fmt.Errorf("--duration needs a value")
			}
			var n int
			if _, scanErr := fmt.Sscanf(args[i+1], "%d", &n); scanErr != nil || n <= 0 {
				return "", "", "", "", "", "", "", "", 0, fmt.Errorf("--duration must be a positive integer")
			}
			duration = n
			i++
		case "--resolution":
			if i+1 >= len(args) {
				return "", "", "", "", "", "", "", "", 0, fmt.Errorf("--resolution needs a value")
			}
			resolution = args[i+1]
			i++
		case "--ratio":
			if i+1 >= len(args) {
				return "", "", "", "", "", "", "", "", 0, fmt.Errorf("--ratio needs a value")
			}
			ratio = args[i+1]
			i++
		default:
			pos = append(pos, args[i])
		}
	}
	if len(pos) < 2 {
		return "", "", "", "", "", "", "", "", 0, fmt.Errorf(`usage: mm-video-gen queue-video [options] "prompt" ./output.mp4`)
	}
	return pos[0], pos[1], imageRef, lastImageRef, model, voice, resolution, ratio, duration, nil
}

func loadImageWebP(ref string) ([]byte, error) {
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		client := &http.Client{Timeout: 3 * time.Minute}
		resp, err := client.Get(ref)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("GET image: HTTP %d", resp.StatusCode)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, int64(images.MaxMiniMaxImageBytes)+1))
		if err != nil {
			return nil, err
		}
		if len(raw) > images.MaxMiniMaxImageBytes {
			return nil, fmt.Errorf("image download exceeds %d bytes", images.MaxMiniMaxImageBytes)
		}
		return images.NormalizeToWebP(bytes.NewReader(raw))
	}
	f, err := os.Open(ref)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return images.NormalizeToWebP(f)
}

func doQueue(args []string, socketPath string, defaultJobType string) {
	prompt, symlinkPath, imageRef, lastImageRef, model, voice, resolution, ratio, duration, err := parseQueueArgs(args)
	if err != nil {
		log.Fatal(err)
	}

	if model == "" && defaultJobType == "video" {
		model = "MiniMax-H3"
	}

	if !filepath.IsAbs(symlinkPath) {
		absPath, err := filepath.Abs(symlinkPath)
		if err != nil {
			log.Fatalf("resolve absolute path: %v", err)
		}
		symlinkPath = absPath
	}
	symlinkPath = filepath.Clean(symlinkPath)

	req := map[string]interface{}{
		"cmd":          "enqueue",
		"prompt":       prompt,
		"symlink_path": symlinkPath,
		"job_type":     defaultJobType,
		"model":        model,
		"voice_id":     voice,
	}
	if resolution != "" {
		req["resolution"] = resolution
	}
	if ratio != "" {
		req["ratio"] = ratio
	}
	if duration > 0 {
		req["duration"] = duration
	}

	if imageRef != "" {
		webpBytes, err := loadImageWebP(imageRef)
		if err != nil {
			log.Fatalf("image: %v", err)
		}
		req["first_frame_image_webp_b64"] = base64.StdEncoding.EncodeToString(webpBytes)
	}
	if lastImageRef != "" {
		webpBytes, err := loadImageWebP(lastImageRef)
		if err != nil {
			log.Fatalf("last-image: %v", err)
		}
		req["last_frame_image_webp_b64"] = base64.StdEncoding.EncodeToString(webpBytes)
	}

	resp := send(socketPath, req)

	if errMsg, ok := resp["msg"].(string); ok {
		log.Fatalf("daemon error: %s", errMsg)
	}

	fmt.Printf("%s\n", resp["job_id"])
}

func doStatus(args []string, socketPath string) {
	if len(args) < 1 {
		doDashboard(socketPath)
		return
	}

	resp := send(socketPath, map[string]interface{}{
		"cmd":    "status",
		"job_id": args[0],
	})

	if errMsg, ok := resp["msg"].(string); ok {
		log.Fatalf("daemon error: %s", errMsg)
	}

	status, _ := resp["status"].(string)
	jobID, _ := resp["job_id"].(string)
	model, _ := resp["model"].(string)
	symlink, _ := resp["symlink_path"].(string)
	errMsg, _ := resp["error_msg"].(string)

	fmt.Printf("Job:       %s\n", jobID)
	fmt.Printf("Status:    %s\n", status)
	fmt.Printf("Model:     %s\n", model)
	fmt.Printf("Symlink:   %s\n", symlink)
	if errMsg != "" {
		fmt.Printf("Error:     %s\n", errMsg)
	}
}

func doList(args []string, socketPath string) {
	filter := ""
	if len(args) > 0 {
		filter = args[0]
	}

	resp := send(socketPath, map[string]interface{}{
		"cmd":    "list",
		"filter": filter,
	})

	if errMsg, ok := resp["msg"].(string); ok {
		log.Fatalf("daemon error: %s", errMsg)
	}

	jobs, ok := resp["jobs"].([]interface{})
	if !ok {
		jobs = nil
	}
	fmt.Printf("%d job(s)\n", len(jobs))
	for _, j := range jobs {
		jm, ok := j.(map[string]interface{})
		if !ok {
			log.Printf("list: skip non-object job entry")
			continue
		}
		jobID, _ := jm["job_id"].(string)
		status, _ := jm["status"].(string)
		model, _ := jm["model"].(string)
		symlink, _ := jm["symlink_path"].(string)
		fmt.Printf("  %s  %-12s  %-30s  %s\n", shortJobID(jobID, 16), status, model, symlink)
	}
}

func doWait(args []string, socketPath string) {
	if len(args) < 1 {
		log.Fatal("usage: mm-video-gen wait {job_id}")
	}

	resp := send(socketPath, map[string]interface{}{
		"cmd":    "wait",
		"job_id": args[0],
	})

	if errMsg, ok := resp["msg"].(string); ok {
		log.Fatalf("error: %s", errMsg)
	}

	status, _ := resp["status"].(string)
	symlink, _ := resp["symlink_path"].(string)
	fmt.Printf("Job %s: %s (symlink: %s)\n", args[0], status, symlink)
}

func doDeferFailed(args []string, socketPath string) {
	if len(args) < 1 {
		log.Fatal("usage: mm-video-gen defer-failed {job_id}")
	}
	resp := send(socketPath, map[string]interface{}{
		"cmd":    "defer_failed",
		"job_id": args[0],
	})
	if errMsg, ok := resp["msg"].(string); ok {
		log.Fatalf("error: %s", errMsg)
	}
	st, _ := resp["status"].(string)
	fmt.Printf("deferred %s to %s\n", args[0], st)
}

func doCancel(args []string, socketPath string) {
	if len(args) < 1 {
		log.Fatal("usage: mm-video-gen cancel {job_id}")
	}

	resp := send(socketPath, map[string]interface{}{
		"cmd":    "cancel",
		"job_id": args[0],
	})

	if errMsg, ok := resp["msg"].(string); ok {
		log.Fatalf("error: %s", errMsg)
	}

	fmt.Printf("Cancelled: %s\n", args[0])
}

func doDaemon(args []string) {
	if len(args) < 1 {
		log.Fatal("usage: mm-video-gen daemon start|stop|restart|status")
	}
	sub := args[0]

	switch sub {
	case "start":
		apiKey := os.Getenv("MINIMAX_API_KEY")
		if apiKey == "" {
			log.Fatal("MINIMAX_API_KEY is required")
		}
		if err := writeDaemonEnvFile(apiKey); err != nil {
			log.Fatalf("write systemd env file: %v", err)
		}
		c := exec.Command("systemctl", "--user", "daemon-reload")
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		_ = c.Run()
		c = exec.Command("systemctl", "--user", "start", "mm-video-gen.service")
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		if err := c.Run(); err != nil {
			log.Fatalf("systemctl start mm-video-gen: %v", err)
		}
		fmt.Printf("Daemon started (user unit mm-video-gen.service; env in ~/.config/mm-video-gen/environment)\n")
	case "restart":
		c := exec.Command("systemctl", "--user", "daemon-reload")
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		_ = c.Run()
		c = exec.Command("systemctl", "--user", "restart", "mm-video-gen.service")
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		if err := c.Run(); err != nil {
			log.Fatalf("systemctl restart mm-video-gen: %v", err)
		}
		fmt.Printf("Daemon restarted\n")
	case "stop":
		c := exec.Command("systemctl", "--user", "stop", "mm-video-gen.service")
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		if err := c.Run(); err != nil {
			log.Fatalf("systemctl stop mm-video-gen: %v", err)
		}
		fmt.Printf("Daemon stopped\n")
	case "status":
		c := exec.Command("systemctl", "--user", "status", "mm-video-gen.service")
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		if err := c.Run(); err != nil {
			log.Fatalf("systemctl status mm-video-gen: %v", err)
		}
	default:
		log.Fatalf("unknown daemon subcommand: %s", sub)
	}
}

func doLogs() {
	c := exec.Command("journalctl", "--user", "-u", "mm-video-gen", "-f", "--no-pager", "-n", "50")
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	_ = c.Run()
}

func doDashboard(socketPath string) {
	resp := send(socketPath, map[string]interface{}{
		"cmd": "dashboard",
	})
	if errMsg, ok := resp["msg"].(string); ok {
		log.Fatalf("daemon error: %s", errMsg)
	}

	stats, _ := resp["stats"].(map[string]interface{})
	pending := int(stats["pending"].(float64))
	waiting := int(stats["waiting"].(float64))

	quotaMap, _ := resp["quota"].(map[string]interface{})
	period, _ := quotaMap["period"].(string)
	usage, _ := quotaMap["usage"].(map[string]interface{})
	maxQuota := int(quotaMap["max"].(float64))
	timeToReset, _ := quotaMap["time_to_reset"].(string)
	timezone, _ := quotaMap["timezone"].(string)

	fmt.Printf("=== MiniMax Video Generation Dashboard ===\n")
	fmt.Printf("Queue:\n")
	fmt.Printf("  Pending (ready to submit): %d\n", pending)
	fmt.Printf("  Waiting for Quota        : %d\n", waiting)
	fmt.Printf("\nQuota (Period: %s, Timezone: %s):\n", period, timezone)
	for model, countIf := range usage {
		count := int(countIf.(float64))
		fmt.Printf("  %s: %d/%d used\n", model, count, maxQuota)
	}
	fmt.Printf("Time until next quota reset: %s\n", timeToReset)
}
