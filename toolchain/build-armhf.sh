#!/bin/sh
# Build an armhf binary inside the cheshire-armhf container (toolchain/Dockerfile.armhf).
# Proxy variables for go build are passed with docker run -e (see the Makefile).
set -e
out=${2:-/out/$(basename "$1")}
mkdir -p /out
go build -o "$out" "$1"
file "$out" || true
echo "done: $out"
