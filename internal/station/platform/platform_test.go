package platform

import (
	"os"
	"testing"
)

func only(paths ...string) Exists {
	set := map[string]bool{}
	for _, p := range paths {
		set[p] = true
	}
	return func(p string) bool { return set[p] }
}

func TestDetect(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		want  Platform
	}{
		{"midi", []string{FramebufferPath, I2CPath, ClockProbePath, LightSensorPath},
			Platform{Name: Midi, ClockDisplay: true, LED: LEDFramebuffer, LightSensor: true}},
		// the Mini has i2c but no clock and no sensor: the display does not start at all
		{"mini", []string{I2CPath}, Platform{Name: Mini, LED: LEDBCT3236}},
		{"dev", nil, Platform{Name: Unknown}},
		{"unknown with clock", []string{ClockProbePath}, Platform{Name: Unknown, ClockDisplay: true}},
	}
	for _, c := range cases {
		if got := Detect(only(c.files...)); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestLEDString(t *testing.T) {
	if LEDFramebuffer.String() != "framebuffer" || LEDBCT3236.String() != "bct3236" || LEDNone.String() != "none" {
		t.Fatal("LED names")
	}
}

func TestFileExists(t *testing.T) {
	if !FileExists(".") || FileExists("/nonexistent/cheshire") {
		t.Fatal("FileExists")
	}
}

func TestModel(t *testing.T) {
	read := func(want string) func(string) ([]byte, error) {
		return func(p string) ([]byte, error) {
			if p != ModelPath || want == "" {
				return nil, os.ErrNotExist
			}
			return []byte(want), nil
		}
	}
	if got := Model(read("Example SoC board\x00")); got != "Example SoC board" {
		t.Fatalf("%q", got)
	}
	if got := Model(read("")); got != "" {
		t.Fatalf("without device tree: %q", got)
	}
}
