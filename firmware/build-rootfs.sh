#!/bin/sh
# Cheshire: build a "quiet" rootfs for the Yandex Station Midi from the stock
# .50 image → firmware/out/system.img (docs/design.md §8, docs/plan.md phase 2).
#
# The stock image is your own: dumped from your own station (docs/device-access.md).
# How to get access to the station and how to write the image back is outside this
# repository.
#
# What it does (all inside an alpine container, WITHOUT root or loop on the host):
#   1. debugfs rdump extracts the stock rootfs from rootfs.ext4 with symlinks,
#      permissions and owners (an unpacked tree is NOT suitable for the build:
#      naive extractors turn symlinks into plain files and flatten permissions);
#   2. rsync lays firmware/overlay/ on top, then EXTRA_OVERLAY (your own
#      way of accessing the station, keys: everything the repository does not have);
#   3. resolv.conf from NAMESERVER;
#   4. firmware/remove.list: throw out Yandex's stuff (each missing
#      path is a WARN, not an error);
#   5. fstab: /dev/tee is cut out (the /tee partition is removed along with the TEE daemons);
#   6. mke2fs -t ext4 -d rootdir → system.img (no loop, reproducible:
#      fixed UUID/hash_seed/E2FSPROGS_FAKE_TIME → the same sha256
#      for the same input);
#   7. image check with debugfs ls, sha256, df-like statistics.
#
# Parameters (ENV):
#   STATION_IMAGE    stock .50 ext4 image of your station (required)
#   NAMESERVER       the station's DNS server, usually the router (required)
#   EXTRA_OVERLAY    directory laid on top of the overlay (optional)
#   OUT_DIR          where to put the image (default firmware/out)
#   SIZE_MB          size of system.img, MiB (default 512)
#   ALPINE_IMAGE     container with the build tools (default alpine:3.21)
#   FS_UUID          fixed image UUID (for reproducibility)
#   SOURCE_DATE_EPOCH  fixed file system time (for reproducibility)
#
# The stock .50 rootfs is NOT modified: the image is mounted into the container
# read-only, and the tree is copied into the container's /tmp.

set -eu

FW_DIR=$(cd "$(dirname "$0")" && pwd)

# --- parameters ------------------------------------------------------------

STATION_IMAGE=${STATION_IMAGE:?"STATION_IMAGE: path to the stock rootfs.ext4 of your station"}
NAMESERVER=${NAMESERVER:?"NAMESERVER: the station's DNS server, for example 192.0.2.1"}
EXTRA_OVERLAY=${EXTRA_OVERLAY:-}
if [ -n "${STATION_ROOTFS:-}" ]; then
  echo "ERROR: STATION_ROOTFS (an unpacked tree) is not supported." >&2
  echo "  In an unpacked copy symlinks turn into plain files (/bin/sh becomes" >&2
  echo "  7 bytes of text «busybox»), and permissions are flattened to 0700/0644." >&2
  echo "  The build source is rootfs.ext4, which debugfs reads directly." >&2
  exit 1
fi

OUT_DIR=${OUT_DIR:-"$FW_DIR/out"}
SIZE_MB=${SIZE_MB:-512}
ALPINE_IMAGE=${ALPINE_IMAGE:-alpine:3.21}
FS_UUID=${FS_UUID:-43484553-0000-4000-8000-000000000048} # «CHES…H»
FAKE_TIME=${SOURCE_DATE_EPOCH:-1730000000}

# --- checks ----------------------------------------------------------------

for f in "$STATION_IMAGE" "$FW_DIR/remove.list" "$FW_DIR/overlay" ${EXTRA_OVERLAY:+"$EXTRA_OVERLAY"}; do
  if [ ! -e "$f" ]; then
    echo "ERROR: not found: $f" >&2
    exit 1
  fi
done
if ! command -v docker >/dev/null 2>&1; then
  echo "ERROR: docker not found (the build runs in a container, see design.md §8)" >&2
  exit 1
fi

echo "==> stock image:     $STATION_IMAGE"
echo "==> nameserver:      $NAMESERVER"
echo "==> extra overlay:   ${EXTRA_OVERLAY:-none}"
echo "==> out:             $OUT_DIR (system.img ${SIZE_MB} MiB)"

# --- preparation: your overlay and the inner script ------------------------

STAGING="$OUT_DIR/staging"
rm -rf "$STAGING"
mkdir -p "$STAGING/etc"
if [ -n "$EXTRA_OVERLAY" ]; then
  cp -a "$EXTRA_OVERLAY/." "$STAGING/"
fi
printf '# Cheshire: DNS from NAMESERVER at build time (build-rootfs.sh); the stock firmware sent\n# everything through unbound to 77.88.8.x. rootfs is ro: dhcpcd will not overwrite the file.\nnameserver %s\n' \
  "$NAMESERVER" >"$STAGING/etc/resolv.conf"

# The inner script lives next to the results: handy to look at and debug.
cat >"$OUT_DIR/build-inner.sh" <<'EOF'
#!/bin/sh
# Inner part of build-rootfs.sh: runs INSIDE the alpine container
# (apk: e2fsprogs, e2fsprogs-extra, rsync, coreutils).
# Mount points: /fw = firmware (ro), /out = OUT_DIR, /stock = the image's dir (ro).
set -eu

Root=/tmp/work/root
Img=${IMG:?}
SizeMb=${SIZE_MB:-512}
FsUuid=${FS_UUID:?}
FakeTime=${FAKE_TIME:?}
export E2FSPROGS_FAKE_TIME="$FakeTime"

Warns=0
step() { printf '\n==> %s\n' "$*"; }
warn() { printf '    WARN: %s\n' "$1" >&2; Warns=$((Warns + 1)); }
die()  { printf '    FAIL: %s\n' "$1" >&2; exit 1; }

step "tools: apk add e2fsprogs e2fsprogs-extra rsync coreutils"
apk add --no-cache e2fsprogs e2fsprogs-extra rsync coreutils >/dev/null

step "extracting the stock rootfs from the image (debugfs rdump: $Img)"
rm -rf /tmp/work
mkdir -p "$Root"
debugfs -R "rdump / $Root" "$Img" 2>&1 | grep -v '^debugfs [0-9]' || true

# --- extraction check --------------------------------------------------------
[ -L "$Root/bin/sh" ]       || die "bin/sh is not a symlink: extraction is broken"
[ -L "$Root/sbin/getty" ]  || die "sbin/getty is not a symlink: extraction is broken"
[ -x "$Root/bin/busybox" ] || die "bin/busybox is not executable"
# artefacts of naive extractors must not leak in
[ ! -e "$Root/[SYS]" ]     || die "[SYS] in the image?? something is wrong with the source"
[ ! -e "$Root/.DS_Store" ] || die ".DS_Store in the image?? something is wrong with the source"

step "laying the overlay (/fw/overlay)"
# in the stock firmware resolv.conf is a symlink into tmpfs; the overlay files replace it entirely
rm -f "$Root/etc/resolv.conf" "$Root/etc/hosts" "$Root/etc/inittab"
rsync -a /fw/overlay/ "$Root/"
chmod 755 "$Root/etc/init.d/S98cheshire" "$Root/usr/local/bin/cheshire-netns-up.sh"

step "your overlay (EXTRA_OVERLAY) and resolv.conf"
rsync -a /out/staging/ "$Root/"

step "remove.list: throwing out Yandex's stuff"
removed=0
while IFS= read -r line || [ -n "$line" ]; do
  case "$line" in '' | '#'*) continue ;; esac
  case "$line" in /*) ;; *)
    warn "remove.list: not an absolute path, skipped: $line"
    continue
    ;;
  esac
  rel=${line#/}
  rel=${rel%/}
  case "$rel" in
    '' | *..*) warn "remove.list: invalid path, skipped: $line"; continue ;;
  esac
  if [ -e "$Root/$rel" ] || [ -L "$Root/$rel" ]; then
    rm -rf "$Root/$rel"
    removed=$((removed + 1))
    printf '    removed /%s\n' "$rel"
  else
    warn "remove.list: /$rel is not in the stock firmware (check the list)"
  fi
done </fw/remove.list
echo "    entries removed: $removed, warnings: $Warns"

step "fstab: cutting out the /dev/tee line (the /tee partition is removed)"
if grep -q '^/dev/tee[[:space:]]' "$Root/etc/fstab"; then
  grep -v '^/dev/tee[[:space:]]' "$Root/etc/fstab" >"$Root/etc/fstab.new"
  mv "$Root/etc/fstab.new" "$Root/etc/fstab"
  echo "    /dev/tee is no longer mounted"
else
  warn "fstab has no /dev/tee line"
fi

step "normalising atime/mtime of the tree (image reproducibility)"
# rsync/rm change the mtime of some directories, and mke2fs -d copies the times from
# the tree. The whole tree is set to a fixed moment. This does not cover ctime
# (the kernel updates it itself); debugfs sif finishes that in the image.
find "$Root" -exec touch -h -d "@$FakeTime" -- {} +

step "sanity checks of the tree"
# nothing of Yandex's is left
for p in system/vendor/quasar etc/init.d/S97quasar etc/init.d/S70unbound \
  etc/init.d/S95yandex-debugctl etc/init.d/S49teeinit usr/bin/adbd tee \
  usr/bin/yandex-apply-ota; do
  [ ! -e "$Root/$p" ] || die "/$p is still in the tree"
done
# ours is in place
for p in etc/init.d/S98cheshire usr/local/bin/cheshire-netns-up.sh; do
  [ -x "$Root/$p" ] || [ -f "$Root/$p" ] || die "/$p did not get into the tree"
done
grep -q '^nameserver ' "$Root/etc/resolv.conf" || die "resolv.conf is not ours"
# tools the remaining S scripts rely on (S40wifi, S93i2ctop, …)
for t in yandex-wifichipmodel yandex-waitfile yandex-apply-dtb-overlay \
  yandex-get-localization; do
  [ -x "$Root/usr/bin/$t" ] || warn "tool $t is gone: S40wifi/S93i2ctop will break"
done
echo "    keeping the core paths /lib/modules, /lib/firmware, network, BlueZ, chrony (see remove.list)"

step "tree statistics"
files=$(find "$Root" -type f | wc -l | tr -d ' ')
dirs=$(find "$Root" -type d | wc -l | tr -d ' ')
echo "    files: $files, directories: $dirs, size: $(du -sh "$Root" | cut -f1)"

step "mke2fs: system.img ($SizeMb MiB, ext4, block 1024, inode 256)"
rm -f /out/system.img
Blocks=$((SizeMb * 1024))
# Parameters as in the stock firmware (dumpe2fs .50: block 1024, inode 256,
# metadata_csum + metadata_csum_seed + orphan_file); 64-bit is not needed.
mke2fs -q -F -t ext4 \
  -b 1024 -I 256 -L system -U "$FsUuid" \
  -O '^64bit,orphan_file,metadata_csum_seed' \
  -E "lazy_itable_init=0,lazy_journal_init=0,hash_seed=$FsUuid" \
  -d "$Root" /out/system.img "$Blocks"

step "image check (debugfs)"
img=/out/system.img
d() { debugfs -R "$1" "$img" 2>/dev/null; }
initd=$(d 'ls /etc/init.d')
echo "    /etc/init.d: $(echo "$initd" | tr -s ' ' '\n' | grep -c '^S')"
echo "$initd" | tr -s ' ' '\n' | grep -q '^S98cheshire$'  || die "the image has no S98cheshire"
for gone in S97quasar S70unbound S95yandex-debugctl S49teeinit; do
  if echo "$initd" | tr -s ' ' '\n' | grep -q "^$gone$"; then
    die "$gone is still in the image"
  fi
done
d 'ls /system/vendor' | grep -q quasar && die "/system/vendor/quasar is still in the image"
d 'stat /bin/sh' | grep -q 'symlink' || die "/bin/sh in the image is not a symlink"
echo "    image: S98cheshire present, no quasar or unbound, symlinks intact"

step "normalising the times of all inodes (reproducibility)"
# mke2fs -d puts the tree's times into the inodes: ctime is always the build moment,
# and it updates the atime of directories itself while reading them (readdir). The other times
# are fixed by touching the tree and by E2FSPROGS_FAKE_TIME. atime/mtime/ctime of
# all inodes are set to one value in the image itself: two identical runs give
# a byte-identical system.img.
if (cd "$Root" && find . -mindepth 1) | grep -q '[[:space:]]'; then
  warn "the tree has paths with spaces: times not normalised, the image is NOT byte-for-byte reproducible"
else
  Fix=/tmp/times.fix
  : >"$Fix"
  for fld in atime mtime ctime; do
    printf 'sif / %s @%s\n' "$fld" "$FakeTime" >>"$Fix"
    printf 'sif / %s_extra 0\n' "$fld" >>"$Fix"
  done
  (cd "$Root" && find . -mindepth 1) | while IFS= read -r p; do
    for fld in atime mtime ctime; do
      printf 'sif %s %s @%s\n' "${p#.}" "$fld" "$FakeTime" >>"$Fix"
      printf 'sif %s %s_extra 0\n' "${p#.}" "$fld" >>"$Fix"
    done
  done
  debugfs -w -f "$Fix" "$img" >/dev/null 2>/dev/null
  echo "    atime/mtime/ctime of all inodes = @$FakeTime"
fi

step "e2fsck -fn: integrity check"
e2fsck -fn "$img" >/dev/null 2>/tmp/e2fsck.log \
| { cat /tmp/e2fsck.log >&2; die "e2fsck complains about the image"; }
e2fsck -fn "$img" 2>/dev/null | tail -1 | sed 's/^/    /'

step "sha256"
cd /out
sha256sum system.img >system.img.sha256
cat system.img.sha256

step "df-like statistics"
ls -l system.img | awk '{printf "    system.img: %d bytes (%.0f MiB)\n", $5, $5/1048576}'
dumpe2fs -h system.img 2>/dev/null | awk -F': *' '
  /^Block count:/ {total=$2}
  /^Free blocks:/ {free=$2}
  /^Block size:/ {bs=$2}
  /^Inode count:/ {ic=$2}
  /^Free inodes:/ {fi=$2}
  END {
    used=(total-free)*bs
    printf "    ext4: %.1f MiB used of %.0f MiB (%.0f%%), inodes %d/%d\n", \
      used/1048576, total*bs/1048576, 100*used/(total*bs), ic-fi, ic
  }'

printf '\n==> DONE: /out/system.img (warnings: %d)\n' "$Warns"
EOF

STOCK_DIR=$(dirname "$STATION_IMAGE")
IMG_BASE=$(basename "$STATION_IMAGE")

# --- build in the container ------------------------------------------------

printf '\n==> docker: %s (e2fsprogs, rsync, mke2fs -d: no root, no loop)\n' "$ALPINE_IMAGE"
docker run --rm \
  -v "$FW_DIR":/fw:ro \
  -v "$OUT_DIR":/out \
  -v "$STOCK_DIR":/stock:ro \
  -e "IMG=/stock/$IMG_BASE" \
  -e "SIZE_MB=$SIZE_MB" \
  -e "FS_UUID=$FS_UUID" \
  -e "FAKE_TIME=$FAKE_TIME" \
  "$ALPINE_IMAGE" sh -eu /out/build-inner.sh

echo
echo "==> result: $OUT_DIR/system.img (+ .sha256), inner script: $OUT_DIR/build-inner.sh"
echo "==> how to write the image to the station is outside the repository, see docs/device-access.md"
