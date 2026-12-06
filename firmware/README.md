# firmware: building a "quiet" rootfs (phase 2)

The stock `.50` rootfs of your own station → `system.img` without a single Yandex daemon:
[docs/design.md §4.1, §8](../docs/design.md), [docs/plan.md, phase 2](../docs/plan.md).

This is only about building an image from what the owner dumped from their own station. How to get
access to the station, how to dump its image and how to write the result back is outside this
repository: [docs/device-access.md](../docs/device-access.md).

## Contents

```
firmware/
├── build-rootfs.sh   # host wrapper: everything runs in an alpine container (docker)
├── build_launch.py   # launch.json of the stock launcher: your own access tasks + cheshired
├── remove.list       # what is removed from the stock firmware (each missing path is a WARN)
├── overlay/          # what is laid on top of the stock firmware
│   ├── etc/inittab              # standard Buildroot busybox inittab, getty on the console
│   ├── etc/hosts                # station name
│   ├── etc/init.d/S98cheshire    # cheshired from /data/cheshire/bin (it starts audiod itself)
│   └── usr/local/bin/cheshire-netns-up.sh  # netns stub for audiod (phase 4)
└── out/              # result: system.img, system.img.sha256 (not in git)
```

The overlay has no way of logging into the station (ssh server, keys): the owner adds their own
through `EXTRA_OVERLAY`. Without it there is no way into a station running the built image.

## How to build

Only docker is needed (no root or loop devices: `debugfs` extracts the stock firmware,
`mke2fs -d` packs it back).

```sh
STATION_IMAGE=/path/to/rootfs.ext4 NAMESERVER=192.0.2.1 \
  EXTRA_OVERLAY=/path/to/my-overlay ./firmware/build-rootfs.sh
```

Parameters (ENV): `STATION_IMAGE` (the stock .50 `rootfs.ext4` of your station, required),
`NAMESERVER` (the station's DNS, usually the router, required), `EXTRA_OVERLAY` (your own files on top of
the overlay), `OUT_DIR`, `SIZE_MB`, `ALPINE_IMAGE`, `FS_UUID`/`SOURCE_DATE_EPOCH`
(reproducibility).

**Important:** the source must be `rootfs.ext4`. An unpacked copy is not suitable for the build:
naive extractors turn symlinks into plain files (`/bin/sh` becomes 7 bytes of text
«busybox»), flatten permissions to 0700/0644 and leave their own artefacts (`[SYS]/Journal`,
`[UNKNOWN]`). `debugfs rdump` takes the tree straight from the image, with symlinks (the stock firmware has
472 of them), permissions and owners.

The build is reproducible: fixed UUID, `hash_seed` and `E2FSPROGS_FAKE_TIME`
(+ normalised mtimes of the overlay files), so the same inputs give the same
sha256. The stock image is mounted into the container read-only and is not modified.

The script checks the result itself: after `mke2fs` it uses `debugfs ls` to make sure
that `S98cheshire` is in the image, `S97quasar`/`unbound`/`adbd`/`tee` are not, and `/bin/sh` is
a symlink. Warnings like `remove.list: … is not in the stock firmware` are normal for paths that `.50`
does not have (for example, avahi).

## After writing the image

`cheshired`/`cheshire-audiod` are not in the rootfs: `chctl provision` (or
`make device-install STATION=…`) brings them into `/data/cheshire/bin`; S98cheshire warns
honestly that they are missing. The hub address and station name go into `/data/cheshire/identity/cheshired.env`:

```sh
CHESHIRE_HUB=https://hub.example.lan
CHESHIRE_DEVICE=<station serial number, as in the hub's CHESHIRE_STATIONS>
CHESHIRE_ROOM=bedroom
```

and the token into `/data/cheshire/identity/token` (0600).

The token file is optional with current firmware: without it `cheshired` asks the hub for pairing,
shows the code on its clock (and the hub says it), and writes the token the admin's approval
issues to that same file (`-token-file`, default `/data/cheshire/identity/token`; it wins over
`-token`). See [docs/operations.md](../docs/operations.md), "Station pairing".

## What is left of Yandex's software (on purpose)

- `/usr/bin/yandex-*` tools of the local S scripts: `yandex-wifichipmodel`,
  `yandex-waitfile` (S40wifi), `yandex-apply-dtb-overlay` (S93i2ctop),
  `yandex-get-localization` (S39); these are not daemons and not channels to the outside.
- `etc/chrony.conf` points to `ntp.yantp.net` (Yandex's pool). It starts
  only if `/data/chrony_is_enabled` exists; the outside is closed on the router
  anyway. Switching to the router's NTP: some day, not urgent.
- The CA bundle is still the stock one (with YandexInternalRootCA); replacing it with Mozilla's
  is planned in design.md §4.1, not done in this phase.
- `S35iptables` loads an empty `/etc/iptables.conf`: our rules
  "OUTPUT DROP, LAN only" (design.md §4.6) are a separate task.

## Blobs for phase 4

`libyandex_evil.so`, `libtflite.so` and the models are removed from the rootfs (they never go into build
artefacts or the repository, see AGENTS.md). For `cheshire-audiod`
take them from your own station's rootfs, put them into `/data/cheshire/blobs/` and point
`dlopen` there (`internal/audio/yevil`); `spotter_models` and `vqe_models` go there too.
