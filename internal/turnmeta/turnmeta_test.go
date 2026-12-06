package turnmeta

import "testing"

func TestRoundTrip(t *testing.T) {
	in := Turn{DeviceID: "STATION-1", Station: "Bedroom", Room: "bedroom", PersonID: "p1", Person: "Glasha",
		Child: true, TimeZone: "Europe/Berlin", Language: "ru"}
	got, ok, err := From(map[string]any{Key: in.Map()})
	if err != nil || !ok || got != in {
		t.Fatalf("%+v %v %v", got, ok, err)
	}
	if _, ok, err := From(map[string]any{}); ok || err != nil {
		t.Fatal("missing key is not an error")
	}
	if _, _, err := From(map[string]any{Key: "a string"}); err == nil {
		t.Fatal("garbage under the key is an error")
	}
	anon := in.WithoutPerson()
	if anon.PersonID != "" || anon.Person != "" || anon.Child || anon.DeviceID != in.DeviceID {
		t.Fatalf("WithoutPerson: %+v", anon)
	}
	if m := (Turn{Room: "kitchen"}).Map(); len(m) != 1 || m["room"] != "kitchen" {
		t.Fatalf("empty fields in _meta: %v", m)
	}
	if !(Turn{}).Empty() || in.Empty() {
		t.Fatal("Empty")
	}
}
