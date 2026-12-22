package main

import (
	"github.com/rclone/rclone/cmd"
	"github.com/rclone/rclone/cmd/mountlib"
	"github.com/rclone/rclone/fs"
	"github.com/spf13/cobra"
)

const defaultVolumeName = "Nikon Image Transfer"

// setDefaultVolumeName makes the mount commands name Nikon volumes
// defaultVolumeName. Other remotes, and an explicit --volname (or
// RCLONE_VOLNAME), are left alone.
func setDefaultVolumeName() {
	for _, c := range cmd.Root.Commands() {
		switch c.Name() {
		case "mount", "mount2", "nfsmount":
			c.PreRun = func(_ *cobra.Command, args []string) {
				if len(args) > 0 {
					mountlib.Opt.VolumeName = volumeName(args[0], mountlib.Opt.VolumeName)
				}
			}
		}
	}
}

// volumeName returns the volume name to use for remote, given the configured one.
func volumeName(remote, configured string) string {
	if configured != "" {
		return configured
	}
	if info, _, _, _, err := fs.ParseRemote(remote); err == nil && info.Name == "nikon" {
		return defaultVolumeName
	}
	return "" // rclone's own default
}
