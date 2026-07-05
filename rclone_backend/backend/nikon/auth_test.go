package nikon

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"
)

func TestBrowserCaptureStateAuthUsesNetworkCapturedValues(t *testing.T) {
	state := newBrowserCaptureState()
	state.captureTokenRequestBody("grant_type=authorization_code&client_id=client-from-browser")
	state.captureListBody(`{"country":"SE","limit":20,"offset":1}`)
	state.captureStoredTokens(jwtWithClaims(t, map[string]interface{}{
		"countryCode": "SE",
	}), "refresh-token", time.Now().Unix()+300)

	select {
	case <-state.done:
	default:
		t.Fatal("capture state was not marked ready")
	}

	auth := state.auth()
	if auth.clientID != "client-from-browser" {
		t.Fatalf("clientID = %q, want captured client ID", auth.clientID)
	}
	if auth.refreshToken != "refresh-token" {
		t.Fatalf("refreshToken = %q, want captured refresh token", auth.refreshToken)
	}
	if auth.listBody["country"] != "SE" {
		t.Fatalf("list country = %v, want SE", auth.listBody["country"])
	}
}

func TestSanitizeHeadersDropsVolatileHeaders(t *testing.T) {
	headers := sanitizeHeaders(network.Headers{
		"access_token":   "secret",
		"Content-Length": "123",
		"Host":           "api.user.cwp.imagingcloud.nikon.com",
		"Cookie":         "session=secret",
		"Referer":        "https://imagingcloud.nikon.com/",
	})

	for _, key := range []string{"access_token", "Content-Length", "Host", "Cookie"} {
		if _, ok := headers[key]; ok {
			t.Fatalf("volatile header %q was not removed", key)
		}
	}
	if headers["Referer"] == "" {
		t.Fatal("expected non-volatile Referer header to be preserved")
	}
}

func jwtWithClaims(t *testing.T, claims map[string]interface{}) string {
	t.Helper()

	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return "header." + base64.RawURLEncoding.EncodeToString(payload) + ".signature"
}
