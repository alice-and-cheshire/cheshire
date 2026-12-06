// web/ is the UI (npm), not Go. This empty module keeps the Go packages that npm
// dependencies ship inside node_modules (flatted, via eslint) out of `./...` in the
// cheshire module: go vet, go test, golangci-lint and archmetrics.
module github.com/alice-and-cheshire/cheshire/web

go 1.27
