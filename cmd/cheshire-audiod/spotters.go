// spotters.go: common parsing of spotter events.
package main

import "github.com/alice-and-cheshire/cheshire/internal/audio/yevil"

// drainSpotter reads spotter events until the queue is empty or onEvent says
// "enough" (true): after a confirmation the rest of this tick is not needed. One loop
// for all models instead of six copies.
func drainSpotter(sp spotterFace, onEvent func(ev yevil.Event) (stop bool)) error {
	for {
		ev, ok, err := sp.Next()
		if err != nil {
			return err
		}
		if !ok || onEvent(ev) {
			return nil
		}
	}
}
