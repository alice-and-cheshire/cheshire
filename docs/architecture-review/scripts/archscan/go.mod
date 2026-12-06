// A separate module on purpose: the analyzer needs golang.org/x/tools, which the cheshire module
// does not depend on, and `go list ./...` of the main module skips a directory with its own go.mod.
module archscan

go 1.27.4

require golang.org/x/tools v0.52.0

require (
	golang.org/x/mod v0.42.0 // indirect
	golang.org/x/sync v0.24.0 // indirect
)
