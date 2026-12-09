package proxy

import (
	"errors"
	"io"
	"net"
	"strings"
)

// halfCloseConnection can stop writing without interrupting concurrent reads.
type halfCloseConnection interface {
	net.Conn
	CloseWrite() error
}

// Connections copies bytes in both directions. When both connections support
// write-side shutdown, EOF is propagated independently in each direction.
// Other connection pairs retain the historical close-on-first-completion behavior.
func Connections(left io.ReadWriteCloser, right io.ReadWriteCloser) (finalErr error) {
	if left, ok := left.(halfCloseConnection); ok {
		if right, ok := right.(halfCloseConnection); ok {
			return connectionsWithHalfClose(left, right)
		}
	}

	leftErrCh := make(chan error, 1)
	rightErrCh := make(chan error, 1)

	go func() {
		_, err := io.Copy(left, right)
		rightErrCh <- err
	}()

	go func() {
		_, err := io.Copy(right, left)
		leftErrCh <- err
	}()

	// Keep the existing close-on-first-completion policy and close order.
	select {
	case err := <-rightErrCh:
		return finishCopies(err, leftErrCh, left, right)
	case err := <-leftErrCh:
		return finishCopies(err, rightErrCh, right, left)
	}
}

// finishCopies records results published before teardown as transfer results.
// Only results still outstanding at the shutdown boundary use cleanup filtering.
func finishCopies(firstErr error, remaining <-chan error, first, second io.Closer) error {
	var finalErr error
	// The first completed copy has not been interrupted by our shutdown.
	// Preserve its I/O error, including EOF or a closed-connection error
	// returned by a destination Write with bytes still outstanding.
	recordPrimaryErr := func(newErr error) {
		if newErr != nil && finalErr == nil {
			finalErr = newErr
		}
	}
	// An SSH channel can return EOF on normal Close. Closing either
	// connection can also interrupt the other copy's Read or Write.
	recordShutdownErr := func(newErr error) {
		if newErr == nil || errors.Is(newErr, io.EOF) || errors.Is(newErr, net.ErrClosed) ||
			strings.Contains(newErr.Error(), "use of closed network connection") {
			return
		}
		if finalErr == nil {
			finalErr = newErr
		}
	}

	recordPrimaryErr(firstErr)
	// Both buffered copy results may be ready when the first is selected.
	// A ready result cannot have been caused by our subsequent Close calls.
	select {
	case err := <-remaining:
		recordPrimaryErr(err)
		remaining = nil
	default:
	}

	// Close both endpoints: the remaining copy may be blocked in Write.
	recordShutdownErr(first.Close())
	recordShutdownErr(second.Close())
	if remaining != nil {
		recordShutdownErr(<-remaining)
	}
	return finalErr
}

// connectionsWithHalfClose keeps the reverse direction open after a clean EOF.
func connectionsWithHalfClose(left, right halfCloseConnection) error {
	//nolint:mnd // one result from each copy direction
	results := make(chan error, 2)

	copyHalf := func(destination, source halfCloseConnection) {
		_, err := io.Copy(destination, source)
		if err == nil {
			err = destination.CloseWrite()
		}

		results <- err
	}

	closeBoth := func() {
		_ = left.Close()
		_ = right.Close()
	}

	meaningfulError := func(err error) error {
		if err == nil ||
			errors.Is(err, net.ErrClosed) ||
			strings.Contains(err.Error(), "use of closed network connection") {
			return nil
		}

		return err
	}

	go copyHalf(right, left)
	go copyHalf(left, right)

	firstErr := <-results
	if firstErr != nil {
		// An I/O or CloseWrite failure must unblock both copy operations.
		closeBoth()
	}

	secondErr := <-results
	closeBoth()

	if err := meaningfulError(firstErr); err != nil {
		return err
	}

	return meaningfulError(secondErr)
}
