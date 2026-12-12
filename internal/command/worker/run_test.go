//go:build unix

package worker //nolint:testpackage // The test verifies the private socket observer.

import (
	"bytes"
	"io"
	"net"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestCallbackReadConn(t *testing.T) {
	local, peer := net.Pipe()
	writes := make(chan error, 1)
	t.Cleanup(func() {
		_ = local.Close()
		_ = peer.Close()
		if err := <-writes; err != nil {
			t.Errorf("peer write: %v", err)
		}
	})

	payload := []byte("private payload must not enter logs")
	go func() {
		_, err := peer.Write(payload)
		_ = peer.Close()
		writes <- err
	}()

	core, logs := observer.New(zap.InfoLevel)
	conn := &callbackReadConn{
		Conn:   local,
		logger: zap.New(core).Sugar(),
	}
	buffer := make([]byte, 64)
	n, err := conn.Read(buffer)
	if err != nil || !bytes.Equal(buffer[:n], payload) {
		t.Fatalf("read returned %d bytes, error %v", n, err)
	}
	if logs.Len() != 0 {
		t.Fatal("successful read emitted an EOF event")
	}

	n, err = conn.Read(buffer)
	if n != 0 || err != io.EOF {
		t.Fatalf("read did not preserve EOF: %d bytes, error %v", n, err)
	}
	entries := logs.All()
	if len(entries) != 1 || entries[0].Message != "port forwarding callback socket read EOF" {
		t.Fatalf("expected one EOF event, got %d", len(entries))
	}
	fields := entries[0].ContextMap()
	if len(fields) != 6 || fields["local"] != "pipe" || fields["remote"] != "pipe" ||
		fields["requested_bytes"] != int64(len(buffer)) || fields["bytes_read"] != int64(0) ||
		fields["bytes_received"] != int64(len(payload)) ||
		fields["error_type"] != "*errors.errorString" {
		t.Fatalf("unexpected EOF metadata fields: %v", fields)
	}
}
