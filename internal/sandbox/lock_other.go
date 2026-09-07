//go:build !unix

package sandbox

import "os"

// ij-inspect is Linux-only — it shells out to bin/inspect.sh, copies settings
// with cp -a and looks for installations under /opt — but CI cross-compiles
// every package for Windows and macOS, which is how a unix-only import that has
// strayed out of a guarded file gets caught. macOS satisfies the unix build
// tag and gets the real flock; Windows has no such call, and gets this. It is
// never reached: nothing on Windows gets as far as preparing a sandbox, because
// no IDE is ever discovered to prepare one for. Answering "the lock is yours"
// is the only answer that keeps that path compiling without inventing a
// Windows locking scheme no run will ever exercise.
func flock(*os.File, bool) (bool, error) { return true, nil }
