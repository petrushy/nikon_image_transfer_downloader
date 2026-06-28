package nikon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/config/configmap"
)

// Nikon API constants — stable across sessions.
const (
	userAgent        = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"
	transferListPage = "https://imagingcloud.nikon.com/transfer/list/"
	apiListURL       = "https://api.user.cwp.imagingcloud.nikon.com/bff/transfer/list"
	oidcTokenURL     = "https://auth.accounts.cld.nikon.com/auth/realms/user/protocol/openid-connect/token"
	oidcClientID     = "c0004"
)

// extractTokensJS scans localStorage and sessionStorage for any entry whose
// JSON value contains both access_token and refresh_token string fields.
// Works with oidc-client-ts, keycloak-js adapters, and custom OIDC stores.
const extractTokensJS = `(function(){
	function probe(val, depth) {
		if (!val || typeof val !== 'object' || Array.isArray(val) || depth > 4) return null;
		if (typeof val.access_token === 'string' && val.access_token.length > 20 &&
		    typeof val.refresh_token === 'string' && val.refresh_token.length > 20) {
			return {
				access_token:  val.access_token,
				refresh_token: val.refresh_token,
				expires_at:    val.expires_at || val.expiresAt || 0
			};
		}
		for (var k in val) {
			var r = probe(val[k], depth + 1);
			if (r) return r;
		}
		return null;
	}
	var storages = [];
	try { storages.push(localStorage); }   catch(e) {}
	try { storages.push(sessionStorage); } catch(e) {}
	for (var si = 0; si < storages.length; si++) {
		var s = storages[si];
		for (var i = 0; i < s.length; i++) {
			var key = s.key(i);
			if (!key) continue;
			try {
				var raw = s.getItem(key);
				if (!raw || raw.indexOf('token') === -1) continue;
				var r = probe(JSON.parse(raw), 0);
				if (r) return JSON.stringify(r);
			} catch(e) {}
		}
	}
	return null;
})()`

// capturedAuth holds everything needed to talk to the Nikon list API.
type capturedAuth struct {
	accessToken   string
	refreshToken  string
	tokenEndpoint string
	clientID      string
	listURL       string
	listHeaders   map[string]string
	listBody      map[string]interface{}
	tokenExpiry   int64
}

// BrowserCapture launches a visible Chrome window, navigates to Nikon Imaging
// Cloud, and waits for the user to log in.  It then reads the OIDC tokens
// from browser storage — no CDP request interception needed.
func BrowserCapture(ctx context.Context) (*capturedAuth, error) {
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", false),
		chromedp.NoDefaultBrowserCheck,
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()

	chromedpCtx, cancelChrome := chromedp.NewContext(allocCtx,
		chromedp.WithLogf(func(string, ...interface{}) {}), // suppress internal logs
	)
	defer cancelChrome()

	fmt.Fprintln(os.Stderr, "\nOpening browser — please log in to Nikon Imaging Cloud.")

	if err := chromedp.Run(chromedpCtx, chromedp.Navigate(transferListPage)); err != nil {
		return nil, fmt.Errorf("opening browser: %w", err)
	}

	fmt.Fprintln(os.Stderr, "Waiting for login (up to 5 minutes)...")

	type storedTokens struct {
		AccessToken  string  `json:"access_token"`
		RefreshToken string  `json:"refresh_token"`
		ExpiresAt    float64 `json:"expires_at"`
	}

	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		time.Sleep(2 * time.Second)

		var raw *string
		if err := chromedp.Run(chromedpCtx, chromedp.Evaluate(extractTokensJS, &raw)); err != nil {
			continue
		}
		if raw == nil || *raw == "null" || *raw == "" {
			continue
		}

		var tok storedTokens
		if err := json.Unmarshal([]byte(*raw), &tok); err != nil || tok.AccessToken == "" {
			continue
		}

		country := decodeJWTClaim(tok.AccessToken, "countryCode")
		if country == "" {
			country = "US"
		}

		expiry := int64(tok.ExpiresAt)
		if expiry == 0 {
			expiry = time.Now().Unix() + 3600
		}

		fmt.Fprintln(os.Stderr, "Login detected — credentials captured.")

		return &capturedAuth{
			accessToken:   tok.AccessToken,
			refreshToken:  tok.RefreshToken,
			tokenEndpoint: oidcTokenURL,
			clientID:      oidcClientID,
			listURL:       apiListURL,
			listHeaders: map[string]string{
				"content-type": "application/json",
				"referer":      "https://imagingcloud.nikon.com/",
			},
			listBody: map[string]interface{}{
				"country":             country,
				"device_id_list":      []interface{}{},
				"file_format_id_list": []interface{}{},
				"lifetime":            30,
				"limit":               20,
				"offset":              1,
				"sort_condition":      "0",
				"sort_desc":           "1",
				"thirdpcs_list":       []interface{}{},
			},
			tokenExpiry: expiry,
		}, nil
	}

	return nil, fmt.Errorf("timed out waiting for login (5 minutes)")
}

// decodeJWTClaim extracts a claim from a JWT payload without verifying the signature.
func decodeJWTClaim(token, claim string) string {
	parts := strings.SplitN(token, ".", 3)
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims map[string]interface{}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	if v, ok := claims[claim]; ok {
		return fmt.Sprintf("%v", v)
	}
	return ""
}

// saveAuth persists a capturedAuth into an rclone configmap.
func saveAuth(m configmap.Mapper, a *capturedAuth) error {
	hdrsJSON, err := json.Marshal(a.listHeaders)
	if err != nil {
		return err
	}
	bodyJSON, err := json.Marshal(a.listBody)
	if err != nil {
		return err
	}
	m.Set("access_token", a.accessToken)
	m.Set("refresh_token", a.refreshToken)
	m.Set("token_endpoint", a.tokenEndpoint)
	m.Set("client_id", a.clientID)
	m.Set("list_url", a.listURL)
	m.Set("list_headers", string(hdrsJSON))
	m.Set("list_body", string(bodyJSON))
	m.Set("token_expiry", fmt.Sprintf("%d", a.tokenExpiry))
	return nil
}

// refreshAccessToken exchanges the stored refresh_token for a new access_token
// via the OIDC token endpoint and persists the result.
func refreshAccessToken(ctx context.Context, m configmap.Mapper, opt *Options) (string, error) {
	if opt.RefreshToken == "" || opt.TokenEndpoint == "" || opt.ClientID == "" {
		return "", fmt.Errorf(
			"no OIDC credentials in config — run: rclone config reconnect <remote>:")
	}

	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {opt.RefreshToken},
		"client_id":     {opt.ClientID},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, opt.TokenEndpoint,
		strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", userAgent)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("token refresh: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("token refresh HTTP %d: %s — run: rclone config reconnect <remote>:",
			resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var payload struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", fmt.Errorf("decoding token response: %w", err)
	}

	expiry := time.Now().Unix() + payload.ExpiresIn
	if payload.ExpiresIn == 0 {
		expiry = time.Now().Unix() + 3600
	}
	m.Set("access_token", payload.AccessToken)
	m.Set("token_expiry", fmt.Sprintf("%d", expiry))
	if payload.RefreshToken != "" {
		m.Set("refresh_token", payload.RefreshToken)
		opt.RefreshToken = payload.RefreshToken
	}
	opt.AccessToken = payload.AccessToken
	opt.TokenExpiry = expiry
	fs.Debugf(nil, "nikon: token refreshed, expires in %ds", payload.ExpiresIn)
	return payload.AccessToken, nil
}
