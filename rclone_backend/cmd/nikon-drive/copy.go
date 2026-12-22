package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/accounting"
	"github.com/rclone/rclone/fs/cache"
	"github.com/rclone/rclone/fs/filter"
	fssync "github.com/rclone/rclone/fs/sync"
)

const (
	retryAfter  = time.Minute // after a failed check
	minInterval = time.Minute
)

// settings is one line of JSON on standard input. An empty folder stops copying.
type settings struct {
	Folder   string `json:"folder"`
	Types    string `json:"types"`    // all, raw or jpeg
	Interval int    `json:"interval"` // seconds between checks, 0 to check only once
}

// status is one line of JSON on standard output.
type status struct {
	State   string `json:"state"`             // checking, copying, idle or error
	Done    int64  `json:"done"`              // files copied in this check
	Total   int64  `json:"total"`             // files to copy in this check, so far
	Message string `json:"message,omitempty"` // for error
}

// copier copies new photos to a local folder while the drive is mounted. It runs
// in the same process because only one program may renew a login.
type copier struct {
	source string
	out    io.Writer
	outMu  sync.Mutex

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// control follows the settings until r ends, which also happens if the app dies.
func (c *copier) control(r io.Reader) {
	defer c.stop()
	for lines := bufio.NewScanner(r); lines.Scan(); {
		var s settings
		if err := json.Unmarshal(lines.Bytes(), &s); err != nil {
			fs.Errorf(nil, "Ignoring bad copy settings: %v", err)
			continue
		}
		c.stop()
		if s.Folder != "" {
			c.start(s)
		}
	}
}

func (c *copier) start(s settings) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	c.cancel, c.done = cancel, done
	go func() {
		defer close(done)
		c.run(ctx, s)
	}()
}

// stop returns when copying has ended and unfinished files are removed.
func (c *copier) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel == nil {
		return
	}
	c.cancel()
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
	}
	c.cancel = nil
}

func (c *copier) run(ctx context.Context, s settings) {
	interval := max(time.Duration(s.Interval)*time.Second, minInterval)
	// Check often against the wall clock: timers stand still during sleep.
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		wait := interval
		result := c.copyNew(ctx, s)
		if ctx.Err() != nil {
			return
		}
		if result.State == "error" {
			wait = min(interval, retryAfter)
		}
		c.report(result)
		if s.Interval == 0 {
			return
		}
		next := time.Now().Round(0).Add(wait)
		for time.Now().Round(0).Before(next) {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}
}

// copyNew copies the files that are not in the folder yet. Existing files are
// never replaced, as they may have been edited.
func (c *copier) copyNew(ctx context.Context, s settings) status {
	c.report(status{State: "checking"})
	if message := checkFolder(s.Folder); message != "" {
		return status{State: "error", Message: message}
	}

	ctx, config := fs.AddConfig(ctx)
	config.IgnoreExisting = true
	config.NoUpdateDirModTime = true
	config.Transfers = 3
	rules, err := typeFilter(s.Types)
	if err != nil {
		return status{State: "error", Message: "Unknown file type setting"}
	}
	ctx = filter.ReplaceConfig(ctx, rules)
	ctx = accounting.WithStatsGroup(ctx, "copy")
	stats := accounting.Stats(ctx)
	stats.ResetCounters()

	src, err := cache.Get(ctx, c.source) // the same one as the mount uses
	if err == nil {
		if flush := src.Features().DirCacheFlush; flush != nil {
			flush()
		}
		var dst fs.Fs
		if dst, err = cache.Get(ctx, s.Folder); err == nil {
			stopProgress := c.reportProgress(stats)
			err = fssync.CopyDir(ctx, dst, src, false)
			stopProgress()
		}
	}
	result := status{State: "idle", Done: stats.GetTransfers()}
	if err != nil && ctx.Err() == nil {
		// Do not pass the error on: it can hold a secret download URL.
		result.State = "error"
		switch {
		case errors.Is(err, syscall.ENOSPC):
			result.Message = "The disk is full"
		case result.Done > 0:
			result.Message = "Some photos could not be copied"
		default:
			result.Message = "Could not copy from Nikon Imaging Cloud"
		}
	}
	return result
}

func (c *copier) reportProgress(stats *accounting.StatsInfo) (stop func()) {
	quit, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-quit:
				return
			case <-ticker.C:
			}
			if remote, err := stats.RemoteStats(true); err == nil {
				if total, _ := remote["totalTransfers"].(int64); total > 0 {
					c.report(status{State: "copying", Done: stats.GetTransfers(), Total: total})
				}
			}
		}
	}()
	return func() { close(quit); <-ended }
}

func (c *copier) report(s status) {
	c.outMu.Lock()
	defer c.outMu.Unlock()
	_ = json.NewEncoder(c.out).Encode(s)
}

// checkFolder says what is wrong with the folder, if anything. A missing folder
// is not created: it may be on a disk that is not connected.
func checkFolder(folder string) string {
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return "The folder for copies was not found"
	}
	test, err := os.CreateTemp(folder, ".image-transfer-*")
	if errors.Is(err, syscall.ENOSPC) {
		return "The disk is full"
	} else if err != nil {
		return "Not allowed to write to the folder for copies"
	}
	_ = test.Close()
	_ = os.Remove(test.Name())
	return ""
}

func typeFilter(types string) (*filter.Filter, error) {
	opt := filter.Opt
	opt.IgnoreCase = true
	switch types {
	case "all":
	case "raw":
		opt.IncludeRule = []string{"*.{nef,nrw,raw}"}
	case "jpeg":
		opt.IncludeRule = []string{"*.{jpg,jpeg}"}
	default:
		return nil, errors.New("unknown type")
	}
	return filter.NewFilter(&opt)
}
