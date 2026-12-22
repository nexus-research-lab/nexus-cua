package nexuscua

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestInterruptedExchangeReturnsBeforeDeadline(t *testing.T) {
	for _, phase := range []string{"read", "write"} {
		t.Run(phase, func(t *testing.T) {
			client, server := net.Pipe()
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := exchange(ctx, client, []byte("request"), 64)
				done <- err
			}()
			// Wait for the header so cancellation always races in-flight I/O.
			if err := server.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if phase == "read" {
				if _, err := readFrame(server, 64); err != nil {
					t.Fatal(err)
				}
			} else {
				var header [4]byte
				if _, err := server.Read(header[:]); err != nil {
					t.Fatal(err)
				}
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("got %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("exchange waited on I/O after cancellation")
			}
		})
	}
}
