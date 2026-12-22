package nikon

import (
	"context"
	"net/http"
	"sync"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/fshttp"
)

// httpClient is used for all requests. Unlike Go's default client it follows
// --timeout, and so gives up on connections that died while the computer slept.
var httpClient = sync.OnceValue(func() *http.Client {
	return newHTTPClient(context.Background())
})

func newHTTPClient(ctx context.Context) *http.Client {
	ctx, config := fs.AddConfig(ctx)
	config.UserAgent = userAgent // rclone would otherwise replace it
	return fshttp.NewClientCustom(ctx, nil)
}
