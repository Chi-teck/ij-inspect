module github.com/Chi-teck/ij-inspect

// The floor, not the newest release: this line is what `go install` enforces,
// and anyone running GOTOOLCHAIN=local on an older-but-sufficient Go is turned
// away by every version above it. 1.25.0 is what the module graph already
// demands — golang.org/x/term and golang.org/x/sys declare go 1.25.0, so
// `go mod tidy` writes this exact string, patch component included. Our own
// code needs far less: 1.21 for the min/max builtins, 1.24 for testing.T.Chdir
// in the tests. Raise this only when something here stops compiling below it.
go 1.25.0

require (
	github.com/bmatcuk/doublestar/v4 v4.10.0
	github.com/mattn/go-runewidth v0.0.29
	github.com/spf13/pflag v1.0.10
	go.yaml.in/yaml/v3 v3.0.5
	golang.org/x/term v0.45.0
)

require (
	github.com/clipperhouse/uax29/v2 v2.2.0 // indirect
	golang.org/x/sys v0.47.0 // indirect
)
