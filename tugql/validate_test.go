package tugql

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"
)

// compileSchema compiles the generated TugQL JSON Schema for validation.
func compileSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(SchemaJSON()))
	if err != nil {
		t.Fatalf("UnmarshalJSON schema: %v", err)
	}
	if err := c.AddResource(SchemaID, doc); err != nil {
		t.Fatalf("AddResource: %v", err)
	}
	sch, err := c.Compile(SchemaID)
	if err != nil {
		t.Fatalf("Compile schema: %v", err)
	}
	return sch
}

// validateTugQL validates a TugQL YAML document against the compiled schema. It
// normalizes the YAML to JSON-native types (string keys, float64 numbers) so
// the validator sees the same value space the schema describes.
func validateTugQL(sch *jsonschema.Schema, tugqlYAML []byte) error {
	var asYAML any
	if err := yaml.Unmarshal(tugqlYAML, &asYAML); err != nil {
		return fmt.Errorf("not YAML: %w", err)
	}
	jsonBytes, err := json.Marshal(asYAML)
	if err != nil {
		return fmt.Errorf("to JSON: %w", err)
	}
	var doc any
	if err := json.Unmarshal(jsonBytes, &doc); err != nil {
		return fmt.Errorf("from JSON: %w", err)
	}
	return sch.Validate(doc)
}

// TestSerializedValidatesAgainstSchema asserts every TugQL document produced by
// Serialize for an in-scope query validates against the generated schema, so the
// schema and the serializer cannot drift.
func TestSerializedValidatesAgainstSchema(t *testing.T) {
	sch := compileSchema(t)
	for name, q := range roundTripCases() {
		t.Run(name, func(t *testing.T) {
			data, err := Serialize(q)
			if err != nil {
				t.Fatalf("Serialize: %v", err)
			}
			if err := validateTugQL(sch, data); err != nil {
				t.Fatalf("serialized TugQL failed schema validation: %v\nYAML:\n%s", err, data)
			}
		})
	}
}

// TestSchemaRejectsInvalid guards that the schema is not vacuously permissive.
func TestSchemaRejectsInvalid(t *testing.T) {
	sch := compileSchema(t)
	invalid := map[string]string{
		"missing from":              "columns:\n  - field: name\n",
		"empty schema":              "from:\n  schema: ''\n  name: users\n",
		"unknown from key":          "from:\n  namespace: main\n  name: users\n",
		"unknown operator":          "from:\n  name: users\nwhere:\n  op: \"!=\"\n  left:\n    field: a\n  right:\n    value: 1\n",
		"unknown top key":           "from:\n  name: users\nbogus: 1\n",
		"empty expression":          "from:\n  name: users\ncolumns:\n  - as: x\n",
		"empty wildcard exclusions": "from:\n  name: users\ncolumns:\n  - wildcard:\n      exclude: []\n",
		"wildcard mixed with field": "from:\n  name: users\ncolumns:\n  - field: id\n    wildcard:\n      exclude: [email]\n",
		"wildcard with alias":       "from:\n  name: users\ncolumns:\n  - wildcard:\n      exclude: [email]\n    as: rest\n",
		"empty field source":        "from: {name: users}\ncolumns: [{field: id, source: ''}]\n",
		"wildcard sibling source":   "from: {name: users}\ncolumns: [{source: u, wildcard: {exclude: [email]}}]\n",
	}
	for name, doc := range invalid {
		t.Run(name, func(t *testing.T) {
			if err := validateTugQL(sch, []byte(doc)); err == nil {
				t.Fatalf("expected schema to reject %q", name)
			}
		})
	}
}
