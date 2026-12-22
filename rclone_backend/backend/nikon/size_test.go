package nikon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestSizesAreReused(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Length", "42")
	}))
	defer srv.Close()

	f := &Fs{items: []nikonItem{{ID: "old", size: 7}, {ID: "failed", size: -1}}}
	items := []nikonItem{
		{ID: "old", FileURL: srv.URL}, {ID: "failed", FileURL: srv.URL}, {ID: "new", FileURL: srv.URL},
	}
	f.populateSizes(context.Background(), items)
	if items[0].size != 7 || items[1].size != 42 || items[2].size != 42 {
		t.Errorf("sizes = %d, %d, %d", items[0].size, items[1].size, items[2].size)
	}
	if n := requests.Load(); n != 2 {
		t.Errorf("%d HEAD requests, want 2", n)
	}
}
