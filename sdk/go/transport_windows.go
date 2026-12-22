//go:build windows

package nexuscua

import (
	"context"
	"time"

	"github.com/Microsoft/go-winio"
)

func (transport nativeTransport) RoundTrip(ctx context.Context, request []byte, limit uint32) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	connection, err := winio.DialPipeContext(ctx, transport.endpoint)
	if err != nil {
		return nil, err
	}
	return exchange(ctx, connection, request, limit)
}
