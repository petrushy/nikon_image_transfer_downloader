# rclone Nikon Imaging Cloud backend

A read-only [rclone](https://rclone.org) backend for **Nikon Imaging Cloud**,
built as a standalone `rclone-nikon` binary. It lets you list, download and
**mount** your camera's cloud transfers as a normal folder.

It is independent of the Python downloader in the
[repository root](../README.md) and has its own login.

## Quick start (macOS)

You need [Go](https://go.dev/dl/) 1.26 or later, Google Chrome (for the login) and
[fuse-t](https://www.fuse-t.org) (for mounting).

```sh
brew install go
brew install --cask fuse-t
git clone https://github.com/petrushy/nikon_image_transfer_downloader.git
cd nikon_image_transfer_downloader/rclone_backend

./build.sh                                    # 1. build ./rclone-nikon
./rclone-nikon config create mynikon nikon    # 2. log in, in the Chrome window that opens
./rclone-nikon lsl mynikon:                   # 3. check that your photos are listed

mkdir -p ~/NikonCloud                         # 4. open the cloud as a folder
./rclone-nikon mount mynikon: ~/NikonCloud \
  --read-only --dir-cache-time 1m --vfs-cache-mode full
```

The mount runs until you press Ctrl-C. `mynikon` is a name you choose. Nikon deletes
photos after about 30 days, so copy the ones you want to keep.

### Linux

The plain build includes mounting, which needs `fuse3` at run time. This has not been
tested with this backend.

```sh
go build -o rclone-nikon .
```

## Use

```sh
./rclone-nikon lsf  mynikon:                    # list the date tree
./rclone-nikon lsl  mynikon:2026/07/04/         # list with sizes
./rclone-nikon copy mynikon:2026/07/04/ ./out/  # download a day
./rclone-nikon config reconnect mynikon:        # log in again
```

Use `rclone-nikon`, not a regular `rclone`, which does not include this backend. Both
read the same rclone config file, so your other remotes work here too.

### Mount options

- **Keep `--vfs-cache-mode full`.** macOS reads files out of order, and without the
  disk cache each jump opens a new connection to Nikon. Copying one 28 MB photo took
  102 s with `minimal` and 8 s with `full`. The cache is cleaned up automatically.
- **Login:** Nikon ends a login after 60 minutes without renewal. While mounted, the
  backend renews it about every 20 minutes. If the Mac sleeps for longer than an hour,
  you will probably have to log in again.
- **New photos** can take a few minutes to appear. The backend caches its listing for
  5 minutes (`cache_ttl_s`), on top of `--dir-cache-time`.

The volume is named "Nikon Image Transfer"; use `--volname` to change it.

With fuse-t, Finder's sidebar shows `fuse-t` rather than the volume name. To change
that too, use fuse-t's SMB mode, which accepts a custom name (no spaces). These
options are specific to fuse-t and do not work with macFUSE:

```sh
  -o backend=smb -o location=Nikon-Image-Transfer
```

## Troubleshooting

| Problem | What to do |
|---------|------------|
| `invalid_grant` or "Token is not active" | The login has expired. Run `./rclone-nikon config reconnect mynikon:` |
| No photos listed | Check [Nikon's site](https://imagingcloud.nikon.com/transfer/list/). They may still be on the camera, or have expired. |
| `HTTP 400` with an `error_code` | Nikon has probably changed the API. Update and rebuild; if it persists, open an issue with the error code. |
| Reading photos is very slow | Mount with `--vfs-cache-mode full`. |

## How it works

- **Login** — `rclone config` opens a real Chrome window (via chromedp). You log
  in to Nikon Imaging Cloud; the backend captures the OIDC `access_token`,
  `refresh_token`, token endpoint and `client_id`, plus a sample
  `/bff/transfer/list` request (URL, headers, body) to replay.
- **Listing** — the `/bff/transfer/list` API is replayed with paging. Items are
  presented as a virtual `YYYY/MM/DD/<name>` tree based on each photo's shooting
  (or upload) date.
- **File sizes** — the list API does **not** return file sizes, so the backend
  issues a concurrent `HEAD` against each presigned `original_file_url` to learn
  the real `Content-Length`. Unknown sizes fall back to `-1` (streamed).
- **Downloads** — files stream directly from Nikon's presigned CloudFront URLs,
  with HTTP Range support (so `mount` random-access reads work).
- **Token refresh** — the access token is refreshed silently via the captured
  OIDC endpoint. When the refresh token itself expires, re-run
  `rclone config reconnect`.

The listing is cached for `cache_ttl_s` seconds (default 300) to avoid re-fetching
and re-HEADing on every operation.

Config keys (all set automatically by `config`; see `backend/nikon/nikon.go`):
`access_token`, `refresh_token`, `token_endpoint`, `client_id`, `list_url`,
`list_headers`, `list_body`, `token_expiry`, `cache_ttl_s`.

## Tests

```sh
go test -count=1 ./...   # -count=1: Go does not notice changes to openapi.yaml
```

## Developer guide

### Layout

| File | Responsibility |
|------|----------------|
| `rclone.go` | `main` — a normal rclone binary that blank-imports the Nikon backend so `fs.Register` runs. |
| `mount_name.go` | Default volume name for mounted Nikon remotes. |
| `backend/nikon/nikon.go` | The backend proper: option/registration, the `fs.Fs` and `fs.Object` implementations, listing, the virtual date tree, sizing, downloads. |
| `backend/nikon/auth.go` | Browser login (chromedp), token/session capture, and OIDC refresh. |
| `backend/nikon/keepalive.go` | Renews the login while idle, and defaults for a config with only tokens. |
| `cmd/nikon-drive/` | Small rclone for the [Mac app](../macos_app/README.md), with only the Nikon backend and `nfsmount`. |
| `backend/nikon/*_test.go` | Unit tests (header sanitising, capture-state readiness, HEAD sizing). |

The module path is `github.com/sepehy/rclone-nikon-backend`; the backend imports
`github.com/rclone/rclone/fs` and friends and is pinned via `go.mod`.

### What rclone requires of the backend

The backend implements rclone's core interfaces (compile-time checks live at the
bottom of `nikon.go`):

- **`fs.Fs`** — `Name`, `Root`, `String`, `Precision`, `Hashes`, `Features`,
  `List`, `NewObject`, plus read-only stubs (`Put`/`Mkdir`/`Rmdir` return
  `fs.ErrorPermissionDenied`).
- **`fs.Object`** — `Remote`, `Size`, `ModTime`, `Hash`, `Storable`, `Open`, and
  read-only stubs (`Update`/`Remove`/`SetModTime`).
- **`fs.MimeTyper`** — `MimeType` from the filename.

Two conventions are easy to miss and were the cause of real bugs:

1. **`NewFs` must return `fs.ErrorIsFile`** when the remote path points at a file
   rather than a directory, after re-rooting the `Fs` at the parent. Without it,
   `copy remote:a/b/file.NEF dest/` finds "nothing to transfer". See
   `findByAbsPath` + the check at the end of `NewFs`.
2. **`Object.Size()` may return `-1`** to mean "unknown length"; rclone will then
   stream the whole body. We prefer real sizes (below) but `-1` is the safe
   fallback.

### Data flow

```
config ──> BrowserCapture (chromedp) ──> capturedAuth ──> saveAuth (configmap)
                                                              │
NewFs ──> fetchItems ──> ensureToken ──> refreshAccessToken (if near expiry)
             │                                    (POST OIDC token endpoint)
             ├─ fetchAllItems: POST /bff/transfer/list, page by offset (+=20)
             └─ populateSizes: concurrent HEAD original_file_url  (Content-Length)
                     │
List/NewObject ──> synthesize YYYY/MM/DD tree from shooting_date
Object.Open ──> GET original_file_url (Range/Seek honoured for mount)
```

`fetchItems` caches the full item list (with sizes) for `cache_ttl_s` seconds
under `f.mu`, doing network I/O with the lock released.

### Auth capture (auth.go)

Nikon's realm/`client_id` are loaded at runtime and login sits behind a branded
Keycloak gateway, so we don't replicate the OIDC dance — we drive a real Chrome
window and observe it:

- `captureTokensJS` is injected **before page scripts** (`AddScriptToEvaluateOnNewDocument`).
  It wraps `fetch`/`XMLHttpRequest` and stashes any `openid-connect/token`
  response into `window.name` (survives cross-origin redirects back from the
  account domain).
- `extractTokensJS` is polled from Go; it scans `localStorage`/`sessionStorage`
  (and the `window.name` stash) for any object holding both `access_token` and
  `refresh_token`.
- In parallel, chromedp's `network` events capture the live `/bff/transfer/list`
  request (URL + headers + body) and the `access_token` header, so we can replay
  the exact request the web app makes.

Capture is "done" once both an access token and a refresh token are known
(`readyLocked`). Everything needed for unattended refresh — `token_endpoint`,
`client_id`, `refresh_token` — is persisted via `saveAuth`.

**Refresh tokens rotate**: `refreshAccessToken` writes the new `refresh_token`
back to the configmap on every refresh. When the refresh token itself expires
(SSO session max lifespan), the API returns `invalid_grant` and the user must
`config reconnect`.

### File sizes (important)

The `/bff/transfer/list` response has **no size field**. `populateSizes` issues a
bounded-concurrency (`sizeWorkers = 16`) `HEAD` against each presigned
`original_file_url` to read `Content-Length`; the presigned CloudFront URLs
support `HEAD` and `Accept-Ranges: bytes`. Failures leave `size = -1`.
Known sizes are reused when the listing is refreshed, so only new images need a `HEAD`.

### Adding features

- **New request filters** (camera/type/date): merge into the base body in
  `fetchPage` (it already overrides `offset`/`limit`). The base body is whatever
  was captured during login (`list_body`).
- **Hashes**: none are available from the API, so `Hashes()` is `hash.None`. Do
  not fake one.
- **Write support** is intentionally absent (cloud is a temporary transfer
  buffer, download-only per the spec). Keep the stubs returning
  `fs.ErrorPermissionDenied`.

### Debugging

- `-vv` enables `fs.Debugf` output (e.g. token-refresh lines).
- To inspect the raw API, replay the request with the stored `access_token`
  header against `https://api.user.cwp.imagingcloud.nikon.com/bff/transfer/list`.
- Presigned URLs are short-lived; the item cache (`cache_ttl_s`) must stay well
  inside their validity window (they refresh on every list fetch).

### Updating rclone

Bump `github.com/rclone/rclone` in `go.mod`, `go mod tidy`, and re-run the
compile-time interface checks (`go build`) — rclone occasionally changes the
`fs.Fs`/`fs.Object` method sets.
