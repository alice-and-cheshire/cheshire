package reports

import "testing"

func TestStatus(t *testing.T) {
	for s, want := range map[Status][2]bool{Draft: {true, true}, Failed: {true, true}, Sent: {true, false},
		Discarded: {true, false}, "lost": {false, false}} {
		if s.Valid() != want[0] || s.Editable() != want[1] {
			t.Errorf("%s: valid %v editable %v", s, s.Valid(), s.Editable())
		}
	}
}
