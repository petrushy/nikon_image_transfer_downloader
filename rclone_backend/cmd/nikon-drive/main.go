// Command nikon-drive is a small rclone with only what the Mac app needs.
package main

import (
	_ "github.com/rclone/rclone/backend/local" // used by the disk cache
	"github.com/rclone/rclone/cmd"
	_ "github.com/rclone/rclone/cmd/lsf"
	_ "github.com/rclone/rclone/cmd/nfsmount"

	_ "github.com/sepehy/rclone-nikon-backend/backend/nikon"
)

func main() {
	cmd.Main()
}
