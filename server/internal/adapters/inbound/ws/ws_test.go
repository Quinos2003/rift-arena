package ws

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestWebSocketRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv := NewServer(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	hs := httptest.NewServer(srv)
	defer hs.Close()

	cli, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(hs.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.CloseNow()

	sc, err := srv.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.Write(ctx, websocket.MessageBinary, []byte{7, 8}); err != nil {
		t.Fatal(err)
	}
	if got := <-sc.Recv(); len(got) != 2 || got[0] != 7 {
		t.Fatalf("server got %v", got)
	}
	_ = sc.Send([]byte{9})
	_, b, err := cli.Read(ctx)
	if err != nil || b[0] != 9 {
		t.Fatalf("client got %v %v", b, err)
	}
	cli.Close(websocket.StatusNormalClosure, "")
	select {
	case _, ok := <-sc.Recv():
		if ok {
			t.Fatal("expected closed recv")
		}
	case <-ctx.Done():
		t.Fatal("recv did not close")
	}
}

func TestCloseFlushesQueuedMessages(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv := NewServer(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	hs := httptest.NewServer(srv)
	defer hs.Close()
	cli, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(hs.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.CloseNow()
	sc, err := srv.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		_ = sc.Send([]byte{byte(i)})
	}
	_ = sc.Close()
	for i := 0; i < 10; i++ {
		_, b, err := cli.Read(ctx)
		if err != nil || b[0] != byte(i) {
			t.Fatalf("message %d: %v %v", i, b, err)
		}
	}
	if _, _, err := cli.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatalf("want normal closure, got %v", err)
	}
}
