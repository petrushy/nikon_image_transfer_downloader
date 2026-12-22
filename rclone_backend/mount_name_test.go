package main

import "testing"

func TestVolumeName(t *testing.T) {
	for _, tc := range []struct{ remote, configured, want string }{
		{":nikon:", "", defaultVolumeName},
		{":nikon:2026/12", "", defaultVolumeName},
		{":nikon:", "My Photos", "My Photos"},
		{"/tmp", "", ""},
		{":memory:", "", ""},
	} {
		if got := volumeName(tc.remote, tc.configured); got != tc.want {
			t.Errorf("volumeName(%q, %q) = %q, want %q", tc.remote, tc.configured, got, tc.want)
		}
	}
}
