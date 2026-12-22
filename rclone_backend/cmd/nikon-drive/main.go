// Command nikon-drive is a small rclone with only what the Mac app needs.
//
// With --copy-control it also copies new photos to a local folder while mounted.
// It then reads settings from standard input and writes its status to standard
// output, as one line of JSON each. See copy.go.
package main

import (
	"os"

	_ "github.com/rclone/rclone/backend/local" // used by the disk cache and copying
	"github.com/rclone/rclone/cmd"
	_ "github.com/rclone/rclone/cmd/lsf"
	_ "github.com/rclone/rclone/cmd/nfsmount"
	"github.com/rclone/rclone/lib/atexit"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	_ "github.com/sepehy/rclone-nikon-backend/backend/nikon"
)

func main() {
	control := pflag.Bool("copy-control", false, "Copy new photos as told on standard input")
	copies := &copier{source: "nikon:", out: os.Stdout}
	cobra.OnInitialize(func() {
		if *control {
			atexit.Register(copies.stop)
			go copies.control(os.Stdin)
		}
	})
	cmd.Main()
	copies.stop()
}
