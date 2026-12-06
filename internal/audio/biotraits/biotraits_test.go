package biotraits

import (
	"encoding/binary"
	"errors"
	"math"
	"testing"
)

// fakeClf is a classifier without a model: it checks the input norm and returns the score.
type fakeClf struct {
	score  float32
	norm   float64
	err    error
	closed bool
}

func (f *fakeClf) SetInput(_ int, data []byte) error {
	if len(data) != 4*Dim {
		return errors.New("input size")
	}
	var s float64
	for i := 0; i < len(data); i += 4 {
		v := float64(math.Float32frombits(binary.LittleEndian.Uint32(data[i:])))
		s += v * v
	}
	f.norm = math.Sqrt(s)
	return nil
}
func (f *fakeClf) Invoke() error { return f.err }
func (f *fakeClf) Output(int) ([]byte, error) {
	out := make([]byte, 4)
	binary.LittleEndian.PutUint32(out, math.Float32bits(f.score))
	return out, nil
}
func (f *fakeClf) Close() error { f.closed = true; return nil }

// Synthetic configs: the values are made up, the test cares only about the thresholds.
var (
	testAge    = Config{ModelVersion: "test-age-1", Threshold: 0.7, ConfidenceThreshold: 0.2}
	testGender = Config{ModelVersion: "test-gender-1", Threshold: 0.45}
)

func unit() []float32 {
	v := make([]float32, Dim)
	v[3] = 1
	return v
}

// The classifier input is the voiceprint with norm sqrt(512), as in the stock
// NormalizedMeanVector, not an L2 unit vector.
func TestTraitsInputHasStockNorm(t *testing.T) {
	age, gender := &fakeClf{score: 0.01}, &fakeClf{score: 0.99}
	c := newClassifier(age, gender, testAge, testGender)
	tr, err := c.Traits(unit())
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(age.norm-math.Sqrt(Dim)) > 1e-3 || math.Abs(gender.norm-math.Sqrt(Dim)) > 1e-3 {
		t.Fatalf("input norms %v %v", age.norm, gender.norm)
	}
	if tr.Child || !tr.Female || !tr.AdultConfident || tr.ModelVersion != "test-age-1+test-gender-1" {
		t.Fatalf("%+v", tr)
	}
}

func TestTraitsThresholds(t *testing.T) {
	cases := []struct {
		child, female     float32
		isChild, isFemale bool
		adultConfident    bool
	}{
		{0.71, 0.46, true, true, false},
		{0.7, 0.45, false, false, false}, // strictly above the threshold
		{0.19, 0.1, false, false, true},
		{0.3, 0.9, false, true, false},
	}
	for _, tc := range cases {
		c := newClassifier(&fakeClf{score: tc.child}, &fakeClf{score: tc.female}, testAge, testGender)
		tr, err := c.Traits(unit())
		if err != nil {
			t.Fatal(err)
		}
		if tr.Child != tc.isChild || tr.Female != tc.isFemale || tr.AdultConfident != tc.adultConfident {
			t.Errorf("%v/%v: %+v", tc.child, tc.female, tr)
		}
	}
}

func TestTraitsErrors(t *testing.T) {
	c := newClassifier(&fakeClf{score: float32(math.NaN())}, &fakeClf{}, testAge, testGender)
	if _, err := c.Traits(unit()); !errors.Is(err, ErrNotNumber) {
		t.Fatalf("NaN: %v", err)
	}
	c = newClassifier(&fakeClf{}, &fakeClf{err: errors.New("invoke")}, testAge, testGender)
	if _, err := c.Traits(unit()); err == nil {
		t.Fatal("invoke error")
	}
	if _, err := c.Traits(make([]float32, 10)); err == nil {
		t.Fatal("length")
	}
	if _, err := c.Traits(make([]float32, Dim)); err == nil {
		t.Fatal("zero")
	}
	age, gender := &fakeClf{}, &fakeClf{}
	_ = newClassifier(age, gender, testAge, testGender).Close()
	if !age.closed || !gender.closed {
		t.Fatal("close")
	}
}

// Classifier config.json: synthetic values in the format of the station's file.
func TestParseConfig(t *testing.T) {
	c, err := parseConfig("age", []byte(`{"model_version": "test-age-1", "threshold": 0.7, "confidence_threshold": 0.2}`))
	if err != nil || c != testAge {
		t.Fatalf("%+v %v", c, err)
	}
	g, err := parseConfig("gender", []byte(`{"model_version": "test-gender-1", "threshold": 0.45}`))
	if err != nil || g != testGender {
		t.Fatalf("%+v %v", g, err)
	}
	if _, err := parseConfig("x", []byte(`{"threshold": 1.5}`)); err == nil {
		t.Fatal("threshold outside (0,1)")
	}
	if _, err := parseConfig("x", []byte(`{`)); err == nil {
		t.Fatal("garbage")
	}
}
