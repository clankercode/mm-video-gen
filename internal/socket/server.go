package socket

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
)

type Handler func(req map[string]interface{}) map[string]interface{}

// maxSocketLineBytes allows large JSON lines (Base64 WebP in enqueue). Keep below practical socket buffer limits.
const maxSocketLineBytes = 32 << 20

type Server struct {
	ln      net.Listener
	handler Handler
	done    chan struct{}
}

func New(socketPath string, handler Handler) (*Server, error) {
	dir := filepath.Dir(socketPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("mkdir socket dir: %w", err)
	}
	os.Remove(socketPath)

	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("listen unix: %w", err)
	}
	if err := os.Chmod(socketPath, 0600); err != nil {
		return nil, fmt.Errorf("chmod socket: %w", err)
	}

	return &Server{
		ln:      ln,
		handler: handler,
		done:    make(chan struct{}),
	}, nil
}

func (s *Server) Serve() error {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			select {
			case <-s.done:
				return nil
			default:
				return fmt.Errorf("accept: %w", err)
			}
		}
		go s.handleConn(conn)
	}
}

func (s *Server) handleConn(conn net.Conn) {
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 64*1024), maxSocketLineBytes)
	for scanner.Scan() {
		line := scanner.Bytes()
		var req map[string]interface{}
		if err := json.Unmarshal(line, &req); err != nil {
			resp := map[string]interface{}{"cmd": "error", "msg": fmt.Sprintf("bad json: %v", err)}
			s.writeResp(conn, resp)
			continue
		}
		resp := s.handler(req)
		s.writeResp(conn, resp)
	}
}

func (s *Server) writeResp(conn net.Conn, resp map[string]interface{}) {
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	_, _ = conn.Write(append(data, '\n'))
}

func (s *Server) Close() error {
	close(s.done)
	return s.ln.Close()
}
