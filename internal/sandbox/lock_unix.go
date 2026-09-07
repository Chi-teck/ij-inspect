//go:build unix

package sandbox

import (
	"errors"
	"os"
	"syscall"
)

// flock takes an exclusive advisory lock on f, or answers false when another
// process holds one already and block is not set.
//
// flock rather than a lock file whose existence is the lock: the kernel ties it
// to the open file description, so it goes when the file is closed or the
// process ends by any means at all — a crash, an OOM kill, a Ctrl-C the program
// never sees. A run killed mid-inspection therefore leaves nothing for the next
// one to trip over, where a PID file would leave every later run to guess
// whether the process that wrote it is still alive, and to be wrong either way:
// believing a stale one blocks the machine forever, and clearing a live one
// puts two IDEs back on the same sandbox.
//
// EINTR is retried rather than reported. The Go runtime sends SIGURG to preempt
// goroutines whenever it pleases, and a blocking flock cut short by one would
// otherwise surface as a sandbox that could not be prepared on a machine where
// nothing is wrong.
func flock(f *os.File, block bool) (bool, error) {
	how := syscall.LOCK_EX
	if !block {
		how |= syscall.LOCK_NB
	}
	for {
		switch err := syscall.Flock(int(f.Fd()), how); {
		case err == nil:
			return true, nil
		case errors.Is(err, syscall.EWOULDBLOCK):
			// Only ever LOCK_NB's answer: someone else has the sandbox.
			return false, nil
		case errors.Is(err, syscall.EINTR):
		default:
			return false, err
		}
	}
}
