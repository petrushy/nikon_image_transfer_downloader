# Image Transfer for Nikon for Mac

A small menu bar app that shows your photos in Nikon Imaging Cloud as a read-only
drive in Finder, and can copy new ones to your Mac automatically. It needs macOS 13 or later, but not FUSE, Chrome or the command line.

> Early version. Unofficial, and not affiliated with or endorsed by Nikon.

## Use

1. Open the app. A camera icon appears in the menu bar, and a window opens with
   Nikon's login page.
2. Log in. The window closes and the drive opens in Finder, as the folder
   `Image Transfer for Nikon` in your home folder.
3. Copy the photos you want to keep, or [let the app do it](#copy-new-photos-automatically).
   Nikon deletes them after about 30 days.

The menu has Connect, Disconnect, Open in Finder, Sync Now, Log In and Settings. While connected, it also
shows how many files are on the drive. Next time, the app
connects by itself if the login is still valid.

**Staying logged in:** Nikon ends a login after 60 minutes without renewal. The app
renews it about every 20 minutes while connected. After quitting the app, or after the
Mac sleeps for more than an hour, expect to log in again.

## Copy new photos automatically

Choose **Settings…** in the menu and turn on "Copy new photos automatically".

| Setting | Default |
|---------|---------|
| Copy to | `Pictures/Image Transfer for Nikon` in your home folder |
| Files | All (or RAW only, JPEG only) |
| Check every | 5 minutes |

**Sync Now** in the menu copies new photos right away. It uses the same settings, and also
works while automatic copying is off.

- Photos are sorted into folders by date: `YYYY/MM/DD`.
- Files that are already there are never replaced, so your edits are safe.
- A photo you delete, move or rename is copied again while it is in the cloud.
- If the folder is missing, for example on a disk that is not connected, nothing is
  copied. The app tries again every minute.
- Copying only runs while the app is connected. If the login has ended, the menu bar
  shows a warning triangle: log in again and copying continues.

## Build

Needs Xcode (or its command line tools) and [Go](https://go.dev/dl/) 1.26 or later.

```sh
./build.sh
open "build/Image Transfer for Nikon.app"
```

That build is for your own Mac. To make one that others can open, use a
"Developer ID Application" certificate and notarize it:

```sh
xcrun notarytool store-credentials nikon-notary    # once
SIGN_IDENTITY="Developer ID Application: NAME (TEAMID)" \
  NOTARY_PROFILE=nikon-notary ./build.sh
```

The icon is drawn by `Icon/make_icon.swift`. After changing it, run `Icon/make_icon.sh`.

The app is built for the type of Mac you build it on (Apple Silicon or Intel).

## How it works

| File | Responsibility |
|------|----------------|
| `App.swift` | Menu, start and quit |
| `LoginWindow.swift` | Shows Nikon's login page and picks up the tokens the page receives |
| `Login.swift` | Stores the tokens |
| `Drive.swift` | Starts and stops the helper that mounts the drive |
| `Copies.swift` | Settings and status of automatic copying |
| `SettingsWindow.swift` | The settings window |

The helper, `nikon-drive`, is a small rclone with the backend from
[`../rclone_backend`](../rclone_backend/README.md). It mounts with rclone's `nfsmount`,
which uses the NFS support built into macOS. All knowledge of Nikon's API is in the
backend, not in the app.

Automatic copying also runs in the helper, because only one program may renew a login.
The app sends it the settings on standard input and reads its status from standard
output, as JSON lines (see `../rclone_backend/cmd/nikon-drive/copy.go`).

The app never sees your password. The tokens are kept unencrypted, readable only by
your user, in `~/Library/Application Support/Image Transfer for Nikon/rclone.conf`. This
login is separate from the ones the command line tools use.
