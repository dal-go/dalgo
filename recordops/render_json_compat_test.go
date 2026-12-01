package recordops

import (
	jsonv1 "encoding/json"
	"testing"
)

func TestRenderJSONPreservesLegacyWireValues(t *testing.T) {
	var nilMap map[string]any
	var nilSlice []any
	fields := []FieldValue{
		{Name: "empty string", Value: ""},
		{Name: "empty map", Value: map[string]any{}},
		{Name: "empty slice", Value: []any{}},
		{Name: "nil map", Value: nilMap},
		{Name: "nil slice", Value: nilSlice},
		{Name: "nested", Value: map[string]any{"z": 1, "a": map[string]any{"y": 2, "b": "<html>"}}},
		{Name: "absent", Absent: true},
	}
	diff := IDDiff[string]{ID: "record", Baseline: &RecordSnapshot{Fields: fields}}
	want, err := jsonv1.MarshalIndent(map[string][]IDDiff[string]{"records": {diff}}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	// Repeated renders expose map iteration changes; the byte oracle also
	// fixes nested key order, omitted nil interfaces, escaping and empty values.
	for range 50 {
		got, err := RenderJSON(singleIDDiffStream(diff), "records")
		if err != nil {
			t.Fatal(err)
		}
		if got != string(want) {
			t.Fatalf("JSON wire format changed:\ngot %s\nwant %s", got, want)
		}
	}
}
