#!/bin/sh
# Build a STATIC armhf binary (no glibc dependencies).
# For the Mini 1 (glibc 2.23) and any other device with an old glibc.
# dlopen works: libyandex_evil.so is loaded at run time.
set -e
out=${2:-/out/$(basename "$1")}
mkdir -p /out
export CGO_LDFLAGS="-static -ldl"
go build -o "$out" "$1"
file "$out" || true
echo "done: $out (static)"
