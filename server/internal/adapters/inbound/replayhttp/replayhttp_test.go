package replayhttp

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Quinos2003/rift-arena/server/internal/core/service/replayview"
)

type fakeViewer struct {
	streams map[string][]byte
	busy    bool
	asked   []string
}

func (f *fakeViewer) List(context.Context) ([]replayview.Summary, error) {
	return []replayview.Summary{{ID: "m-1", Arena: "canyon", Ticks: 600, Players: []string{"a", "b"}}}, nil
}

func (f *fakeViewer) Stream(_ context.Context, id string) ([]byte, error) {
	f.asked = append(f.asked, id)
	if f.busy {
		return nil, replayview.ErrBusy
	}
	b, ok := f.streams[id]
	if !ok {
		return nil, replayview.ErrUnavailable
	}
	return b, nil
}

func serve(f *fakeViewer) *httptest.Server {
	mux := http.NewServeMux()
	Register(mux, f, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return httptest.NewServer(mux)
}

func get(t *testing.T, url string, gz bool) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	tr := &http.Transport{DisableCompression: true}
	if gz {
		req.Header.Set("Accept-Encoding", "gzip")
	}
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func TestListAndStream(t *testing.T) {
	f := &fakeViewer{streams: map[string][]byte{"m-1": bytes.Repeat([]byte("RIFTRPL1"), 100)}}
	srv := serve(f)
	defer srv.Close()

	resp, body := get(t, srv.URL+"/api/replays", false)
	var list []replayview.Summary
	if resp.StatusCode != 200 || json.Unmarshal(body, &list) != nil || len(list) != 1 || list[0].Arena != "canyon" {
		t.Fatalf("list %d %s", resp.StatusCode, body)
	}

	resp, body = get(t, srv.URL+"/api/replays/m-1", false)
	if resp.StatusCode != 200 || !bytes.Equal(body, f.streams["m-1"]) || resp.Header.Get("Content-Encoding") != "" {
		t.Fatalf("plain stream %d %d bytes", resp.StatusCode, len(body))
	}
	resp, body = get(t, srv.URL+"/api/replays/m-1", true)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Encoding") != "gzip" || len(body) >= len(f.streams["m-1"]) {
		t.Fatalf("gzip stream %d %q %d bytes", resp.StatusCode, resp.Header.Get("Content-Encoding"), len(body))
	}
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if plain, _ := io.ReadAll(zr); !bytes.Equal(plain, f.streams["m-1"]) {
		t.Fatal("gzip body does not decode to the stream")
	}
}

func TestBadIDsNeverReachTheViewer(t *testing.T) {
	f := &fakeViewer{}
	srv := serve(f)
	defer srv.Close()
	for _, id := range []string{"..%2F..%2Fetc%2Fpasswd", "a%20b", "x.json", string(bytes.Repeat([]byte("a"), 65))} {
		resp, _ := get(t, srv.URL+"/api/replays/"+id, false)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%q: status %d", id, resp.StatusCode)
		}
	}
	if len(f.asked) != 0 {
		t.Fatalf("viewer asked for %v", f.asked)
	}
}

func TestErrorsAreFixedText(t *testing.T) {
	f := &fakeViewer{}
	srv := serve(f)
	defer srv.Close()
	resp, body := get(t, srv.URL+"/api/replays/missing", false)
	if resp.StatusCode != http.StatusNotFound || string(body) != "replay unavailable\n" {
		t.Fatalf("missing: %d %q", resp.StatusCode, body)
	}
	f.busy = true
	resp, _ = get(t, srv.URL+"/api/replays/m-1", false)
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("busy: %d", resp.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/replays/m-1", nil)
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", r.StatusCode)
	}
}
