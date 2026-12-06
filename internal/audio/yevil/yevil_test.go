package yevil

import "testing"

func TestEventConstants(t *testing.T) {
	// The enum values were read from a running station with event_id_to_str
	// (cmd/yevil-check, 2026-10-25, firmware .50); see docs/hardware.md.
	values := map[Event]string{
		EventNeedMoreDataFirst:      "EVENT_NEED_MORE_DATA_FOR_1ST_STAGE",
		EventSubhit:                 "EVENT_SUBHIT",
		EventConfirmationFirstStage: "EVENT_CONFIRMATION_1ST_STAGE",
		EventFirstStageHit:          "EVENT_1ST_STAGE_HIT",
		EventNeedMoreDataSecond:     "EVENT_NEED_MORE_DATA_FOR_2ND_STAGE",
		EventConfirmationNPU:        "EVENT_CONFIRMATION_2ND_STAGE",
		EventRejectionNPU:           "EVENT_REJECTION_2ND_STAGE",
		EventFinish:                 "EVENT_FINISH",
		EventActivationSeamless:     "EVENT_ACTIVATION_SEAMLESS",
		EventNeedMoreDataSeamVAD:    "EVENT_NEED_MORE_DATA_FOR_SEAM_VAD",
	}
	for ev, name := range values {
		if got := ev.String(); got != name {
			t.Errorf("Event(%d).String() = %q, want %q", int(ev), got, name)
		}
	}
	// Live numbering: 0..9 without gaps, confirmed activation = 5.
	for i, ev := range []Event{EventNeedMoreDataFirst, EventSubhit, EventConfirmationFirstStage,
		EventFirstStageHit, EventNeedMoreDataSecond, EventConfirmationNPU, EventRejectionNPU,
		EventFinish, EventActivationSeamless, EventNeedMoreDataSeamVAD} {
		if int(ev) != i {
			t.Errorf("Event #%d has value %d: the numbering read from the station is broken", i, int(ev))
		}
	}
	if EventConfirmationNPU.IsConfirmedActivation() != true {
		t.Error("EventConfirmationNPU must be a confirmed activation")
	}
	if EventSubhit.IsConfirmedActivation() {
		t.Error("EventSubhit is not a confirmed activation")
	}
	if Event(-1).String() != "EVENT_UNKNOWN" || Event(42).String() != "EVENT_UNKNOWN" {
		t.Error("unknown events must be called EVENT_UNKNOWN")
	}
}

func TestOutputChannelTypes(t *testing.T) {
	// VQE channel types were read from the device (design.md §4.4).
	for _, tc := range []struct {
		t OutputChannelType
		v int
	}{{OutputProcessedMic, 1}, {OutputMixed, 2}, {OutputLoopback, 4}, {OutputAECSpeech, 6}, {OutputOmniGain, 9}} {
		if int(tc.t) != tc.v {
			t.Errorf("channel type %v = %d, want %d", tc.t, int(tc.t), tc.v)
		}
	}
}

func TestCommModes(t *testing.T) {
	// Values from the disassembler, checked by a live probe (2026-11-29).
	if CommNone != 0 || CommRegularCall != 1 {
		t.Fatalf("communication modes %d/%d", CommNone, CommRegularCall)
	}
}
