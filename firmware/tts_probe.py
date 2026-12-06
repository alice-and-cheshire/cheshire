#!/usr/bin/env python3
# Reference trace of the vLLM-Omni WS protocol /v1/audio/speech/stream through
# tts-ru-prep: prints EVERY frame (text in full, binary ones by size).
# Usage: python3 tts_probe.py URL [voice]
#   URL, for example wss://tts.example.lan/v1/audio/speech/stream
import asyncio, json, sys, websockets

if len(sys.argv) < 2:
    sys.exit("usage: tts_probe.py URL [voice]")
URL = sys.argv[1]
VOICE = sys.argv[2] if len(sys.argv) > 2 else ""

async def main():
    async with websockets.connect(URL, max_size=None, open_timeout=15) as ws:
        cfg = {
            "type": "session.config",
            "language": "",
            "split_granularity": "none",
            "response_format": "pcm",
            "sample_rate": 24000,
            "stream_audio": True,
            "stress": True,
        }
        if VOICE:
            cfg["voice"] = VOICE
        print(">>", json.dumps(cfg, ensure_ascii=False))
        await ws.send(json.dumps(cfg))
        await ws.send(json.dumps({"type": "input.text", "text": "Проверка связи."}))
        await ws.send(json.dumps({"type": "input.done"}))
        total = 0
        try:
            async for msg in asyncio.timeout_at(asyncio.get_running_loop().time() + 60, ws):
                if isinstance(msg, bytes):
                    total += len(msg)
                    print(f"<< binary {len(msg)} bytes (total {total})")
                else:
                    print("<<", msg)
        except (TimeoutError, asyncio.TimeoutError):
            print(f"-- timeout, total PCM {total} bytes")
        print(f"TOTAL: {total} bytes of PCM ({total/2/24000:.2f} s of sound)")

asyncio.run(main())
