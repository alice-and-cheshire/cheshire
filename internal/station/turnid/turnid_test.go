package turnid

import "testing"

func TestCounterStartsAboveAudiodSpace(t *testing.T) {
	var c Counter
	if got := c.Next(); got != StationBase {
		t.Fatalf("first ID %d, want %d", got, StationBase)
	}
	if got := c.Next(); got != StationBase+1 {
		t.Fatalf("second ID %d", got)
	}
	if !IsStation(StationBase) || IsStation(StationBase-1) || IsStation(1) {
		t.Fatal("range boundary")
	}
}

// Overflow goes neither to 0 ("no turn") nor into audiod's range.
func TestCounterWrapsToStationBase(t *testing.T) {
	c := Counter{last: ^uint32(0) - 1}
	if got := c.Next(); got != ^uint32(0) {
		t.Fatalf("second to last: %d", got)
	}
	if got := c.Next(); got != StationBase {
		t.Fatalf("after overflow %d, want %d", got, StationBase)
	}
}
