// Package nikon provides a read-only rclone backend for Nikon Imaging Cloud.
//
// During `rclone config` a visible Chrome window is opened; the user logs in
// and the backend reads the OIDC tokens from browser storage.  After that
// tokens are refreshed silently via the captured OIDC endpoint, and files
// are streamed directly from Nikon's presigned download URLs.
package nikon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/rclone/rclone/backend/overview"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/config/configmap"
	"github.com/rclone/rclone/fs/config/configstruct"
	"github.com/rclone/rclone/fs/hash"
)

func init() {
	fs.Register(&fs.RegInfo{
		Name:        "nikon",
		Description: "Nikon Imaging Cloud (read-only)",
		NewFs:       NewFs,
		Config:      configFunc,
		// Without this rclone logs a "no overview data found" error on every
		// run, since it only ships metadata for its own backends.
		Overview: &overview.BackendConfig{
			Backend:       "nikon",
			Name:          "Nikon Imaging Cloud",
			Tier:          "Tier 4",
			DataIntegrity: "Other",
			Features:      []string{"ReadMimeType"},
			Precision:     int64(time.Second),
		},
		Options: fs.Options{
			{
				Name:      "access_token",
				Help:      "Access token (set automatically by `rclone config`)",
				Sensitive: true,
			},
			{
				Name:      "refresh_token",
				Help:      "OIDC refresh token (set automatically by `rclone config`)",
				Sensitive: true,
			},
			{
				Name: "token_endpoint",
				Help: "OIDC token endpoint URL (set automatically by `rclone config`)",
			},
			{
				Name: "client_id",
				Help: "OIDC client ID (set automatically by `rclone config`)",
			},
			{
				Name: "list_url",
				Help: "Nikon list API URL (set automatically by `rclone config`)",
			},
			{
				Name: "list_headers",
				Help: "Extra list API request headers as JSON (set automatically by `rclone config`)",
			},
			{
				Name: "list_body",
				Help: "Base list API request body as JSON (set automatically by `rclone config`)",
			},
			{
				Name:    "token_expiry",
				Help:    "Access token expiry as Unix timestamp (set automatically)",
				Default: "0",
			},
			{
				Name:    "cache_ttl_s",
				Help:    "How long (seconds) to cache the image listing before re-fetching",
				Default: "300",
			},
		},
	})
}

// configFunc is called by `rclone config` and `rclone config reconnect`.
// It opens a browser window for the user to log in and captures credentials.
func configFunc(ctx context.Context, name string, m configmap.Mapper, config fs.ConfigIn) (*fs.ConfigOut, error) {
	switch config.State {
	case "":
		return fs.ConfigConfirm("auth", true,
			"config_browser",
			"This will open a Chrome browser window so you can log in to Nikon Imaging Cloud.\nProceed?")

	case "auth":
		if config.Result != "true" {
			return nil, fmt.Errorf("auth cancelled")
		}
		captured, err := BrowserCapture(ctx)
		if err != nil {
			return nil, err
		}
		if err := saveAuth(m, captured); err != nil {
			return nil, fmt.Errorf("saving credentials: %w", err)
		}
		return fs.ConfigGoto("done")

	case "done":
		return nil, nil
	}
	return nil, fmt.Errorf("unknown config state %q", config.State)
}

// Options holds the backend's persisted configuration.
type Options struct {
	AccessToken   string `config:"access_token"`
	RefreshToken  string `config:"refresh_token"`
	TokenEndpoint string `config:"token_endpoint"`
	ClientID      string `config:"client_id"`
	ListURL       string `config:"list_url"`
	ListHeaders   string `config:"list_headers"`
	ListBody      string `config:"list_body"`
	TokenExpiry   int64  `config:"token_expiry"`
	CacheTTLS     int    `config:"cache_ttl_s"`
}

// Fs represents the Nikon Imaging Cloud filesystem.
type Fs struct {
	name     string
	root     string
	opt      Options
	m        configmap.Mapper
	mu       sync.Mutex
	fetchMu  sync.Mutex // serialises cache refills so concurrent callers don't stampede
	items    []nikonItem
	cachedAt time.Time
	features *fs.Features

	stopKeepAlive context.CancelFunc

	// Parsed once from opt.ListHeaders / opt.ListBody.
	listHeaders map[string]string
	listBody    map[string]interface{}
}

// Object is one file in the virtual YYYY/MM/DD tree.
type Object struct {
	fs     *Fs
	remote string // path relative to f.root, e.g. "2024/06/28/DSC_0001.NEF"
	item   nikonItem
}

// nikonItem is the shape of one entry in item_info.item_list from the API.
//
// The list API does NOT return a file size, so `size` is populated separately
// via a HEAD request against the presigned FileURL (see populateSizes). It is
// -1 while unknown, which rclone treats as "stream without a known length".
type nikonItem struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	FileURL    string `json:"original_file_url"`
	Extension  string `json:"file_extension"`
	Device     string `json:"device_name"`
	ShootDate  string `json:"shooting_date"`
	UploadDate string `json:"upload_date"`

	size int64 // real byte size from HEAD; -1 if unknown
}

// ------------------------------------------------------------
// Construction
// ------------------------------------------------------------

// NewFs creates a new Fs for the given root.
func NewFs(ctx context.Context, name, root string, m configmap.Mapper) (fs.Fs, error) {
	opt := new(Options)
	if err := configstruct.Set(m, opt); err != nil {
		return nil, err
	}

	f := &Fs{
		name: name,
		root: strings.Trim(root, "/"),
		opt:  *opt,
		m:    m,
	}

	f.opt.setDefaults()
	if err := f.parseStoredJSON(); err != nil {
		return nil, err
	}
	if len(f.listBody) == 0 {
		f.listBody = defaultListBody(tokenCountry(f.opt.AccessToken))
	}
	f.startKeepAlive()

	f.features = (&fs.Features{
		ReadMimeType:  true,
		DirCacheFlush: f.invalidateCache,
	}).Fill(ctx, f)

	// If the root points at an existing file (rather than a directory),
	// rclone expects the Fs to be rooted at the parent and to report
	// fs.ErrorIsFile so single-file operations (copy/cat) resolve correctly.
	if f.root != "" {
		if _, ok, err := f.findByAbsPath(ctx, f.root); err == nil && ok {
			parent := path.Dir(f.root)
			if parent == "." || parent == "/" {
				parent = ""
			}
			f.root = parent
			return f, fs.ErrorIsFile
		}
	}

	return f, nil
}

// parseStoredJSON decodes the JSON blobs stored in Options.
func (f *Fs) parseStoredJSON() error {
	f.listHeaders = make(map[string]string)
	if f.opt.ListHeaders != "" {
		if err := json.Unmarshal([]byte(f.opt.ListHeaders), &f.listHeaders); err != nil {
			return fmt.Errorf("parsing stored list_headers: %w", err)
		}
	}

	f.listBody = make(map[string]interface{})
	if f.opt.ListBody != "" {
		if err := json.Unmarshal([]byte(f.opt.ListBody), &f.listBody); err != nil {
			return fmt.Errorf("parsing stored list_body: %w", err)
		}
	}
	return nil
}

// ------------------------------------------------------------
// fs.Info
// ------------------------------------------------------------

func (f *Fs) Name() string             { return f.name }
func (f *Fs) Root() string             { return f.root }
func (f *Fs) String() string           { return fmt.Sprintf("Nikon:%s", f.root) }
func (f *Fs) Precision() time.Duration { return time.Second }
func (f *Fs) Hashes() hash.Set         { return hash.Set(hash.None) }
func (f *Fs) Features() *fs.Features   { return f.features }

// ------------------------------------------------------------
// Token management
// ------------------------------------------------------------

func (f *Fs) ensureToken(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if time.Now().Unix() < f.opt.TokenExpiry-60 {
		return nil
	}

	return refreshAccessToken(ctx, f.m, &f.opt)
}

func (f *Fs) accessToken() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opt.AccessToken
}

// ------------------------------------------------------------
// API listing
// ------------------------------------------------------------

const pageSize = 20

func (f *Fs) fetchPage(ctx context.Context, offset int) ([]nikonItem, error) {
	body := make(map[string]interface{}, len(f.listBody)+2)
	for k, v := range f.listBody {
		body[k] = v
	}
	// Now required by the API (seen Dec 2026). Older saved configs lack it, and
	// requests without it get HTTP 400 (E01_9001).
	if _, ok := body["upload_source_id_list"]; !ok {
		body["upload_source_id_list"] = []interface{}{}
	}
	body["offset"] = offset
	body["limit"] = pageSize

	bodyJSON, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.opt.ListURL,
		bytes.NewReader(bodyJSON))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	for k, v := range f.listHeaders {
		req.Header.Set(k, v)
	}
	req.Header.Set("access_token", f.accessToken())

	resp, err := httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("nikon list request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("nikon API returned HTTP %d — token may be expired, run: rclone config reconnect <remote>:",
			resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("nikon API returned HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(detail))
	}

	var payload struct {
		ItemInfo struct {
			ItemList []nikonItem `json:"item_list"`
		} `json:"item_info"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decoding nikon response: %w", err)
	}
	return payload.ItemInfo.ItemList, nil
}

func (f *Fs) fetchAllItems(ctx context.Context) ([]nikonItem, error) {
	var all []nikonItem
	for offset := 1; ; offset += pageSize {
		page, err := f.fetchPage(ctx, offset)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < pageSize {
			break
		}
	}
	return all, nil
}

// sizeWorkers bounds how many concurrent HEAD requests we issue when learning
// file sizes, so a large library doesn't open hundreds of sockets at once.
const sizeWorkers = 16

// populateSizes fills in item.size for every item via a HEAD request against
// its presigned FileURL. The list API omits file sizes entirely, so this is
// the only way to report accurate sizes for `ls`, `copy` and `mount`. Failures
// leave size at -1 (unknown), which rclone still streams correctly. Sizes from
// the previous listing are reused, as images in the cloud do not change.
func (f *Fs) populateSizes(ctx context.Context, items []nikonItem) {
	known := make(map[string]int64)
	f.mu.Lock()
	for _, it := range f.items {
		if it.ID != "" && it.size >= 0 {
			known[it.ID] = it.size
		}
	}
	f.mu.Unlock()

	sem := make(chan struct{}, sizeWorkers)
	var wg sync.WaitGroup
	for i := range items {
		if size, ok := known[items[i].ID]; ok {
			items[i].size = size
			continue
		}
		items[i].size = -1
		if items[i].FileURL == "" {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(it *nikonItem) {
			defer wg.Done()
			defer func() { <-sem }()
			if n, err := headContentLength(ctx, it.FileURL); err == nil {
				it.size = n
			}
		}(&items[i])
	}
	wg.Wait()
}

// headContentLength issues a HEAD request and returns the Content-Length.
func headContentLength(ctx context.Context, url string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := httpClient().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("HEAD %s: HTTP %d", url, resp.StatusCode)
	}
	if resp.ContentLength < 0 {
		return 0, fmt.Errorf("HEAD %s: no Content-Length", url)
	}
	return resp.ContentLength, nil
}

// fetchItems returns the cached item list, refreshing when the TTL has elapsed.
func (f *Fs) fetchItems(ctx context.Context) ([]nikonItem, error) {
	ttl := time.Duration(f.opt.CacheTTLS) * time.Second

	f.mu.Lock()
	if time.Since(f.cachedAt) < ttl && f.items != nil {
		items := f.items
		f.mu.Unlock()
		return items, nil
	}
	f.mu.Unlock()

	// Serialise refills: only one goroutine hits the network for a cold or
	// expired cache; the rest wait here and pick up the freshly filled cache.
	f.fetchMu.Lock()
	defer f.fetchMu.Unlock()

	// Re-check: another goroutine may have refilled while we waited.
	f.mu.Lock()
	if time.Since(f.cachedAt) < ttl && f.items != nil {
		items := f.items
		f.mu.Unlock()
		return items, nil
	}
	f.mu.Unlock()

	if err := f.ensureToken(ctx); err != nil {
		return nil, err
	}
	items, err := f.fetchAllItems(ctx)
	if err != nil {
		return nil, err
	}
	f.populateSizes(ctx, items)
	if err := ctx.Err(); err != nil {
		return nil, err // do not cache sizes that are missing only because of this
	}

	f.mu.Lock()
	f.items = items
	f.cachedAt = time.Now()
	f.mu.Unlock()
	return items, nil
}

// invalidateCache forces the next fetchItems to re-fetch from the API, used to
// re-resolve short-lived presigned URLs after a mounted read fails.
func (f *Fs) invalidateCache() {
	f.mu.Lock()
	f.cachedAt = time.Time{}
	f.mu.Unlock()
}

// ------------------------------------------------------------
// Virtual path helpers
// ------------------------------------------------------------

var dateFmts = []string{
	time.RFC3339,
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
	"2006/01/02 15:04:05",
	"2006-01-02",
	"2006/01/02",
}

func parseNikonDate(s string) (time.Time, error) {
	s = strings.TrimSpace(strings.Replace(s, "Z", "+00:00", 1))
	for _, fmt := range dateFmts {
		if t, err := time.Parse(fmt, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot parse date %q", s)
}

// itemDate returns the shooting date, falling back to the upload date.
//
// The API sends shooting_date as the camera's clock time mislabelled as UTC
// (11:05:14+00:00 for a photo whose EXIF time is 11:05:14 local), so keep the
// clock reading and treat it as local time. upload_date has a correct offset.
func itemDate(it nikonItem) (time.Time, error) {
	if it.ShootDate == "" {
		return parseNikonDate(it.UploadDate)
	}
	t, err := parseNikonDate(it.ShootDate)
	if err != nil {
		return t, err
	}
	if _, offset := t.Zone(); offset == 0 {
		t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.Local)
	}
	return t, nil
}

func itemRemote(it nikonItem) string {
	t, err := itemDate(it)
	if err != nil {
		return "unknown/" + it.Name
	}
	return t.Format("2006/01/02") + "/" + it.Name
}

func itemModTime(it nikonItem) time.Time {
	t, err := itemDate(it)
	if err != nil {
		return time.Time{}
	}
	return t
}

// ------------------------------------------------------------
// fs.Fs — listing
// ------------------------------------------------------------

// List returns directory entries for dir.
// Virtual hierarchy: YYYY/MM/DD/filename (3 levels of date dirs + file leaves).
func (f *Fs) List(ctx context.Context, dir string) (fs.DirEntries, error) {
	items, err := f.fetchItems(ctx)
	if err != nil {
		return nil, err
	}

	// Compute the absolute prefix we care about.
	prefix := dir
	if f.root != "" {
		if dir == "" {
			prefix = f.root
		} else {
			prefix = f.root + "/" + dir
		}
	}
	if prefix != "" {
		prefix += "/"
	}

	seen := make(map[string]bool)
	var entries fs.DirEntries

	for _, it := range items {
		remote := itemRemote(it)

		if prefix != "" && !strings.HasPrefix(remote, prefix) {
			continue
		}

		// The portion of the path after prefix.
		rel := remote[len(prefix):]
		slash := strings.IndexByte(rel, '/')
		if slash >= 0 {
			// Intermediate directory.
			dirName := rel[:slash]
			dirEntry := path.Join(dir, dirName)
			if !seen[dirEntry] {
				seen[dirEntry] = true
				entries = append(entries, fs.NewDir(dirEntry, time.Time{}))
			}
		} else {
			// File at this level.
			obj := &Object{
				fs:     f,
				remote: path.Join(dir, rel),
				item:   it,
			}
			entries = append(entries, obj)
		}
	}

	// If root is not empty but dir is, always succeed even on no results.
	if len(entries) == 0 && (dir != "" || f.root != "") {
		// Check whether any item falls within this prefix at all.
		hasAny := false
		for _, it := range items {
			if prefix == "" || strings.HasPrefix(itemRemote(it)+"/", prefix) {
				hasAny = true
				break
			}
		}
		if !hasAny {
			return nil, fs.ErrorDirNotFound
		}
	}

	return entries, nil
}

// findByAbsPath looks up an item by its full virtual path (YYYY/MM/DD/name),
// independent of f.root. ok is false when no item matches.
func (f *Fs) findByAbsPath(ctx context.Context, abs string) (nikonItem, bool, error) {
	items, err := f.fetchItems(ctx)
	if err != nil {
		return nikonItem{}, false, err
	}
	for _, it := range items {
		if itemRemote(it) == abs {
			return it, true, nil
		}
	}
	return nikonItem{}, false, nil
}

// NewObject finds the Object at remote or returns fs.ErrorObjectNotFound.
func (f *Fs) NewObject(ctx context.Context, remote string) (fs.Object, error) {
	want := remote
	if f.root != "" {
		want = f.root + "/" + remote
	}
	it, ok, err := f.findByAbsPath(ctx, want)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fs.ErrorObjectNotFound
	}
	return &Object{fs: f, remote: remote, item: it}, nil
}

// ------------------------------------------------------------
// fs.Fs — read-only stubs
// ------------------------------------------------------------

func (f *Fs) Put(ctx context.Context, in io.Reader, src fs.ObjectInfo, options ...fs.OpenOption) (fs.Object, error) {
	return nil, fs.ErrorPermissionDenied
}

func (f *Fs) Mkdir(ctx context.Context, dir string) error {
	return fs.ErrorPermissionDenied
}

func (f *Fs) Rmdir(ctx context.Context, dir string) error {
	return fs.ErrorPermissionDenied
}

// ------------------------------------------------------------
// fs.Object
// ------------------------------------------------------------

func (o *Object) Fs() fs.Info    { return o.fs }
func (o *Object) Remote() string { return o.remote }
func (o *Object) Size() int64    { return o.item.size }
func (o *Object) Storable() bool { return true }

func (o *Object) String() string {
	if o == nil {
		return "<nil>"
	}
	return o.remote
}

func (o *Object) Hash(ctx context.Context, t hash.Type) (string, error) {
	return "", hash.ErrUnsupported
}

func (o *Object) ModTime(ctx context.Context) time.Time {
	return itemModTime(o.item)
}

func (o *Object) SetModTime(ctx context.Context, modTime time.Time) error {
	return fs.ErrorPermissionDenied
}

func (o *Object) MimeType(ctx context.Context) string {
	return fs.MimeTypeFromName(o.item.Name)
}

// Open streams the object from its presigned URL, honouring Range/Seek options.
//
// Presigned CloudFront URLs are short-lived, but a mount can hold an Object far
// longer than that (Finder/VFS caching), so the captured URL may have expired by
// the time the user reads the file. On an auth/not-found status we invalidate the
// listing cache, re-resolve this item to a fresh URL and retry once.
func (o *Object) Open(ctx context.Context, options ...fs.OpenOption) (io.ReadCloser, error) {
	body, status, err := o.get(ctx, o.item.FileURL, options...)
	if err == nil {
		return body, nil
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusNotFound {
		if fresh, ok := o.fs.freshURL(ctx, o.remote); ok && fresh != o.item.FileURL {
			body, _, retryErr := o.get(ctx, fresh, options...)
			if retryErr == nil {
				o.item.FileURL = fresh
				return body, nil
			}
		}
	}
	return nil, err
}

// get issues the ranged GET against url. On an HTTP error it returns the status
// code (0 for transport errors) so the caller can decide whether to re-resolve.
func (o *Object) get(ctx context.Context, url string, options ...fs.OpenOption) (io.ReadCloser, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", userAgent)

	for _, opt := range options {
		switch x := opt.(type) {
		case *fs.RangeOption:
			headerKey, headerVal := x.Header()
			req.Header.Set(headerKey, headerVal)
		case *fs.SeekOption:
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", x.Offset))
		default:
			if opt.Mandatory() {
				fs.Logf(o, "Unsupported mandatory option: %v", opt)
			}
		}
	}

	resp, err := httpClient().Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("opening %s: %w", o.remote, err)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, resp.StatusCode, fmt.Errorf("HTTP %d fetching %s", resp.StatusCode, o.remote)
	}
	return resp.Body, resp.StatusCode, nil
}

// freshURL invalidates the listing cache and re-resolves remote (relative to
// f.root) to its current presigned URL.
func (f *Fs) freshURL(ctx context.Context, remote string) (string, bool) {
	abs := remote
	if f.root != "" {
		abs = f.root + "/" + remote
	}
	f.invalidateCache()
	it, ok, err := f.findByAbsPath(ctx, abs)
	if err != nil || !ok {
		return "", false
	}
	return it.FileURL, true
}

func (o *Object) Update(ctx context.Context, in io.Reader, src fs.ObjectInfo, options ...fs.OpenOption) error {
	return fs.ErrorPermissionDenied
}

func (o *Object) Remove(ctx context.Context) error {
	return fs.ErrorPermissionDenied
}

// ------------------------------------------------------------
// Compile-time interface checks
// ------------------------------------------------------------

var (
	_ fs.Fs        = &Fs{}
	_ fs.Object    = &Object{}
	_ fs.MimeTyper = &Object{}
)
