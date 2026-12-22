#!/bin/sh
# Build "Image Transfer for Nikon.app" in macos_app/build.
#
#   ./build.sh                                        for this Mac only
#   SIGN_IDENTITY="Developer ID Application: …" ./build.sh   signed for others
#   … NOTARY_PROFILE=name ./build.sh                  also notarized
#
# Create the notary profile once with: xcrun notarytool store-credentials name
set -e
cd "$(dirname "$0")"
APP="build/Image Transfer for Nikon.app"
SIGN_IDENTITY="${SIGN_IDENTITY:--}"

swift build -c release
rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
cp Icon/AppIcon.icns "$APP/Contents/Resources/"
cp Info.plist "$APP/Contents/"
cp "$(swift build -c release --show-bin-path)/ImageTransferForNikon" "$APP/Contents/MacOS/"
OUT="$PWD/$APP/Contents/MacOS/nikon-drive"
(cd ../rclone_backend && go build -trimpath -ldflags "-s -w" -o "$OUT" ./cmd/nikon-drive)

if [ "$SIGN_IDENTITY" = "-" ]; then TIMESTAMP=--timestamp=none; else TIMESTAMP=--timestamp; fi
# Full path, because conda installs another program called codesign.
/usr/bin/codesign --force --options runtime $TIMESTAMP --sign "$SIGN_IDENTITY" "$OUT"
/usr/bin/codesign --force --options runtime $TIMESTAMP --sign "$SIGN_IDENTITY" "$APP"
/usr/bin/codesign --verify --strict --deep "$APP"

if [ -n "$NOTARY_PROFILE" ]; then
  ditto -c -k --keepParent "$APP" build/upload.zip
  xcrun notarytool submit build/upload.zip --keychain-profile "$NOTARY_PROFILE" --wait
  xcrun stapler staple "$APP"
  rm build/upload.zip
fi
echo "Built: $PWD/$APP"
