# Access to the speaker: outside this repository

Cheshire is installed on a speaker whose owner **already has root access** (a shell on the
device, a way to put files into `/data` and start them at boot).

How to get such access, how to dump the partition images, how to write a modified rootfs and how
to return the speaker to stock is **not the subject of this repository**. There are no
instructions for getting around the device's protections here, and there will be none. Third-party
projects cover these topics; links to them are below.

Everything in the repository about installing our software (`make device-install`,
`make yevil-check`, `firmware/build-rootfs.sh`, `firmware/build_launch.py`, the section
"Installing on Mini 1" in [mini-port.md](mini-port.md)) assumes the access is already there and
points here.

Before changing anything on the speaker, save a full copy of its partitions and check that you can
restore it. A hardware factory reset wipes `/data` and installs the factory firmware from recovery
([hardware.md](hardware.md#reset-and-recovery)).

## What to take from your own speaker

Yandex's proprietary libraries and models are not part of the repository; everyone takes them from
their own device:

- `libyandex_evil.so`, `libtflite.so` (`/system/vendor/quasar/libs`): VQE, spotters, TFLite;
- the spotter, VQE, ASR and `bio_lingware` models (the stock paths are in `cmd/cheshire-audiod`);
- `features_config.json` next to the ECAPA model: the feature parameters of the voiceprint;
- for contextual commands, the `words.txt` map built from the model's `flags.txt`
  ([alice-models.md](alice-models.md), "Contextual commands");
- for `firmware/build-rootfs.sh`, the `rootfs.ext4` image of your firmware.

## Third-party projects

These are community projects, not affiliated with this one; read them, check your model and
firmware version against what they list, and keep a backup before you try anything. Retail names
and codenames are easy to mix up: the Station Midi is `cucumber`, which is not the device tree
`yandex,station-midi` (that one is the Station 2).

**Station Midi (`cucumber`)**

- [Yandex Station Extended: Station Midi](https://hackalice.me/devices/station-midi/) — the
  device page: firmware versions known to work, the eMMC partition map, which methods apply.
- [Yandex Station Extended: root via DNS](https://hackalice.me/start/root/) — the general method,
  reported to work on the Midi, the Mini (1st generation) and several other models.
- [krevetkqqq/lite-kit](https://github.com/krevetkqqq/lite-kit) (MIT) — the kit that method uses.

**Station Mini, 1st generation (YNDX-0004)**

- [Yandex Station Extended: Mini 1 over USB](https://hackalice.me/start/root-mini1-usb/) — root
  and ADB over USB, with a backup of the `system` partition and a way to write it back.
- [hertebeznat-cell/alice-station-1-mini-root](https://github.com/hertebeznat-cell/alice-station-1-mini-root)
  — the tool for that method (source available, not open source: read its terms).
- The DNS method above also lists the Mini 1.

**Partition images and recovery**

- [Yandex Station Extended: if something broke](https://hackalice.me/start/recovery/) — what is
  known about recovery. As of December 2026 there is no verified public procedure to dump the
  full eMMC of a Midi and restore it to stock; only the Mini 1 tool above saves and restores
  its `system` partition. A factory reset wipes `/data` only.
