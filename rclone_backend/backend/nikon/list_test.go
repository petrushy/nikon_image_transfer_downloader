package nikon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Configs saved before the API required upload_source_id_list must still work.
func TestFetchPageAddsUploadSourceIDList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["upload_source_id_list"].([]interface{}); !ok {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"item_info":{"item_list":[{"id":"1","name":"a.NEF"}]}}`))
	}))
	defer srv.Close()

	f := &Fs{opt: Options{ListURL: srv.URL}, listBody: map[string]interface{}{"country": "SE"}}
	items, err := f.fetchPage(context.Background(), 1)
	if err != nil || len(items) != 1 {
		t.Fatalf("items=%v err=%v", items, err)
	}
}

func TestFetchPageReportsErrorCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error_code": "E01_9001"}`))
	}))
	defer srv.Close()

	f := &Fs{opt: Options{ListURL: srv.URL}}
	if _, err := f.fetchPage(context.Background(), 1); err == nil || !strings.Contains(err.Error(), "E01_9001") {
		t.Fatalf("expected error code in error, got %v", err)
	}
}
