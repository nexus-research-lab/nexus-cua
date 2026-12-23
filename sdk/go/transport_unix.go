//go:build unix

package nexuscua

import (
	"context"
	"net"
)

func (transport nativeTransport) RoundTrip(ctx context.Context, request []byte, limit uint32) ([]byte, error) {
	connection, err := (&net.Dialer{}).DialContext(ctx, "unix", transport.endpoint)
	if err != nil {
		return nil, err
	}
	return exchange(ctx, connection, request, limit)
}
