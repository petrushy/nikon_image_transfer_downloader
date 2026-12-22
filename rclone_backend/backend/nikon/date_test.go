package nikon

import (
	"testing"
	"time"
)

func TestShootingDateIsCameraClockTime(t *testing.T) {
	old := time.Local
	defer func() { time.Local = old }()
	for _, offset := range []int{-8 * 3600, 0, 3600, 12 * 3600} {
		time.Local = time.FixedZone("test", offset)
		it := nikonItem{Name: "a.NEF", ShootDate: "2026-12-22T23:30:00.000+00:00"}
		if got := itemModTime(it).Local().Format("2006-01-02 15:04:05"); got != "2026-12-22 23:30:00" {
			t.Errorf("offset %d: mod time %s", offset, got)
		}
		if got := itemRemote(it); got != "2026/12/22/a.NEF" {
			t.Errorf("offset %d: remote %s", offset, got)
		}
	}
}

func TestUploadDateFallbackKeepsInstant(t *testing.T) {
	got := itemModTime(nikonItem{UploadDate: "2026-12-22T10:57:28.988+01:00"})
	if want := time.Date(2026, 12, 22, 9, 57, 28, 988e6, time.UTC); !got.Equal(want) {
		t.Errorf("got %v want %v", got, want)
	}
}
