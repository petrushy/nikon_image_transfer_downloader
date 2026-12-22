package nikon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rclone/rclone/fs"
)

func TestStalledDownloadEnds(t *testing.T) {
	release := make(chan struct{})
	agent := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agent <- r.UserAgent()
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("start"))
		w.(http.Flusher).Flush()
		<-release
	}))
	defer srv.Close()
	defer close(release)

	ctx, config := fs.AddConfig(context.Background())
	config.Timeout = fs.Duration(300 * time.Millisecond)
	resp, err := newHTTPClient(ctx).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if got := <-agent; got != userAgent {
		t.Errorf("User-Agent = %q", got)
	}
	ended := make(chan error, 1)
	go func() { _, err := io.ReadAll(resp.Body); ended <- err }()
	select {
	case err := <-ended:
		if err == nil {
			t.Error("no error for an incomplete download")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for a stalled download")
	}
}
