//nolint:testpackage // Exercise the copy-completion boundary deterministically.
package proxy

import (
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

type copyCloseFunc func() error

func (closeFunc copyCloseFunc) Close() error { return closeFunc() }

func TestFinishCopiesPreservesPublishedFailure(t *testing.T) {
	for _, failure := range []error{
		io.EOF,
		fmt.Errorf("write failed: %w", io.EOF),
		net.ErrClosed,
		fmt.Errorf("write failed: %w", net.ErrClosed),
		errors.New("write failed: use of closed network connection"),
	} {
		t.Run(failure.Error(), func(t *testing.T) {
			remaining := make(chan error, 1)
			remaining <- failure
			closes := 0
			closePeer := copyCloseFunc(func() error {
				closes++
				return io.EOF
			})
			require.ErrorIs(t, finishCopies(nil, remaining, closePeer, closePeer), failure)
			require.Equal(t, 2, closes)
		})
	}
}

func TestFinishCopiesFiltersInterruptedFailure(t *testing.T) {
	remaining := make(chan error, 1)
	first := copyCloseFunc(func() error {
		remaining <- io.EOF
		return io.EOF
	})
	second := copyCloseFunc(func() error { return nil })
	require.NoError(t, finishCopies(nil, remaining, first, second))
}
