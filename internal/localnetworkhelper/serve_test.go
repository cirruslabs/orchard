//go:build unix

package localnetworkhelper //nolint:testpackage // The handoff test exercises private IPC messages.

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

const (
	socketRetentionCheck = 50 * time.Millisecond
	writeFailureCase     = "write_failure"
)

func TestServeSocketHandoffCleanup(t *testing.T) {
	for _, name := range []string{"acknowledge", "disconnect", writeFailureCase} {
		t.Run(name, func(t *testing.T) {
			fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
			require.NoError(t, err)
			t.Cleanup(func() {
				for _, fd := range fds {
					if fd >= 0 {
						_ = unix.Close(fd)
					}
				}
			})

			file := os.NewFile(uintptr(fds[0]), "receiver")
			fds[0] = -1
			t.Cleanup(func() { _ = file.Close() })
			connection, err := net.FileConn(file)
			require.NoError(t, err)
			t.Cleanup(func() { _ = connection.Close() })
			require.NoError(t, file.Close())

			receiver, ok := connection.(*net.UnixConn)
			require.True(t, ok)
			require.NoError(t, receiver.SetDeadline(time.Now().Add(helperTestTimeout)))

			finished := make(chan error, 1)
			fd := fds[1]
			fds[1] = -1
			go func() { finished <- Serve(fd) }()
			t.Cleanup(func() {
				_ = receiver.Close()

				select {
				case err := <-finished:
					if name == writeFailureCase {
						require.ErrorContains(t, err, "failed to write to unix socket")
					} else {
						require.NoError(t, err)
					}
				case <-time.After(helperTestTimeout):
					t.Fatal("helper did not stop after IPC closed")
				}
			})

			listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, listener.Close()) })
			require.NoError(t, listener.SetDeadline(time.Now().Add(helperTestTimeout)))

			require.NoError(t, json.NewEncoder(receiver).Encode(socketRequest{
				Token:   "retained",
				Network: "tcp",
				Addr:    listener.Addr().String(),
			}))

			peer, err := listener.AcceptTCP()
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, peer.Close()) })

			data := make([]byte, responseBufferSize)
			oob := make([]byte, unix.CmsgSpace(4))
			n, oobn, flags, _, err := receiver.ReadMsgUnix(data, oob)
			require.NoError(t, err)
			require.Zero(t, flags&unix.MSG_CTRUNC)

			var response socketResponse
			require.NoError(t, json.Unmarshal(data[:n], &response))
			require.Equal(t, "retained", response.Token)
			require.Empty(t, response.Error)

			messages, err := unix.ParseSocketControlMessage(oob[:oobn])
			require.NoError(t, err)
			require.Len(t, messages, 1)

			rights, err := unix.ParseUnixRights(&messages[0])
			require.NoError(t, err)
			require.Len(t, rights, 1)
			require.NoError(t, unix.Close(rights[0]))

			// Only the helper now owns the socket. It must retain it until ACK or IPC loss.
			require.NoError(t, peer.SetReadDeadline(time.Now().Add(socketRetentionCheck)))
			_, err = peer.Read(make([]byte, 1))
			require.ErrorIs(t, err, os.ErrDeadlineExceeded)

			switch name {
			case "acknowledge":
				require.NoError(t, json.NewEncoder(receiver).Encode(map[string]any{
					"token":        "retained",
					"acknowledged": true,
				}))
			case "disconnect":
				require.NoError(t, receiver.Close())
			case writeFailureCase:
				require.NoError(t, receiver.CloseRead())
				require.NoError(t, json.NewEncoder(receiver).Encode(socketRequest{
					Token:   "failed",
					Network: "tcp",
					Addr:    listener.Addr().String(),
				}))

				failedPeer, err := listener.AcceptTCP()
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, failedPeer.Close()) })
			}

			require.NoError(t, peer.SetReadDeadline(time.Now().Add(helperTestTimeout)))
			_, err = peer.Read(make([]byte, 1))
			require.ErrorIs(t, err, io.EOF)
		})
	}
}
