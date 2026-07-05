package nikon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// The list API omits file sizes, so the backend learns them via HEAD requests
// against the presigned URLs. These tests cover that path with a local server.

func TestHeadContentLength(t *testing.T) {
	const size = int64(30919076)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			t.Errorf("expected HEAD, got %s", r.Method)
		}
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	got, err := headContentLength(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("headContentLength: %v", err)
	}
	if got != size {
		t.Fatalf("size = %d, want %d", got, size)
	}
}

func TestHeadContentLengthError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	if _, err := headContentLength(context.Background(), srv.URL); err == nil {
		t.Fatal("expected error on HTTP 403, got nil")
	}
}

func TestPopulateSizes(t *testing.T) {
	const size = int64(12345)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	f := &Fs{}
	items := []nikonItem{
		{ID: "a", FileURL: srv.URL},
		{ID: "b", FileURL: ""}, // no URL -> stays unknown (-1)
	}
	f.populateSizes(context.Background(), items)

	if items[0].size != size {
		t.Fatalf("items[0].size = %d, want %d", items[0].size, size)
	}
	if items[1].size != -1 {
		t.Fatalf("items[1].size = %d, want -1 for missing URL", items[1].size)
	}
}
