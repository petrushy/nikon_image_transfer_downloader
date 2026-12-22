package nikon

import (
	"context"
	"time"

	"github.com/rclone/rclone/fs"
)

// Nikon ends a login after 60 minutes without a token refresh, so long-running
// commands such as mount refresh it when idle.
const (
	keepAliveCheck = time.Minute
	keepAliveAfter = 15 * time.Minute // after the 5 minute access token expired
)

// setDefaults fills in the endpoints when the config holds only tokens.
func (o *Options) setDefaults() {
	for _, d := range []struct {
		field *string
		value string
	}{
		{&o.TokenEndpoint, oidcTokenURL},
		{&o.ClientID, oidcClientID},
		{&o.ListURL, apiListURL},
	} {
		if *d.field == "" {
			*d.field = d.value
		}
	}
}

func (f *Fs) startKeepAlive() {
	if f.opt.RefreshToken == "" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.stopKeepAlive = cancel
	go func() {
		// Check often against the wall clock: timers stand still during sleep.
		ticker := time.NewTicker(keepAliveCheck)
		defer ticker.Stop()
		failedToken := ""
		for {
			failedToken = f.keepAlive(ctx, time.Now(), failedToken)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// keepAlive refreshes the login if it has been idle. It returns the refresh
// token if that was refused, so that the same one is not tried again.
func (f *Fs) keepAlive(ctx context.Context, now time.Time, failedToken string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if now.Unix() < f.opt.TokenExpiry+int64(keepAliveAfter.Seconds()) {
		return ""
	}
	if latest, _ := f.m.Get("refresh_token"); failedToken != "" && latest == failedToken {
		return failedToken
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err := refreshAccessToken(ctx, f.m, &f.opt)
	if err == nil {
		return ""
	}
	fs.Errorf(f, "Could not renew the login: %v", err)
	if isLoginExpired(err) {
		return f.opt.RefreshToken
	}
	return "" // probably a network problem: try again
}

// Shutdown stops the background refresh.
func (f *Fs) Shutdown(ctx context.Context) error {
	if f.stopKeepAlive != nil {
		f.stopKeepAlive()
	}
	return nil
}

var _ fs.Shutdowner = (*Fs)(nil)
