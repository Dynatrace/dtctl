package goroutine

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGroup_WaitsForEveryGoroutine(t *testing.T) {
	var (
		group Group
		ran   atomic.Int32
	)
	for range 20 {
		group.Go(func() { ran.Add(1) })
	}
	require.NoError(t, group.Wait())
	require.Equal(t, int32(20), ran.Load())
}

func TestGroup_ZeroGoroutines(t *testing.T) {
	var group Group
	require.NoError(t, group.Wait())
}

// A panic on a goroutine of the group reaches the goroutine that waits as an
// error, after every other goroutine has finished, instead of ending the
// process. Wait does not panic itself: the command returns the error, so it
// goes through the command's error handling.
func TestGroup_ReturnsAPanicFromWait(t *testing.T) {
	var (
		group    Group
		finished atomic.Int32
	)
	group.Go(func() { panic("boom") })
	for range 5 {
		group.Go(func() { finished.Add(1) })
	}

	var err error
	require.NotPanics(t, func() { err = group.Wait() })

	require.Equal(t, int32(5), finished.Load(), "Wait must not return before the other goroutines")
	var p *Panic
	require.ErrorAs(t, err, &p)
	require.Equal(t, "boom", p.Value)
	require.Contains(t, string(p.Stack), "goroutine", "the panicking goroutine's stack is kept")
	require.EqualError(t, err, "panic in a goroutine of the command: boom")
	require.NoError(t, p.Unwrap())
}

func TestGroup_KeepsTheFirstOfSeveralPanics(t *testing.T) {
	var group Group
	for range 10 {
		group.Go(func() { panic("boom") })
	}
	require.EqualError(t, group.Wait(), "panic in a goroutine of the command: boom")
}

func TestPanic_UnwrapsAnErrorValue(t *testing.T) {
	cause := errors.New("cause")
	var group Group
	group.Go(func() { panic(cause) })
	require.ErrorIs(t, group.Wait(), cause)
}
