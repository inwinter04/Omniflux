package httpx

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/inwinter04/omniflux/internal/dataplane"
)

// GracefulShutdown 先摘除 readiness，再为在途请求保留排空窗口；超时后取消流并等待其定稿。
func GracefulShutdown(ctx context.Context, server *http.Server, draining *atomic.Bool, stopRequests context.CancelFunc, streams *dataplane.StreamTracker) error {
	if draining != nil {
		draining.Store(true)
	}
	shutdownErr := server.Shutdown(ctx)
	if shutdownErr == nil {
		return nil
	}
	if stopRequests != nil {
		stopRequests()
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	waitErr := streams.Wait(waitCtx)
	closeErr := server.Close()
	return errors.Join(shutdownErr, waitErr, closeErr)
}
