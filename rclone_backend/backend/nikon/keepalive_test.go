package nikon

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rclone/rclone/fs/config/configmap"
)

func TestKeepAlive(t *testing.T) {
	var used []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.FormValue("refresh_token")
		used = append(used, token)
		if token == "expired" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprint(w, `{"access_token":"a2","refresh_token":"r2","expires_in":300}`)
	}))
	defer srv.Close()

	now := time.Now()
	m := configmap.Simple{"refresh_token": "expired"}
	f := &Fs{m: m, opt: Options{
		TokenEndpoint: srv.URL, ClientID: "c", RefreshToken: "expired",
		TokenExpiry: now.Unix(),
	}}
	ctx := context.Background()

	if f.keepAlive(ctx, now.Add(10*time.Minute), ""); len(used) != 0 {
		t.Fatal("refreshed too early")
	}
	later := now.Add(16 * time.Minute)
	failed := f.keepAlive(ctx, later, "")
	if failed = f.keepAlive(ctx, later, failed); failed != "expired" || len(used) != 1 {
		t.Fatalf("a refused token must be tried once: failed=%q used=%v", failed, used)
	}
	// Logging in again elsewhere updates the config.
	m["refresh_token"] = "r1"
	if failed = f.keepAlive(ctx, later, failed); failed != "" || used[len(used)-1] != "r1" {
		t.Fatalf("new login not used: failed=%q used=%v", failed, used)
	}
	if m["refresh_token"] != "r2" || f.accessToken() != "a2" {
		t.Fatal("rotated tokens not saved")
	}
}

func TestDefaultsForTokenOnlyConfig(t *testing.T) {
	got, err := NewFs(context.Background(), "n", "", configmap.Simple{"access_token": "x"})
	if err != nil {
		t.Fatal(err)
	}
	f := got.(*Fs)
	if f.opt.ListURL != apiListURL || f.opt.TokenEndpoint != oidcTokenURL || f.opt.ClientID != oidcClientID || f.listBody["country"] == nil {
		t.Fatalf("defaults missing: %+v", f.listBody)
	}
}
