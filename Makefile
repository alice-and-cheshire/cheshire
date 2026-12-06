# Cheshire monorepo. See docs/design.md §8.

# Your own image registry: make image REGISTRY=registry.example.lan
REGISTRY  ?=
IMAGE_TAG ?= $(shell date +%Y%m%d)
SVC       ?= cheshire-hub

.PHONY: test
test:
	go vet ./...
	go test -race ./...

# Layer rules (depguard in .golangci.yml, docs/architecture-review/boundaries.md).
GOLANGCI_LINT ?= golangci-lint
.PHONY: lint
lint:
	$(GOLANGCI_LINT) run ./...

# Architecture metrics and their threshold (docs/architecture-review, scripts/archscan/gate.json);
# fails if the threshold is broken. SKIP_AST_METRICS=1 skips the slowest tool.
.PHONY: archmetrics
archmetrics:
	docs/architecture-review/scripts/archmetrics.sh

# The same on linux: FIFOs and the processes of the Spotify bridge behave differently on a Mac, and the hub lives
# on linux. Module cache from the host.
.PHONY: test-linux
test-linux:
	docker run --rm -v $(CURDIR):/src -v $(shell go env GOMODCACHE):/go/pkg/mod -w /src \
	  -e GOFLAGS=-buildvcs=false golang:1.27 sh -c 'go test -race ./internal/hub/... ./internal/agent/... ./internal/station/... ./cmd/cheshired/...'

# Build + push a server image: make image REGISTRY=registry.example.lan SVC=cheshire-hub [IMAGE_TAG=20261024-2]
# linux/amd64 (k8s nodes), buildkit's registry exporter instead of `docker push` (the daemon push
# hangs on the manifest for large images), --provenance=false so the old
# registry gets a plain single-image manifest. IMAGE_TAG defaults to today's
# date; pass one for a second release on the same day, since a Deployment
# pinned to an existing tag never pulls it again.
.PHONY: image
image:
	@if [ -z "$(REGISTRY)" ]; then echo "REGISTRY is required, e.g. make image REGISTRY=registry.example.lan SVC=$(SVC)"; exit 1; fi
	docker buildx build --platform linux/amd64 --provenance=false --sbom=false \
	  -f cmd/$(SVC)/Dockerfile --build-arg VERSION=$(IMAGE_TAG) \
	  -t $(REGISTRY)/$(SVC):latest \
	  -t $(REGISTRY)/$(SVC):$(IMAGE_TAG) \
	  --output type=registry .

# Regenerate gen/go from proto/ (needs buf, or runs it in docker).
BUF ?= $(shell command -v buf 2>/dev/null || echo docker run --rm -v $(CURDIR):/workspace -w /workspace bufbuild/buf:1.47.2)
.PHONY: gen lint-proto
gen:
	$(BUF) generate
lint-proto:
	$(BUF) lint

# --- station (armhf) -----------------------------------------------------------
# Cross toolchain for the cgo build for the device (design.md §8).
ARMHF_IMAGE ?= cheshire-armhf
# ssh address of your station: make yevil-check STATION=root@192.0.2.10. Access to
# the station is outside the repository (docs/device-access.md).
STATION    ?=
# -buildvcs=false: in a worktree or submodule .git points outside the mounted directory.
ARMHF_RUN = docker run --rm -e GOFLAGS="-trimpath -buildvcs=false" -v $(shell go env GOMODCACHE):/go/pkg/mod \
  -v $(CURDIR):/src -v $(CURDIR)/out:/out -w /src $(ARMHF_IMAGE)

.PHONY: armhf-image
armhf-image:
	docker build -t $(ARMHF_IMAGE) -f toolchain/Dockerfile.armhf toolchain

# Live check of the yevil wrapper on the station: build the armhf binary in a container,
# copy it over SSH and run it as root. ARGS are passed to the tool:
#   make yevil-check ARGS='-chunks 100'
.PHONY: yevil-check
yevil-check: _check-station armhf-image
	$(ARMHF_RUN) ./toolchain/build-armhf.sh ./cmd/yevil-check /out/yevil-check
	# Not scp: new OpenSSH goes through SFTP, and the station's ssh server may have no sftp-server.
	ssh $(STATION) 'mkdir -p /data/cheshire/tools && cat > /data/cheshire/tools/yevil-check && chmod +x /data/cheshire/tools/yevil-check' < out/yevil-check
	ssh $(STATION) /data/cheshire/tools/yevil-check $(ARGS)

# Inventory and create/free of all Alice models. For the Mini set RUNNER with its
# glibc and ARGS with -yevil-lib/-tflite-lib/-multi-preset: docs/alice-models.md.
RUNNER ?=
.PHONY: alice-models
alice-models: _check-station armhf-image
	$(ARMHF_RUN) ./toolchain/build-armhf.sh ./cmd/alice-models /out/alice-models
	ssh $(STATION) 'mkdir -p /data/cheshire/tools && cat > /data/cheshire/tools/alice-models && chmod +x /data/cheshire/tools/alice-models' < out/alice-models
	ssh $(STATION) '$(RUNNER) /data/cheshire/tools/alice-models $(ARGS)'

# Diagnostics of the full dynamic RNN-T on the Midi; the production fallback does not use it.
.PHONY: rnnt-check
rnnt-check: _check-station armhf-image
	$(ARMHF_RUN) ./toolchain/build-armhf.sh ./cmd/rnnt-check /out/rnnt-check
	ssh $(STATION) 'mkdir -p /data/cheshire/tools && cat > /data/cheshire/tools/rnnt-check && chmod +x /data/cheshire/tools/rnnt-check' < out/rnnt-check
	ssh $(STATION) '$(RUNNER) /data/cheshire/tools/rnnt-check $(ARGS)'

# Station binaries + libopus.so.0 (armhf, from debian bookworm = glibc 2.36 as
# in .50) in out/device/. cheshired without cgo is built locally, audiod (cgo)
# in the container. VERSION is stamped into cheshired (Hello.firmware_version):
# the hub compares it with the bundle and sends UpdateAvailable.
VERSION ?= dev
# Public key for verifying updates (hex), built into cheshired: it is not in the sources.
# Empty: derived from out/update-private.key (make update-keygen); without that too, cheshired
# is built without self-update (internal/station/update/pubkey.go).
UPDATE_KEY    ?= out/update-private.key
UPDATE_PUBKEY ?= $(shell [ -f $(UPDATE_KEY) ] && go run ./cmd/update-key pub $(UPDATE_KEY))
UPDATE_LDFLAG  = -X github.com/alice-and-cheshire/cheshire/internal/station/update.publicKeyHex=$(UPDATE_PUBKEY)
.PHONY: device
device: armhf-image
	@mkdir -p out/device/lib
	@if [ -z "$(UPDATE_PUBKEY)" ]; then echo "warning: UPDATE_PUBKEY is empty and $(UPDATE_KEY) is missing: cheshired is built without self-update"; fi
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 \
	  go build -trimpath -ldflags="-s -w -X main.version=$(VERSION) $(UPDATE_LDFLAG)" -o out/device/cheshired ./cmd/cheshired
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
	  go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o out/device/cheshire-logrotated ./cmd/cheshire-logrotated
	$(ARMHF_RUN) ./toolchain/build-armhf.sh ./cmd/cheshire-audiod /out/device/cheshire-audiod
	docker run --rm -v $(CURDIR)/out/device/lib:/outlib alpine:latest sh -c \
	  'apk add -q dpkg wget >/dev/null 2>&1; wget -q http://deb.debian.org/debian/pool/main/o/opus/libopus0_1.3.1-3_armhf.deb -O /tmp/o.deb && dpkg-deb -x /tmp/o.deb /x && cp /x/usr/lib/arm-linux-gnueabihf/libopus.so.0* /outlib/'
	@ls -la out/device out/device/lib

# Install the station binaries (after make device) into /data/cheshire. Through .new and mv, not
# cat on top: an update rollback keeps the previous binaries as hard links (update/rollback.go).
.PHONY: device-install
device-install: _check-station
	ssh $(STATION) 'mkdir -p /data/cheshire/bin /data/cheshire/lib /data/cheshire/logs'
	ssh $(STATION) 'cat > /data/cheshire/bin/.cheshired.new && chmod +x /data/cheshire/bin/.cheshired.new && mv /data/cheshire/bin/.cheshired.new /data/cheshire/bin/cheshired' < out/device/cheshired
	ssh $(STATION) 'cat > /data/cheshire/bin/.cheshire-audiod.new && chmod +x /data/cheshire/bin/.cheshire-audiod.new && mv /data/cheshire/bin/.cheshire-audiod.new /data/cheshire/bin/cheshire-audiod' < out/device/cheshire-audiod
	ssh $(STATION) 'cat > /data/cheshire/lib/libopus.so.0' < out/device/lib/libopus.so.0
	ssh $(STATION) 'ls -la /data/cheshire/bin /data/cheshire/lib'

# --- station updates through S3 (any S3-compatible storage) -------------------
# Private signing key: out/update-private.key (out/ is in .gitignore, keep a
# copy). make device builds the public one into cheshired (UPDATE_PUBKEY, see above).
# The hub polls the manifest (UPDATE_MANIFEST_URL = $(S3_BASE)/manifest.json)
# and sends UpdateAvailable; the station downloads the bundle from the link in the manifest.
#   make update-publish VERSION=20261025-1 S3_BASE=https://s3.example.lan/cheshire-updates [S3='aws --profile x']
S3 ?= aws
S3_BUCKET ?= cheshire-updates
S3_BASE ?=

.PHONY: _check-s3 _check-station _check-update-key
_check-s3:
	@if [ -z "$(S3_BASE)" ]; then echo "S3_BASE is required: public URL of the bucket, e.g. https://s3.example.lan/$(S3_BUCKET)"; exit 1; fi
# The bundle is signed with UPDATE_KEY and has UPDATE_PUBKEY built in: if they differ, the stations
# reject every later update after this one.
_check-update-key:
	@if [ ! -f $(UPDATE_KEY) ]; then echo "$(UPDATE_KEY) is required to sign the bundle (make update-keygen)"; exit 1; fi
	@if [ "$(UPDATE_PUBKEY)" != "$$(go run ./cmd/update-key pub $(UPDATE_KEY))" ]; then echo "UPDATE_PUBKEY does not match $(UPDATE_KEY)"; exit 1; fi
_check-station:
	@if [ -z "$(STATION)" ]; then echo "STATION is required: ssh address of the speaker, e.g. STATION=root@192.0.2.10"; exit 1; fi

.PHONY: update-keygen
update-keygen:
	@if [ -e $(UPDATE_KEY) ]; then echo "$(UPDATE_KEY) already exists: a new key would cut off the stations with the old one"; exit 1; fi
	@mkdir -p $(dir $(UPDATE_KEY))
	go run ./cmd/update-key keygen $(UPDATE_KEY)

# Publishing: make update-publish VERSION=20261025-1 (the binaries are built
# with this version in -X main.version, and it also goes into the manifest).
.PHONY: update-publish
update-publish: _check-s3 _check-update-key device
	@mkdir -p out/bundle
	@cp out/device/cheshired out/device/cheshire-audiod out/device/cheshire-logrotated out/bundle/
	COPYFILE_DISABLE=1 tar -czf out/bundle/bundle.tar.gz -C out/bundle cheshired cheshire-audiod cheshire-logrotated
	go run ./cmd/update-key sign $(UPDATE_KEY) out/bundle/bundle.tar.gz $(VERSION) \
	  | python3 -c "import json,sys; m=json.load(sys.stdin); m['url']='$(S3_BASE)/bundle-$(VERSION).tar.gz'; json.dump(m, open('out/bundle/manifest.json','w'), indent=2, ensure_ascii=False)"
	$(S3) s3 cp out/bundle/bundle.tar.gz s3://$(S3_BUCKET)/bundle-$(VERSION).tar.gz
	$(S3) s3 cp out/bundle/manifest.json s3://$(S3_BUCKET)/manifest.json
	@echo "published $(VERSION): manifest $(S3_BASE)/manifest.json, bundle bundle-$(VERSION).tar.gz"

# --- hub web UI (web/ → internal/hub/ui/dist, embedded into the binary) ----------
# dist is committed: the hub image builds without node. CI check: make web && git diff --exit-code internal/hub/ui/dist
.PHONY: web web-dev web-check
web:
	cd web && npm ci && npm run check && npm run lint && npm test && npm run build
web-dev:
	cd web && VITE_MOCK=1 npm run dev
web-check:
	cd web && npm ci && npm run check && npm run lint && npm test

# Types of the UI API responses for web/ from Go structs (tygo, tygo.yaml); the result is committed.
# CI check: make ui-types && git diff --exit-code web/src/api/gen
TYGO ?= go run github.com/gzuidhof/tygo@v0.2.21
.PHONY: ui-types
ui-types:
	$(TYGO) generate
