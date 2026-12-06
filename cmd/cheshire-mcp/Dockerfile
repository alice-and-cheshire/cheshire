# syntax=docker/dockerfile:1
# make image SVC=cheshire-mcp: Cheshire's built-in integrations as separate MCP servers (docs/mcp.md):
#   docker run --rm -i cheshire-mcp serve calc                  # stdio
#   docker run --rm -p 8090:8090 cheshire-mcp serve calc -http :8090
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /cheshire-mcp ./cmd/cheshire-mcp

# distroless/static: CA roots for external APIs; time zones are built into the binary (time/tzdata).
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /cheshire-mcp /cheshire-mcp
EXPOSE 8090
ENTRYPOINT ["/cheshire-mcp"]
