#!/bin/sh
# Build rclone-nikon with FUSE mount support via fuse-t (macOS user-space FUSE).
# Requires fuse-t: https://www.fuse-t.org  (brew install fuse-t)
set -e

FUSE_INC=/usr/local/include/fuse/fuse
FUSE_LIB=/usr/local/lib

CGO_CFLAGS="-I${FUSE_INC}" \
CGO_LDFLAGS="-L${FUSE_LIB} -lfuse-t -Wl,-rpath,${FUSE_LIB}" \
  go build -tags cmount -o rclone-nikon .

echo "Built: $(pwd)/rclone-nikon"
