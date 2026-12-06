// tts-probe is a reference trace of the vLLM-Omni WS protocol /v1/audio/speech/stream
// through tts-ru-prep: it prints every frame (events in full, binary ones by
// size). It runs from anywhere (the station, a Mac, a pod in the cluster):
//
//	tts-probe [url] [voice]
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/gorilla/websocket"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: tts-probe wss://tts.example.lan/v1/audio/speech/stream [voice]")
		os.Exit(2)
	}
	url := os.Args[1]
	voice := ""
	if len(os.Args) > 2 {
		voice = os.Args[2]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	conn, _, err := websocket.DefaultDialer.DialContext(ctx, url, nil)
	if err != nil {
		fmt.Println("dial:", err)
		os.Exit(1)
	}
	defer func() { _ = conn.Close() }()

	cfg := map[string]any{
		"type":              "session.config",
		"language":          "Russian",
		"split_granularity": "none",
		"response_format":   "pcm",
		"sample_rate":       24000,
		"stream_audio":      true,
		"stress":            true,
	}
	if voice != "" {
		cfg["voice"] = voice
	}
	for _, msg := range []map[string]any{
		cfg,
		{"type": "input.text", "text": "Проверка связи."},
		{"type": "input.done"},
	} {
		fmt.Println(">>", msg)
		if err := conn.WriteJSON(msg); err != nil {
			fmt.Println("write:", err)
			os.Exit(1)
		}
	}

	total := 0
	deadline := time.Now().Add(55 * time.Second)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		mt, data, err := conn.ReadMessage()
		if err != nil {
			fmt.Println("read:", err)
			break
		}
		switch mt {
		case websocket.BinaryMessage:
			total += len(data)
			fmt.Printf("<< binary %d bytes (total %d)\n", len(data), total)
		default:
			fmt.Printf("<< %s\n", data)
		}
	}
	fmt.Printf("TOTAL: %d bytes of PCM (%.2f s of sound)\n", total, float64(total)/2/24000)
}
