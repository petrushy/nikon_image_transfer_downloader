# Guide for coding agents

Two independent, read-only tools for getting photos out of Nikon Imaging Cloud,
and a Mac app on top of the Go one. The two tools share **no code**, only the API described in `specification/specification.md`.

| Path | What |
|------|------|
| `src/nikon_downloader/` | Python CLI, sync service and UI (`nikon-downloader`) |
| `rclone_backend/` | Go rclone backend, built as `rclone-nikon` |
| `macos_app/` | Swift menu bar app; bundles `rclone_backend/cmd/nikon-drive` |
| `specification/openapi.yaml` | Formal description of the API, used by the tests |
| `specification/specification.md` | Reverse-engineered API and behaviour of both tools |

## Commands

```sh
# Python (repo root)
uv sync
uv run nikon-downloader --help
uv run pytest           # offline
uv run pytest --live    # also checks the real API; read-only

# Go (in rclone_backend/)
go test -count=1 ./...   # -count=1: Go does not notice changes to openapi.yaml
go vet . ./backend/nikon
./build.sh            # macOS with mount support; needs fuse-t

# Mac app (in macos_app/); needs no FUSE
./build.sh
```

The Python tests only cover the API contract, so also check other Python changes
with `list` and `download --dest <temporary folder>`.

## Rules

- **Read-only.** Never add upload, modify or delete calls to Nikon.
- **An API change usually affects both tools.** Update `specification/openapi.yaml`
  first (tests in both languages read it), then fix both tools.
- **Never commit or print secrets**: tokens, `.env/`, `.state/`,
  `~/.nikon_transfer/`, or `rclone config dump` output. Presigned
  `original_file_url` values are secret too.
- **Do not commit the `rclone-nikon` binary.**
- **No fixes that require users to edit system files.**
- **Keep Nikon API code out of the Mac app.** It belongs in the Go backend.
- **Never replace existing files** when copying automatically: they may be edited.
- Keep the READMEs in step with commands, options and defaults.

## API pitfalls

- `offset` is a 1-based item offset, and `limit` is at most 20.
- `upload_source_id_list` is required; without it: HTTP 400, `E01_9001`.
  Saved logins may hold an older request body, so add new required fields when
  sending, not only at login.
- `shooting_date` is the camera's clock time mislabelled as UTC. Ignore the
  offset. `upload_date` has a correct offset.
- The list has no file sizes; the Go backend gets them with `HEAD`.
- Refresh tokens rotate: always save the new one, and never refresh the same
  login from two places.
- A login ends after 60 minutes without a token refresh. The app reacts to
  `config reconnect` in the helper's error output, so keep that text for expired
  logins only.
- Access tokens last about 5 minutes; presigned URLs are short-lived as well.
