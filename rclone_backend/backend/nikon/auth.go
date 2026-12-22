package nikon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/config/configmap"
)

// Nikon API constants — stable across sessions.
const (
	userAgent        = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"
	transferListPage = "https://imagingcloud.nikon.com/transfer/list/"
	apiHost          = "api.user.cwp.imagingcloud.nikon.com"
	listPath         = "/bff/transfer/list"
	apiListURL       = "https://api.user.cwp.imagingcloud.nikon.com/bff/transfer/list"
	tokenPath        = "openid-connect/token"
	oidcTokenURL     = "https://auth.accounts.cld.nikon.com/auth/realms/user/protocol/openid-connect/token"
	oidcClientID     = "c0004"
)

// extractTokensJS scans localStorage and sessionStorage for any entry whose
// JSON value contains both access_token and refresh_token string fields.
// Works with oidc-client-ts, keycloak-js adapters, and custom OIDC stores.
const extractTokensJS = `(function(){
	function probe(val, depth) {
		if (!val || typeof val !== 'object' || Array.isArray(val) || depth > 4) return null;
		var access = val.access_token || val.accessToken || val.accessTokenValue;
		var refresh = val.refresh_token || val.refreshToken || val.refreshTokenValue;
		if (typeof access === 'string' && access.length > 20 &&
		    typeof refresh === 'string' && refresh.length > 20) {
			return {
				access_token:  access,
				refresh_token: refresh,
				expires_at:    val.expires_at || val.expiresAt || 0,
				expires_in:    val.expires_in || val.expiresIn || 0
			};
		}
		for (var k in val) {
			var r = probe(val[k], depth + 1);
			if (r) return r;
		}
		return null;
	}
	var marker = '__rclone_nikon_capture__:';
	try {
		if (typeof window.name === 'string' && window.name.indexOf(marker) === 0) {
			var captured = JSON.parse(window.name.slice(marker.length));
			for (var wi = captured.length - 1; wi >= 0; wi--) {
				var wr = probe(captured[wi], 0);
				if (wr) return JSON.stringify(wr);
			}
		}
	} catch(e) {}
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

// captureTokensJS is injected before page scripts run. It records successful
// OIDC token responses into window.name so the value survives cross-origin
// redirects back from Nikon's account domain.
const captureTokensJS = `(function(){
	if (window.__rcloneNikonCaptureInstalled) return;
	window.__rcloneNikonCaptureInstalled = true;
	var marker = '__rclone_nikon_capture__:';
	function stash(payload) {
		try {
			var captured = [];
			if (typeof window.name === 'string' && window.name.indexOf(marker) === 0) {
				captured = JSON.parse(window.name.slice(marker.length)) || [];
			}
			captured.push(payload);
			window.name = marker + JSON.stringify(captured.slice(-20));
		} catch(e) {}
	}
	function inspect(url, text) {
		if (!url || String(url).indexOf('openid-connect/token') === -1 || !text) return;
		try {
			var payload = JSON.parse(text);
			if (payload && (payload.access_token || payload.refresh_token)) stash(payload);
		} catch(e) {}
	}
	var originalFetch = window.fetch;
	if (originalFetch) {
		window.fetch = function(input, init) {
			var url = (typeof input === 'string') ? input : ((input && input.url) || '');
			return originalFetch.apply(this, arguments).then(function(response) {
				try {
					if (String(url).indexOf('openid-connect/token') !== -1) {
						response.clone().text().then(function(text) { inspect(url, text); }).catch(function() {});
					}
				} catch(e) {}
				return response;
			});
		};
	}
	var originalOpen = XMLHttpRequest.prototype.open;
	var originalSend = XMLHttpRequest.prototype.send;
	XMLHttpRequest.prototype.open = function(method, url) {
		this.__rcloneNikonURL = url;
		return originalOpen.apply(this, arguments);
	};
	XMLHttpRequest.prototype.send = function() {
		try {
			this.addEventListener('load', function() {
				try { inspect(this.__rcloneNikonURL || this.responseURL, this.responseText); } catch(e) {}
			});
		} catch(e) {}
		return originalSend.apply(this, arguments);
	};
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

type browserCaptureState struct {
	mu             sync.Mutex
	done           chan struct{}
	doneOnce       sync.Once
	tokenResponses map[network.RequestID]string
	seen           map[string]bool

	accessToken   string
	refreshToken  string
	tokenEndpoint string
	clientID      string
	expiresIn     int64
	tokenExpiry   int64
	listURL       string
	listHeaders   map[string]string
	listBody      map[string]interface{}
}

func newBrowserCaptureState() *browserCaptureState {
	return &browserCaptureState{
		done:           make(chan struct{}),
		tokenResponses: make(map[network.RequestID]string),
		seen:           make(map[string]bool),
		listHeaders:    make(map[string]string),
		listBody:       make(map[string]interface{}),
	}
}

// BrowserCapture launches a visible Chrome window, navigates to Nikon Imaging
// Cloud, and waits for the user to log in.  It then reads the OIDC tokens
// from network traffic and browser storage.
func BrowserCapture(ctx context.Context) (*capturedAuth, error) {
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", false),
		chromedp.UserAgent(userAgent),
		chromedp.NoDefaultBrowserCheck,
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()

	chromedpCtx, cancelChrome := chromedp.NewContext(allocCtx,
		chromedp.WithLogf(func(string, ...interface{}) {}), // suppress internal logs
	)
	defer cancelChrome()

	state := newBrowserCaptureState()
	chromedp.ListenTarget(chromedpCtx, func(ev any) {
		switch e := ev.(type) {
		case *network.EventRequestWillBeSent:
			state.captureRequest(chromedpCtx, e)
		case *network.EventResponseReceived:
			state.captureResponse(e)
		case *network.EventLoadingFinished:
			if endpoint := state.responseEndpoint(e.RequestID); endpoint != "" {
				go state.captureTokenResponse(chromedpCtx, e.RequestID, endpoint)
			}
		}
	})

	fmt.Fprintln(os.Stderr, "\nOpening browser — please log in to Nikon Imaging Cloud.")

	if err := chromedp.Run(chromedpCtx,
		network.Enable().
			WithMaxTotalBufferSize(10*1024*1024).
			WithMaxResourceBufferSize(1024*1024).
			WithMaxPostDataSize(256*1024),
		chromedp.ActionFunc(func(ctx context.Context) error {
			_, err := page.AddScriptToEvaluateOnNewDocument(captureTokensJS).Do(ctx)
			return err
		}),
		chromedp.Navigate(transferListPage),
	); err != nil {
		return nil, fmt.Errorf("opening browser: %w", err)
	}

	fmt.Fprintln(os.Stderr, "Waiting for login (up to 5 minutes)...")

	type storedTokens struct {
		AccessToken  string  `json:"access_token"`
		RefreshToken string  `json:"refresh_token"`
		ExpiresAt    float64 `json:"expires_at"`
		ExpiresIn    float64 `json:"expires_in"`
	}

	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-state.done:
			fmt.Fprintln(os.Stderr, "Login detected — credentials captured.")
			// Tokens usually arrive before the app fires its /bff/transfer/list
			// request. Give that request a short grace window so we replay the
			// real captured template instead of falling back to defaults.
			state.awaitListTemplate(chromedpCtx, 8*time.Second)
			return state.auth(), nil
		case <-time.After(2 * time.Second):
		}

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

		expiry := int64(tok.ExpiresAt)
		if expiry == 0 && tok.ExpiresIn > 0 {
			expiry = time.Now().Unix() + int64(tok.ExpiresIn)
		}
		state.captureStoredTokens(tok.AccessToken, tok.RefreshToken, expiry)
	}

	return nil, fmt.Errorf("timed out waiting for login (5 minutes)")
}

func (s *browserCaptureState) captureRequest(ctx context.Context, e *network.EventRequestWillBeSent) {
	if e.Request == nil {
		return
	}

	requestURL := e.Request.URL
	if strings.Contains(requestURL, apiHost) {
		if token := headerValue(e.Request.Headers, "access_token"); token != "" {
			s.note("api_access_token", "Captured access token from Nikon API request.")
			s.setAccessToken(token, 0)
		}
	}

	if strings.Contains(requestURL, listPath) {
		s.mu.Lock()
		if s.listURL == "" {
			s.listURL = requestURL
			s.listHeaders = sanitizeHeaders(e.Request.Headers)
			s.noteLocked("list_template", "Captured transfer/list request template.")
		}
		s.mu.Unlock()

		if e.Request.HasPostData || len(e.Request.PostDataEntries) > 0 {
			if body := postDataEntries(e.Request.PostDataEntries); body != "" {
				s.captureListBody(body)
			} else {
				go s.captureRequestPostData(ctx, e.RequestID, true)
			}
		}
	}

	if strings.Contains(requestURL, tokenPath) {
		endpoint := strings.Split(requestURL, "?")[0]
		s.mu.Lock()
		s.tokenEndpoint = endpoint
		s.noteLocked("token_request", "Captured OIDC token request.")
		s.mu.Unlock()

		if e.Request.HasPostData || len(e.Request.PostDataEntries) > 0 {
			if body := postDataEntries(e.Request.PostDataEntries); body != "" {
				s.captureTokenRequestBody(body)
			} else {
				go s.captureRequestPostData(ctx, e.RequestID, false)
			}
		}
	}
}

func (s *browserCaptureState) captureResponse(e *network.EventResponseReceived) {
	if e.Response == nil || !strings.Contains(e.Response.URL, tokenPath) {
		return
	}
	if e.Response.Status < 200 || e.Response.Status >= 300 {
		return
	}

	s.mu.Lock()
	s.tokenResponses[e.RequestID] = strings.Split(e.Response.URL, "?")[0]
	s.mu.Unlock()
}

func (s *browserCaptureState) responseEndpoint(requestID network.RequestID) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	endpoint := s.tokenResponses[requestID]
	delete(s.tokenResponses, requestID)
	return endpoint
}

func (s *browserCaptureState) captureRequestPostData(ctx context.Context, requestID network.RequestID, listRequest bool) {
	postData, err := network.GetRequestPostData(requestID).Do(ctx)
	if err != nil || len(postData) == 0 {
		return
	}
	if listRequest {
		s.captureListBody(string(postData))
		return
	}
	s.captureTokenRequestBody(string(postData))
}

func (s *browserCaptureState) captureTokenResponse(ctx context.Context, requestID network.RequestID, endpoint string) {
	body, err := network.GetResponseBody(requestID).Do(ctx)
	if err != nil || len(body) == 0 {
		return
	}

	var payload struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return
	}

	s.mu.Lock()
	if endpoint != "" {
		s.tokenEndpoint = endpoint
	}
	if payload.AccessToken != "" {
		s.noteLocked("token_response_access", "Captured access token from OIDC response.")
		s.accessToken = payload.AccessToken
	}
	if payload.RefreshToken != "" {
		s.noteLocked("token_response_refresh", "Captured refresh token from OIDC response.")
		s.refreshToken = payload.RefreshToken
	}
	if payload.ExpiresIn > 0 {
		s.expiresIn = payload.ExpiresIn
		s.tokenExpiry = time.Now().Unix() + payload.ExpiresIn
	}
	s.readyLocked()
	s.mu.Unlock()
}

func (s *browserCaptureState) captureTokenRequestBody(body string) {
	form, err := url.ParseQuery(body)
	if err != nil {
		return
	}
	if clientID := form.Get("client_id"); clientID != "" {
		s.mu.Lock()
		s.clientID = clientID
		s.noteLocked("client_id", "Captured OIDC client ID.")
		s.mu.Unlock()
	}
}

func (s *browserCaptureState) captureListBody(body string) {
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		return
	}

	s.mu.Lock()
	s.listBody = parsed
	s.mu.Unlock()
}

func (s *browserCaptureState) captureStoredTokens(accessToken, refreshToken string, expiry int64) {
	s.mu.Lock()
	if accessToken != "" {
		s.noteLocked("storage_access", "Captured access token from browser storage/runtime.")
		s.accessToken = accessToken
	}
	if refreshToken != "" {
		s.noteLocked("storage_refresh", "Captured refresh token from browser storage/runtime.")
		s.refreshToken = refreshToken
	}
	if expiry > 0 {
		s.tokenExpiry = expiry
	}
	s.readyLocked()
	s.mu.Unlock()
}

func (s *browserCaptureState) setAccessToken(accessToken string, expiresIn int64) {
	s.mu.Lock()
	if accessToken != "" {
		s.accessToken = accessToken
	}
	if expiresIn > 0 {
		s.expiresIn = expiresIn
		s.tokenExpiry = time.Now().Unix() + expiresIn
	}
	s.readyLocked()
	s.mu.Unlock()
}

func (s *browserCaptureState) readyLocked() {
	if s.accessToken != "" && s.refreshToken != "" {
		s.doneOnce.Do(func() { close(s.done) })
	}
}

// awaitListTemplate blocks until the /bff/transfer/list request template (URL and
// body) has been captured, or the grace window / context elapses. It lets the
// caller replay the real request rather than falling back to hardcoded defaults.
func (s *browserCaptureState) awaitListTemplate(ctx context.Context, d time.Duration) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		got := s.listURL != "" && len(s.listBody) > 0
		s.mu.Unlock()
		if got {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (s *browserCaptureState) note(key, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noteLocked(key, msg)
}

func (s *browserCaptureState) noteLocked(key, msg string) {
	if s.seen[key] {
		return
	}
	s.seen[key] = true
	fmt.Fprintln(os.Stderr, msg)
}

func (s *browserCaptureState) auth() *capturedAuth {
	s.mu.Lock()
	defer s.mu.Unlock()

	country := tokenCountry(s.accessToken)

	expiry := s.tokenExpiry
	if expiry == 0 && s.expiresIn > 0 {
		expiry = time.Now().Unix() + s.expiresIn
	}
	if expiry == 0 {
		expiry = time.Now().Unix() + 3600
	}

	listURL := s.listURL
	if listURL == "" {
		listURL = apiListURL
	}
	headers := s.listHeaders
	if len(headers) == 0 {
		headers = map[string]string{
			"content-type": "application/json",
			"referer":      "https://imagingcloud.nikon.com/",
		}
	}
	body := s.listBody
	if len(body) == 0 {
		body = defaultListBody(country)
	}

	tokenEndpoint := s.tokenEndpoint
	if tokenEndpoint == "" {
		tokenEndpoint = oidcTokenURL
	}
	clientID := s.clientID
	if clientID == "" {
		clientID = oidcClientID
	}

	return &capturedAuth{
		accessToken:   s.accessToken,
		refreshToken:  s.refreshToken,
		tokenEndpoint: tokenEndpoint,
		clientID:      clientID,
		listURL:       listURL,
		listHeaders:   headers,
		listBody:      body,
		tokenExpiry:   expiry,
	}
}

func tokenCountry(accessToken string) string {
	if country := decodeJWTClaim(accessToken, "countryCode"); country != "" {
		return country
	}
	return "US"
}

func defaultListBody(country string) map[string]interface{} {
	return map[string]interface{}{
		"country":               country,
		"upload_source_id_list": []interface{}{},
		"device_id_list":        []interface{}{},
		"file_format_id_list":   []interface{}{},
		"lifetime":              30,
		"limit":                 20,
		"offset":                1,
		"sort_condition":        "0",
		"sort_desc":             "1",
		"thirdpcs_list":         []interface{}{},
	}
}

func headerValue(headers network.Headers, name string) string {
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			return fmt.Sprintf("%v", v)
		}
	}
	return ""
}

func sanitizeHeaders(headers network.Headers) map[string]string {
	out := make(map[string]string)
	for k, v := range headers {
		switch strings.ToLower(k) {
		case "access_token", "content-length", "host", "cookie":
			continue
		default:
			out[k] = fmt.Sprintf("%v", v)
		}
	}
	return out
}

func postDataEntries(entries []*network.PostDataEntry) string {
	var b strings.Builder
	for _, entry := range entries {
		if entry != nil {
			b.WriteString(entry.Bytes)
		}
	}
	return b.String()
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

var errLoginExpired = errors.New("login expired")

func isLoginExpired(err error) bool { return errors.Is(err, errLoginExpired) }

// refreshAccessToken exchanges the stored refresh_token for a new access_token
// via the OIDC token endpoint and persists the result.
func refreshAccessToken(ctx context.Context, m configmap.Mapper, opt *Options) error {
	// Another process may have renewed the login. Refresh tokens rotate, so
	// always use the newest one.
	if latest, ok := m.Get("refresh_token"); ok && latest != "" {
		opt.RefreshToken = latest
	}
	if opt.RefreshToken == "" || opt.TokenEndpoint == "" || opt.ClientID == "" {
		return fmt.Errorf(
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
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", userAgent)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("token refresh: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		detail := strings.TrimSpace(string(body))
		if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnauthorized {
			return fmt.Errorf("token refresh HTTP %d: %s", resp.StatusCode, detail)
		}
		return fmt.Errorf("%w: token refresh HTTP %d: %s — run: rclone config reconnect <remote>:",
			errLoginExpired, resp.StatusCode, detail)
	}

	var payload struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return fmt.Errorf("decoding token response: %w", err)
	}
	if payload.AccessToken == "" {
		return fmt.Errorf(
			"token refresh: response had no access_token — run: rclone config reconnect <remote>:")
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
	return nil
}
