package ipc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestServerAndCall(t *testing.T) {
	sock := filepath.Join(os.TempDir(), fmt.Sprintf("agy-mods-ipc-%d.sock", os.Getpid()))
	srv, err := StartServer(sock, func(_ context.Context, raw json.RawMessage) (any, error) {
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		return map[string]any{"ok": true, "echo": m["ping"]}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var reply map[string]any
	if err := Call(ctx, sock, map[string]any{"ping": "pong"}, &reply); err != nil {
		t.Fatal(err)
	}
	if reply["ok"] != true || reply["echo"] != "pong" {
		t.Fatalf("unexpected reply: %v", reply)
	}
}
