#!/usr/bin/env python3
"""Voice E2E test of the stations: one station speaks, the other listens.

The phrases are synthesised by macOS `say` (voice Milena), the "mouth" station plays them
through `aplay -D speakers` (only the Midi has it: the Mini has no aplay and no shared
dmix), and the "ear" station must open a turn; the result comes from the hub's turn log
(/ui/api/turns, docs/ui-api.md). The test hits live stations and the live
hub: the scenarios do not touch Home Assistant and do not start music.

    tools/voice-e2e/voice_e2e.py --hub https://hub.example.lan --mouth root@192.0.2.10 --ear STATION-MINI-1

Exit code 1 if at least one scenario failed. Needs an SSH agent with the stations' key.
"""
import argparse
import array
import wave
import json
import os
import subprocess
import sys
import tempfile
import time
import urllib.request

# (phrase, expectations). route is the turn's route; contains is a substring of the answer;
# tools are the tools the agent must call; none means there must be no turn.
SCENARIOS = [
    ("Алиса, сколько сейчас времени?", {"route": "time"}),
    ("Яндекс, сколько времени?", {"route": "time"}),
    ("Алиса, какая сейчас погода?", {"route": "llm", "contains": "градус"}),
    ("Алиса, поставь таймер на две минуты", {"tools": ["timer"]}),
    ("Алиса, какие таймеры стоят?", {"tools": ["timer"]}),
    ("Алиса, отмени таймер", {"tools": ["timer"]}),
    ("Алиса, расскажи анекдот", {"route": "llm"}),
    ("Алиса, сколько будет семнадцать умножить на двадцать три?", {"tools": ["calc"], "contains": "триста девяносто один"}),
    # Currency rates, weather, transport, events come from external MCP servers (docs/mcp.md): the tool names
    # for rates and weather are whatever the connected server provides.
    ("Алиса, какой курс евро?", {"route": "llm"}),
    ("Алиса, когда ближайшая электричка?", {"tools": ["transport"]}),
    ("Алиса, добавь молоко в список покупок", {"route_in": ["llm", "local_intent"]}),
    ("Алиса, что в списке покупок?", {"tools": ["todo__get_items"], "contains": "олоко"}),
    ("Алиса, вычеркни молоко из покупок", {"tools": ["HassListCompleteItem"]}),
    ("Алиса, какие рождественские ярмарки работают сегодня?", {"tools": ["berlin_events"]}),
    ("Алиса, стоп", {"route": "stop"}),
    # Without a wake word the station must stay silent: a check for false activations.
    ("Сегодня хорошая погода, пойдём гулять", {"none": True}),
]


def turns(hub, device, after):
    url = f"{hub}/ui/api/turns?limit=20&device_id={device}"
    with urllib.request.urlopen(url, timeout=10) as r:
        data = json.load(r)
    return [t for t in data.get("turns", []) if t["at"] > after]


def detail(hub, turn_id):
    with urllib.request.urlopen(f"{hub}/ui/api/turns/{turn_id}", timeout=10) as r:
        return json.load(r)


def attenuate(wav, gain_db):
    """Attenuates the WAV by gain_db (a negative number): the stations stand next to each other, and
    the full volume of the "mouth" overloaded the microphones of the "ear": STT heard «До свидания»
    instead of «Алиса, добавь молоко» (2026-11-29)."""
    if gain_db >= 0:
        return
    k = 10 ** (gain_db / 20)
    with wave.open(wav, "rb") as r:
        params = r.getparams()
        frames = r.readframes(r.getnframes())
    samples = array.array("h", frames)
    for i, v in enumerate(samples):
        samples[i] = int(v * k)
    with wave.open(wav, "wb") as w:
        w.setparams(params)
        w.writeframes(samples.tobytes())


def speak(mouth, text, workdir, gain_db):
    aiff = os.path.join(workdir, "p.aiff")
    wav = os.path.join(workdir, "p.wav")
    subprocess.run(["say", "-v", "Milena", "-o", aiff, text], check=True)
    subprocess.run(["afconvert", "-f", "WAVE", "-d", "LEI16@48000", "-c", "2", aiff, wav], check=True)
    attenuate(wav, gain_db)
    with open(wav, "rb") as f:
        subprocess.run(["ssh", "-o", "LogLevel=error", mouth,
                        "cat > /tmp/voice-e2e.wav && aplay -q -D speakers /tmp/voice-e2e.wav"],
                       stdin=f, check=True)


def check(turn, want):
    problems = []
    if "route" in want and turn.get("route") != want["route"]:
        problems.append(f"route={turn.get('route')}, want {want['route']}")
    if "route_in" in want and turn.get("route") not in want["route_in"]:
        problems.append(f"route={turn.get('route')}, want one of {want['route_in']}")
    if "contains" in want and want["contains"] not in (turn.get("answer") or ""):
        problems.append(f"the answer has no «{want['contains']}»")
    called = [c["name"] for c in turn.get("tools") or []]
    for name in want.get("tools", []):
        if name not in called:
            problems.append(f"{name} not called (called {called})")
    if turn.get("error"):
        problems.append(f"error: {turn['error']}")
    return problems


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--hub", required=True, help="hub address, for example https://hub.example.lan")
    ap.add_argument("--mouth", required=True, help="ssh address of the speaking station (Midi), for example root@192.0.2.10")
    ap.add_argument("--ear", required=True, help="device_id of the listening station")
    ap.add_argument("--wait", type=float, default=15, help="how long to wait for the turn, s")
    ap.add_argument("--gain-db", type=float, default=-14,
                    help="attenuation of the mouth's speech, dB: the stations are close, full volume overloads the microphones")
    ap.add_argument("--only", help="substring of a phrase: run only the matching scenarios")
    args = ap.parse_args()

    failed = 0
    with tempfile.TemporaryDirectory() as workdir:
        for phrase, want in SCENARIOS:
            if args.only and args.only not in phrase:
                continue
            start = time.strftime("%Y-%m-%dT%H:%M:%S", time.gmtime(time.time() - 1))
            speak(args.mouth, phrase, workdir, args.gain_db)
            deadline = time.time() + args.wait
            got = []
            while time.time() < deadline:
                got = [t for t in turns(args.hub, args.ear, start) if t.get("route") not in ("empty", "cancelled")]
                if got and not want.get("none"):
                    break
                time.sleep(1)
            if want.get("none"):
                ok = not got
                problems = [] if ok else [f"turn without a wake word: {got[0].get('text')!r}"]
            elif not got:
                problems = ["the station did not open a turn"]
            else:
                t = detail(args.hub, got[-1]["id"])
                problems = check(t, want)
                print(f"   heard: {t.get('stt_text') or t.get('text')!r} → {t.get('route')} "
                      f"{t.get('timings', {}).get('total_ms', 0):.0f} ms: {(t.get('answer') or '')[:80]!r}")
            mark = "OK  " if not problems else "FAIL"
            failed += bool(problems)
            print(f"{mark} {phrase}" + ("" if not problems else "  — " + "; ".join(problems)))
            time.sleep(3)  # let the station finish speaking and close the follow-up window
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
