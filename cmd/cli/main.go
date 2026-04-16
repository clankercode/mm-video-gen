package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"os/exec"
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
  mm-video-gen list [pending|completed|failed|all]
  mm-video-gen wait {job_id}
  mm-video-gen cancel {job_id}
  mm-video-gen daemon start|stop|restart|status
  mm-video-gen logs

Environment:
  MINIMAX_API_KEY        MiniMax API key
  MM_VIDEO_GEN_SOCKET    Unix socket path (default: ~/.local/share/mm-video-gen/mm-video-gen.sock)
`)
}

func send(req map[string]interface{}) map[string]interface{} {
	socketPath := os.Getenv("MM_VIDEO_GEN_SOCKET")
	if socketPath == "" {
		socketPath = os.ExpandEnv("$HOME/.local/share/mm-video-gen/mm-video-gen.sock")
	}

	conn, err := net.DialTimeout("unix", socketPath, 5*time.Second)
	if err != nil {
		log.Fatalf("connect to daemon: %v", err)
	}
	defer conn.Close()

	data, _ := json.Marshal(req)
	conn.Write(append(data, '\n'))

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

	resp := send(map[string]interface{}{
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

	resp := send(map[string]interface{}{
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

	resp := send(map[string]interface{}{
		"cmd":    "list",
		"filter": filter,
	})

	if errMsg, ok := resp["msg"].(string); ok {
		log.Fatalf("daemon error: %s", errMsg)
	}

	jobs, _ := resp["jobs"].([]interface{})
	fmt.Printf("%d job(s)\n", len(jobs))
	for _, j := range jobs {
		jm := j.(map[string]interface{})
		jobID, _ := jm["job_id"].(string)
		status, _ := jm["status"].(string)
		model, _ := jm["model"].(string)
		symlink, _ := jm["symlink_path"].(string)
		fmt.Printf("  %s  %-12s  %-30s  %s\n", jobID[:16], status, model, symlink)
	}
}

func doWait(args []string, socketPath string) {
	if len(args) < 1 {
		log.Fatal("usage: mm-video-gen wait {job_id}")
	}

	resp := send(map[string]interface{}{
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

	resp := send(map[string]interface{}{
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
		unit := fmt.Sprintf("mm-video-gen@%s", url.QueryEscape(apiKey))
		c := exec.Command("systemctl", "--user", sub, unit)
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		c.Run()
		fmt.Printf("Daemon %s via systemd unit: %s\n", sub, unit)
	case "stop":
		c := exec.Command("systemctl", "--user", "stop", "mm-video-gen")
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		c.Run()
	case "status":
		c := exec.Command("systemctl", "--user", "status", "mm-video-gen")
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		c.Run()
	default:
		log.Fatalf("unknown daemon subcommand: %s", sub)
	}
}

func doLogs() {
	c := exec.Command("journalctl", "--user", "-u", "mm-video-gen", "-f", "--no-pager", "-n", "50")
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	c.Run()
}
