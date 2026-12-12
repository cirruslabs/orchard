//go:build unix

package localnetworkhelper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/puzpuzpuz/xsync/v4"
	"golang.org/x/sys/unix"
)

type helper struct {
	err             atomic.Pointer[error]
	acknowledgments *xsync.Map[string, chan struct{}]
}

// Serve implements a privileged component of the macOS "Local Network" permission helper.
//
// It listens for net.Dial requests, performs the dialing and sends the results back.
func Serve(fd int) error {
	helper := &helper{
		acknowledgments: xsync.NewMap[string, chan struct{}](),
	}

	// Convert our end of the socketpair(2) to a *unix.Conn
	file := os.NewFile(uintptr(fd), "")

	conn, err := net.FileConn(file)
	if err != nil {
		return err
	}

	// We can safely close the fd now as it was dup(2)'ed by the net.FileConn
	if err := file.Close(); err != nil {
		return err
	}

	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return fmt.Errorf("expected *net.UnixConn, got %T", conn)
	}

	ctx, cancel := context.WithCancel(context.Background())
	var handlers sync.WaitGroup
	defer func() {
		cancel()
		_ = unixConn.Close()
		handlers.Wait()
	}()

	// A request can span multiple reads from the stream socket.
	decoder := json.NewDecoder(unixConn)

	for {
		// Check for global local network helper error first
		if err := helper.err.Load(); err != nil {
			return *err
		}

		var request socketRequest
		if err := decoder.Decode(&request); err != nil {
			if helperErr := helper.err.Load(); helperErr != nil {
				return *helperErr
			}

			if errors.Is(err, io.EOF) {
				return nil
			}

			return fmt.Errorf("failed to unmarshal privileged socket request: %w", err)
		}

		if request.Acknowledged {
			acknowledged, ok := helper.acknowledgments.LoadAndDelete(request.Token)
			if !ok {
				return fmt.Errorf("got acknowledgment for a non-existent request %q", request.Token)
			}

			close(acknowledged)

			continue
		}

		// Handle request concurrently
		handlers.Go(func() {
			if err := helper.handleRequest(ctx, unixConn, request); err != nil {
				helper.err.CompareAndSwap(nil, &err)
				_ = unixConn.Close()
			}
		})
	}
}

func (helper *helper) handleRequest(
	ctx context.Context,
	unixConn *net.UnixConn,
	privilegedSocketRequest socketRequest,
) error {
	privilegedSocketResponse := socketResponse{
		Token: privilegedSocketRequest.Token,
	}

	var oob []byte

	netConn, err := (&net.Dialer{}).DialContext(
		ctx,
		privilegedSocketRequest.Network,
		privilegedSocketRequest.Addr,
	)
	if err != nil {
		privilegedSocketResponse.Error = err.Error()
	}

	if netConn != nil {
		defer netConn.Close()

		var syscallConn syscall.RawConn

		switch typedNetConn := netConn.(type) {
		case *net.TCPConn:
			syscallConn, err = typedNetConn.SyscallConn()
		case *net.UDPConn:
			syscallConn, err = typedNetConn.SyscallConn()
		default:
			err = fmt.Errorf("unsupported net.Conn type: %T", netConn)
		}
		if err != nil {
			privilegedSocketResponse.Error = err.Error()
		}

		if syscallConn != nil {
			if err := syscallConn.Control(func(fd uintptr) {
				oob = unix.UnixRights(int(fd))
			}); err != nil {
				privilegedSocketResponse.Error = err.Error()
			}
		}
	}

	privilegedSocketResponseJSONBytes, err := json.Marshal(privilegedSocketResponse)
	if err != nil {
		return fmt.Errorf("failed to marshal privileged socket response: %w", err)
	}

	var acknowledged chan struct{}
	if privilegedSocketResponse.Error == "" {
		acknowledged = make(chan struct{})
		helper.acknowledgments.Store(privilegedSocketRequest.Token, acknowledged)
		defer helper.acknowledgments.Delete(privilegedSocketRequest.Token)
	}

	_, _, err = unixConn.WriteMsgUnix(privilegedSocketResponseJSONBytes, oob, nil)
	if err != nil {
		return fmt.Errorf("failed to write to unix socket: %w", err)
	}

	if acknowledged != nil {
		// macOS can invalidate a queued socket if its sender closes it before recvmsg.
		select {
		case <-acknowledged:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	return nil
}
