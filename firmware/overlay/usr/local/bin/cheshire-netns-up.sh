#!/bin/sh
# cheshire-netns-up.sh: a stub of the network namespace for cheshire-audiod
# (design.md §4.4). The implementation is phase 4; for now the script only prints the plan.
#
# GOAL: cheshire-audiod runs in an EMPTY network namespace, so the
# proprietary libraries (libyandex_evil through dlopen, the NPU verifier) physically
# have no network interfaces and cannot "phone home". audiod's only channel
# is the unix socket /run/cheshire/audio.sock (protobuf,
# proto/cheshire/device/v1/audio.proto), used by cheshired.
#
# WHY A STUB AND NOT A WORKING SCRIPT: the stock busybox is built without unshare
# (hardware.md), so audiod creates the namespace itself from Go:
# unshare(CLONE_NEWNET) BEFORE the library is loaded with dlopen. The script stays as a place for manual
# netns operations when they are needed (a veth pair for debugging,
# tcpdump inside the namespace, running audio probes).
#
# PLAN (phase 4):
#   create:  cheshired starts audiod in a new netns; checks that
#            /proc/<pid>/ns/net is empty and that /run/cheshire/audio.sock is alive
#   destroy: stop audiod; the namespace dies with the process

RUN=/run/cheshire

case "$1" in
  create|up)
    mkdir -p "$RUN"
    # TODO (phase 4): create/check the namespace and the audio socket
    echo "cheshire-netns: stub (phase 4); cheshire-audiod creates the netns from Go"
    ;;
  destroy|down)
    # TODO (phase 4): stop audiod, the namespace goes away with the process
    echo "cheshire-netns: stub (phase 4); does nothing"
    ;;
  *)
    echo "Usage: $0 {create|destroy}"
    exit 1
    ;;
esac
