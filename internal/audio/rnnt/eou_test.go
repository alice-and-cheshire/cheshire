package rnnt

import "testing"

func TestEOUFrameRangesDoNotRepeatContext(t *testing.T) {
	cases := []struct {
		name       string
		output     int
		newFrames  int
		wantRanges int
		wantTotal  int
		wantLast   [2]int
	}{
		{"first chunk", 10, 52, 10, 40, [2]int{36, 40}},
		{"next chunk", 10, 40, 10, 40, [2]int{36, 40}},
		{"incomplete tail", 6, 21, 6, 21, [2]int{20, 21}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ranges := eouFrameRanges(tc.output, tc.newFrames)
			if len(ranges) != tc.wantRanges {
				t.Fatalf("ranges=%d", len(ranges))
			}
			total := 0
			for _, bounds := range ranges {
				total += bounds[1] - bounds[0]
			}
			if total != tc.wantTotal || ranges[len(ranges)-1] != tc.wantLast {
				t.Fatalf("total=%d last=%v", total, ranges[len(ranges)-1])
			}
		})
	}
}
