// Nikon Imaging Cloud rclone backend — standalone binary.
package main

import (
	_ "github.com/rclone/rclone/backend/all" // all built-in backends
	"github.com/rclone/rclone/cmd"
	_ "github.com/rclone/rclone/cmd/all"    // all built-in commands
	_ "github.com/rclone/rclone/lib/plugin" // plugin support

	_ "github.com/sepehy/rclone-nikon-backend/backend/nikon" // Nikon backend
)

func main() {
	setDefaultVolumeName()
	cmd.Main()
}
