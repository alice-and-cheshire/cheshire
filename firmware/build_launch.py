#!/usr/bin/env python3
# build_launch.py builds a new launch.json for the station from its stock
# launch.json: the tasks the owner uses to get into the station (--keep,
# required, kept unchanged!) + cheshired, with Yandex's daemons removed.
# cheshired starts and restarts cheshire-audiod itself (without -no-audiod),
# so there is no separate audiod task here. It validates the JSON and the presence
# of the kept tasks BEFORE writing: a station with no way to get into it is a brick.
# Without build arguments it only checks the stock file. How to install launch.json
# on the station is outside the repository (docs/device-access.md).
#
#   build_launch.py check [--keep TASK]... [STOCK]
#   build_launch.py [--token-file PATH | --token TOKEN] --device ID [--room ROOM] --keep TASK [--keep TASK]... HUB [STOCK]
#   build_launch.py --device ID --keep TASK HUB TOKEN [STOCK]          # the old form
#
# --keep is the name of the stock launch.json task you use to get into the station;
# it is different for everyone, so there is no default.
#
# --token-file is better: the token ends up neither in launch.json nor in the process argv
# (any process on the station can read /proc/<pid>/cmdline). The file is put on the station
# separately, for example /data/cheshire/identity/token with mode 0600.
import argparse
import json
import sys

STOCK = "/data/cheshire/launch.json.stock.bak"


def load_stock(path):
    with open(path or STOCK) as f:
        return json.load(f)


def build(hub, stock_path=None, token=None, token_file=None, device=None, room="bedroom", keep_names=()):
    if not keep_names:
        raise ValueError("at least one --keep is required: the task you use to get into the station")
    if bool(token) == bool(token_file):
        raise ValueError("exactly one of token and token_file is required")
    if not device:
        raise ValueError("device is required: the station's device_id, as in the hub's CHESHIRE_STATIONS")
    stock = load_stock(stock_path)
    tasks = stock["nodes"][0]["tasks"]
    keep = []
    for name in keep_names:
        found = [t for t in tasks if t["name"] == name]
        assert len(found) == 1, "%s must be in the stock file exactly once" % name
        # order: kept tasks before cheshired, so access comes up first
        found[0]["order"] = 0
        keep.append(found[0])
    args = ["-hub", hub, "-device", device, "-room", room]
    envs = ["CHESHIRE_HUB=" + hub, "CHESHIRE_DEVICE=" + device, "CHESHIRE_ROOM=" + room]
    if token_file:
        args += ["-token-file", token_file]
        envs.append("CHESHIRE_TOKEN_FILE=" + token_file)
    else:
        args += ["-token", token]
        envs.append("CHESHIRE_TOKEN=" + token)
    cheshired = {
        "name": "cheshired",
        "delay": 5,
        "allowedRestartIntervalSeconds": 30,
        "root": ".",
        "path": "/data/cheshire/bin/cheshired",
        "arg": args,
        "envs": envs,
        "order": 1,
        "log": True,
    }
    out = {"nodes": [{"name": "main", "root": ".", "tasks": keep + [cheshired]}]}
    s = json.dumps(out, indent=4, ensure_ascii=False)
    json.loads(s)  # what was written must be valid JSON
    return s


def check(stock_path=None, keep_names=()):
    stock = load_stock(stock_path)
    names = [t["name"] for t in stock["nodes"][0]["tasks"]]
    for name in keep_names:
        assert name in names, "the stock file has no task %s!" % name
    return names


def main(argv):
    if argv and argv[0] == "check":
        c = argparse.ArgumentParser(prog="build_launch.py check", description="check the stock launch.json")
        c.add_argument("--keep", action="append", default=[], help="a task that must be in the stock file")
        c.add_argument("stock", nargs="?")
        a = c.parse_args(argv[1:])
        print("stock file is valid, tasks:", check(a.stock, tuple(a.keep)))
        return 0
    p = argparse.ArgumentParser(description="launch.json for the station")
    p.add_argument("--token-file", help="path to the token file on the station")
    p.add_argument("--token", help="token (ends up in launch.json and argv)")
    p.add_argument("--device", required=True, help="the station's device_id, as in the hub's CHESHIRE_STATIONS")
    p.add_argument("--room", default="bedroom")
    p.add_argument("--keep", action="append", required=True,
                   help="the stock task you use to get into the station (kept as is)")
    p.add_argument("hub")
    p.add_argument("rest", nargs="*", help="[TOKEN] [STOCK]")
    a = p.parse_args(argv)
    token, stock = a.token, None
    rest = list(a.rest)
    if not a.token_file and not token:
        # the old form: HUB TOKEN [STOCK]
        if not rest:
            p.error("--token-file, --token or a positional TOKEN is required")
        token = rest.pop(0)
    if len(rest) > 1:
        p.error("extra arguments: %s" % rest[1:])
    if rest:
        stock = rest[0]
    if a.token_file and token:
        p.error("--token-file and a token together")
    print(build(a.hub, stock, token=token, token_file=a.token_file, device=a.device, room=a.room, keep_names=tuple(a.keep)))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
