package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"time"
)

type Server struct {
	sockPath string
	ln       net.Listener
}

type Handler func(ctx context.Context, req json.RawMessage) (any, error)

func StartServer(sockPath string, handler Handler) (*Server, error) {
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(sockPath, 0o600)

	s := &Server{sockPath: sockPath, ln: ln}
	go s.acceptLoop(handler)
	return s, nil
}

func (s *Server) acceptLoop(handler Handler) {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn, handler)
	}
}

func (s *Server) handleConn(conn net.Conn, handler Handler) {
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		res, err := handler(ctx, json.RawMessage(append([]byte(nil), line...)))
		cancel()
		var out []byte
		if err != nil {
			out, _ = json.Marshal(map[string]any{"ok": false, "error": err.Error()})
		} else {
			out, _ = json.Marshal(res)
		}
		out = append(out, '\n')
		if _, werr := conn.Write(out); werr != nil {
			return
		}
	}
}

func (s *Server) Close() error {
	err := s.ln.Close()
	_ = os.Remove(s.sockPath)
	return err
}

func Call(ctx context.Context, sockPath string, payload any, out any) error {
	if sockPath == "" {
		return errors.New("empty IPC socket path")
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return err
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(40 * time.Second))
	}

	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if _, err := conn.Write(b); err != nil {
		return err
	}

	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	if !sc.Scan() {
		if err := sc.Err(); err != nil {
			return err
		}
		return errors.New("IPC closed without reply")
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(sc.Bytes(), out)
}
