package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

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
	case "queue":
		doQueue(os.Args[2:], socketPath)
	case "status":
		doStatus(os.Args[2:], socketPath)
	case "list":
		doList(os.Args[2:], socketPath)
	case "wait":
		doWait(os.Args[2:], socketPath)
	case "cancel":
		doCancel(os.Args[2:], socketPath)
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
  mm-video-gen queue "prompt text" ./output/vid.mp4 [--model MiniMax-Hailuo-2.3]
  mm-video-gen status {job_id}
  mm-video-gen list [pending|completed|failed|all]  (pending = not finished yet)
  mm-video-gen wait {job_id}
  mm-video-gen cancel {job_id}
  mm-video-gen daemon start|stop|restart|status
  mm-video-gen logs

Environment:
  MINIMAX_API_KEY        MiniMax API key (also written to ~/.config/mm-video-gen/environment for systemd)
  MM_VIDEO_GEN_SOCKET    Unix socket path (default: ~/.local/share/mm-video-gen/mm-video-gen.sock)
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

	resp := make([]byte, 65536)
	n, err := conn.Read(resp)
	if err != nil {
		log.Fatalf("read response: %v", err)
	}

	var out map[string]interface{}
	if err := json.Unmarshal(resp[:n], &out); err != nil {
		log.Fatalf("parse response: %v", err)
	}
	return out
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

func doQueue(args []string, socketPath string) {
	if len(args) < 2 {
		log.Fatal("usage: mm-video-gen queue \"prompt\" ./output.mp4 [--model MODEL]")
	}

	prompt := args[0]
	symlinkPath := args[1]
	model := ""

	for i := 2; i < len(args); i++ {
		if args[i] == "--model" && i+1 < len(args) {
			model = args[i+1]
			i++
		}
	}

	if model == "" {
		model = "MiniMax-Hailuo-2.3-Fast"
	}

	resp := send(socketPath, map[string]interface{}{
		"cmd":          "enqueue",
		"prompt":       prompt,
		"symlink_path": symlinkPath,
		"model":        model,
	})

	if errMsg, ok := resp["msg"].(string); ok {
		log.Fatalf("daemon error: %s", errMsg)
	}

	fmt.Printf("%s\n", resp["job_id"])
}

func doStatus(args []string, socketPath string) {
	if len(args) < 1 {
		log.Fatal("usage: mm-video-gen status {job_id}")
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
	case "start", "restart":
		apiKey := os.Getenv("MINIMAX_API_KEY")
		if apiKey == "" {
			log.Fatal("MINIMAX_API_KEY is required")
		}
		if err := writeDaemonEnvFile(apiKey); err != nil {
			log.Fatalf("write systemd env file: %v", err)
		}
		c := exec.Command("systemctl", "--user", sub, "mm-video-gen")
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		if err := c.Run(); err != nil {
			log.Fatalf("systemctl: %v", err)
		}
		fmt.Printf("Daemon %s (user unit mm-video-gen; env in ~/.config/mm-video-gen/environment)\n", sub)
	case "stop":
		c := exec.Command("systemctl", "--user", "stop", "mm-video-gen")
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		_ = c.Run()
	case "status":
		c := exec.Command("systemctl", "--user", "status", "mm-video-gen")
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		_ = c.Run()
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
