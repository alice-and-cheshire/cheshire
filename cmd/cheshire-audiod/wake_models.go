// wake_models.go: extra wake words («Яндекс», «Ясмина»).
package main

import "github.com/alice-and-cheshire/cheshire/internal/audio/yevil"

// wakeModel is an extra wake word with an independent spotter. A shared
// MultiConf is not used: events of different words must not mix with «Алиса».
type wakeModel struct {
	word string
	sp   spotterFace
}

// feedWakeExtras hands out the interleaved feed already built: no second
// read of a VQE channel within the same period.
func (e *engine) feedWakeExtras(pcm []int16) {
	for _, model := range e.wakeExtras {
		if _, err := model.sp.Submit(pcm); err != nil {
			e.fault("extra wake "+model.word, err, false)
			continue
		}
		if err := drainSpotter(model.sp, func(ev yevil.Event) bool {
			if ev.IsConfirmedActivation() {
				e.openWake(model.word)
				return true
			}
			e.countSubhit(model.word, ev)
			e.log.Debug("extra wake event", "word", model.word, "event", ev.String())
			return false
		}); err != nil {
			e.fault("extra wake "+model.word, err, false)
		}
	}
}
