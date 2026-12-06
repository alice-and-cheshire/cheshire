package leds

import (
	"sort"
	"time"
)

// The registry of scenes by name: the single point of choice for the speaker's environment
// (CHESHIRE_LED_SCENE) and the hub's LedScene directive. The names are stable and
// must not change: they go out to the speakers over OTA.

// sceneByName is the table of constructors. The order in Presets() is alphabetical.
var sceneByName = map[string]func() Scene{
	// semantics of the voice cycle
	"off":      func() Scene { return NewOffScene() },
	"idle":     func() Scene { return NewIdleScene(Cyan) },
	"steady":   func() Scene { return NewSteadyScene(Cyan) },
	"listen":   func() Scene { return NewListenScene(Cyan) },
	"thinking": func() Scene { return NewThinkingScene(Cyan) },
	"speaking": func() Scene { return NewSpeakingScene(Cyan) },
	"error":    func() Scene { return NewErrorScene(Red) },
	"muted":    func() Scene { return NewMutedScene() },
	"ringing":  func() Scene { return NewRingingScene(Gold) },
	"offline":  func() Scene { return NewOfflineScene() },

	// presets
	"comet":   func() Scene { return NewCometScene(Cyan) },
	"rainbow": func() Scene { return NewRainbowSpinScene() },
	"chase":   func() Scene { return NewChaseScene() },
	"police":  func() Scene { return NewPoliceScene() },
	"fire":    func() Scene { return NewFireScene() },
	"aurora":  func() Scene { return NewAuroraScene() },
	"blink":   func() Scene { return NewBlinkScene(White) },
	"pulse":   func() Scene { return NewPulseScene(Cyan) },
	"rain":    func() Scene { return NewRainScene() },
	"sparkle": func() Scene { return NewSparkleScene() },

	// answer colours, the hub's LedScene.for_answer directive
	"joy":     func() Scene { return NewMoodScene(0xFFC400, 0xFF6A00, 2500*time.Millisecond, 1100*time.Millisecond) },
	"joke":    func() Scene { return NewRainbowSpinScene() },
	"tender":  func() Scene { return NewMoodScene(0xFF4F9A, 0xB45CFF, 5*time.Second, 2200*time.Millisecond) },
	"sad":     func() Scene { return NewMoodScene(0x1F3CFF, 0x5A2DBF, 7*time.Second, 2600*time.Millisecond) },
	"alarm":   func() Scene { return NewMoodScene(0xFF2A00, 0xFF8A00, 1500*time.Millisecond, 600*time.Millisecond) },
	"success": func() Scene { return NewMoodScene(0x10E060, 0x80F020, 3*time.Second, 1100*time.Millisecond) },
	"wonder":  func() Scene { return NewMoodScene(0x7A3CFF, 0x00C8FF, 4*time.Second, 1400*time.Millisecond) },
	"cold":    func() Scene { return NewMoodScene(0xBFEFFF, 0x3CA0FF, 6*time.Second, 1800*time.Millisecond) },

	// pride flags
	"pride":   func() Scene { return NewPrideScene() },
	"trans":   func() Scene { return NewTransScene() },
	"bi":      func() Scene { return NewBiScene() },
	"pan":     func() Scene { return NewPanScene() },
	"enby":    func() Scene { return NewEnbyScene() },
	"ace":     func() Scene { return NewAceScene() },
	"fluid":   func() Scene { return NewFluidScene() },
	"lesbian": func() Scene { return NewLesbianScene() },
}

// White is white for the blink preset (the package's colour API did not have it).
const White RGB = 0xFFF8F0

// SceneByName returns a scene by its registry name; false if the name is unknown.
func SceneByName(name string) (Scene, bool) {
	f, ok := sceneByName[name]
	if !ok {
		return nil, false
	}
	return f(), true
}

// Presets returns the sorted list of scene names (for logs and hints).
func Presets() []string {
	out := make([]string, 0, len(sceneByName))
	for name := range sceneByName {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
