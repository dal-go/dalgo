package tugql

import (
	"bytes"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"sort"

	"gopkg.in/yaml.v3"
)

// SchemaID is the canonical $id of the published TugQL JSON Schema.
const SchemaID = "https://dal-go.github.io/tugql/schema.json"

// schemaDocument builds the JSON Schema (draft 2020-12) describing the in-scope
// TugQL YAML, derived from the tugql Go shape types and the in-scope operator set
// (the single source of truth). It is rendered to schema.json and schema.yaml by
// the gen-schema command and re-derived by the freshness test, so the committed
// schema cannot drift from the types.
func schemaDocument() map[string]any {
	scalar := map[string]any{"type": []any{"string", "number", "boolean", "null"}}
	exprProps := map[string]any{
		"field":     map[string]any{"type": "string"},
		"source":    map[string]any{"type": "string", "minLength": 1},
		"value":     scalar,
		"values":    map[string]any{"type": "array", "items": scalar},
		"param":     map[string]any{"type": "string", "pattern": "^[A-Za-z_][A-Za-z0-9_]*(\\.[A-Za-z_][A-Za-z0-9_]*)*$"},
		"star":      map[string]any{"const": true},
		"aggregate": map[string]any{"$ref": "#/$defs/aggregate"},
		"binary":    map[string]any{"$ref": "#/$defs/binary"},
		"query":     map[string]any{"$ref": "#/$defs/queryDocument"},
	}
	exprOneOf := []any{
		map[string]any{"required": []any{"field"}},
		map[string]any{"required": []any{"value"}, "not": map[string]any{"required": []any{"source"}}},
		map[string]any{"required": []any{"values"}, "not": map[string]any{"required": []any{"source"}}},
		map[string]any{"required": []any{"param"}, "not": map[string]any{"required": []any{"source"}}},
		map[string]any{"required": []any{"star"}, "not": map[string]any{"required": []any{"source"}}},
		map[string]any{"required": []any{"aggregate"}, "not": map[string]any{"required": []any{"source"}}},
		map[string]any{"required": []any{"binary"}, "not": map[string]any{"required": []any{"source"}}},
		map[string]any{"required": []any{"query"}, "not": map[string]any{"required": []any{"source"}}},
	}
	// A column is either an expression plus optional alias, or a wildcard
	// projection. An order is an expression plus the optional direction.
	columnProps := mergeProps(exprProps, map[string]any{
		"as":       map[string]any{"type": "string"},
		"wildcard": map[string]any{"$ref": "#/$defs/wildcardProjection"},
	})
	orderProps := mergeProps(exprProps, map[string]any{"desc": map[string]any{"type": "boolean"}})
	columnOneOf := make([]any, 0, len(exprOneOf)+1)
	for _, form := range exprOneOf {
		columnOneOf = append(columnOneOf, map[string]any{
			"allOf": []any{
				form,
				map[string]any{"not": map[string]any{"required": []any{"wildcard"}}},
			},
		})
	}
	columnOneOf = append(columnOneOf, map[string]any{
		"required": []any{"wildcard"},
		"not": map[string]any{"anyOf": []any{
			map[string]any{"required": []any{"field"}},
			map[string]any{"required": []any{"value"}},
			map[string]any{"required": []any{"values"}},
			map[string]any{"required": []any{"param"}},
			map[string]any{"required": []any{"star"}},
			map[string]any{"required": []any{"aggregate"}},
			map[string]any{"required": []any{"binary"}},
			map[string]any{"required": []any{"query"}},
			map[string]any{"required": []any{"source"}},
			map[string]any{"required": []any{"as"}},
		}},
	})

	defs := map[string]any{
		"from": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"not":                  map[string]any{"required": []any{"alias", "as"}},
			"properties": map[string]any{
				"database": map[string]any{"type": "string", "minLength": 1},
				"scan":     map[string]any{"type": "object", "additionalProperties": false, "required": []any{"orderBy", "limit"}, "properties": map[string]any{"orderBy": map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"$ref": "#/$defs/order"}}, "limit": map[string]any{"type": "integer", "minimum": 1}}},
				"schema":   map[string]any{"type": "string", "minLength": 1},
				"name":     map[string]any{"type": "string", "minLength": 1},
				"alias":    map[string]any{"type": "string"},
				"as":       map[string]any{"type": "string"},
				"query":    map[string]any{"$ref": "#/$defs/queryDocument"},
				"joins":    map[string]any{"type": "array", "items": map[string]any{"$ref": "#/$defs/join"}},
			},
			"oneOf": []any{
				map[string]any{"required": []any{"name"}, "not": map[string]any{"required": []any{"query"}}},
				map[string]any{"required": []any{"query"}, "not": map[string]any{"required": []any{"name"}}},
			},
		},
		"join": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []any{"from", "on"},
			"properties": map[string]any{
				"type":  map[string]any{"enum": []any{"inner", "left"}},
				"from":  map[string]any{"$ref": "#/$defs/from"},
				"hints": map[string]any{"$ref": "#/$defs/joinHints"},
				"on": map[string]any{
					"type": "array", "minItems": 1,
					"items": map[string]any{"$ref": "#/$defs/joinComparison"},
				},
			},
		},
		"joinHints": map[string]any{
			"type": "object", "additionalProperties": false,
			"required": []any{"algorithms"},
			"properties": map[string]any{
				"algorithms": map[string]any{
					"type": "array", "minItems": 1, "uniqueItems": true,
					"items": map[string]any{"enum": []any{"hash", "merge", "lookup", "batchedLookup", "nestedLoop"}},
				},
			},
		},
		"joinComparison": map[string]any{
			"type": "object", "additionalProperties": false,
			"required": []any{"op", "left", "right"},
			"properties": map[string]any{
				"op":    map[string]any{"enum": []any{"==", "eq"}},
				"left":  map[string]any{"$ref": "#/$defs/qualifiedField"},
				"right": map[string]any{"$ref": "#/$defs/qualifiedField"},
			},
		},
		"qualifiedField": map[string]any{
			"type": "object", "additionalProperties": false,
			"required": []any{"field", "source"},
			"properties": map[string]any{
				"field":  map[string]any{"type": "string", "minLength": 1},
				"source": map[string]any{"type": "string", "minLength": 1},
			},
		},
		"fieldOrder": map[string]any{
			"type": "object", "additionalProperties": false,
			"required": []any{"field"},
			"properties": map[string]any{
				"field":  map[string]any{"type": "string", "minLength": 1},
				"source": map[string]any{"type": "string", "minLength": 1},
				"desc":   map[string]any{"type": "boolean"},
			},
		},
		"expression": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties":           exprProps,
			"oneOf":                exprOneOf,
		},
		"aggregate": map[string]any{
			"type": "object", "additionalProperties": false,
			"required": []any{"function", "args"},
			"properties": map[string]any{
				"function": map[string]any{"enum": []any{"count", "sum", "avg", "min", "max", "first", "last"}},
				"distinct": map[string]any{"type": "boolean"},
				"args":     map[string]any{"type": "array", "minItems": 1, "maxItems": 1, "items": map[string]any{"$ref": "#/$defs/expression"}},
				"orderBy":  map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"$ref": "#/$defs/fieldOrder"}},
			},
		},
		"binary": map[string]any{
			"type": "object", "additionalProperties": false,
			"required": []any{"op", "left", "right"},
			"properties": map[string]any{
				"op":    map[string]any{"enum": []any{"+", "-", "*", "/"}},
				"left":  map[string]any{"$ref": "#/$defs/expression"},
				"right": map[string]any{"$ref": "#/$defs/expression"},
			},
		},
		"wildcardProjection": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []any{"exclude"},
			"properties": map[string]any{
				"source": map[string]any{"type": "string", "minLength": 1},
				"exclude": map[string]any{
					"type":     "array",
					"minItems": 1,
					"items":    map[string]any{"type": "string", "minLength": 1},
				},
			},
		},
		"column": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties":           columnProps,
			"oneOf":                columnOneOf,
		},
		"order": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties":           orderProps,
			"oneOf":                exprOneOf,
		},
		"comparison": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []any{"op", "left", "right"},
			"properties": map[string]any{
				"op":    map[string]any{"enum": comparisonOpEnum()},
				"left":  map[string]any{"$ref": "#/$defs/expression"},
				"right": map[string]any{"$ref": "#/$defs/expression"},
			},
		},
		"group": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"and": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/$defs/condition"}},
				"or":  map[string]any{"type": "array", "items": map[string]any{"$ref": "#/$defs/condition"}},
			},
			"oneOf": []any{
				map[string]any{"required": []any{"and"}},
				map[string]any{"required": []any{"or"}},
			},
		},
		"exists": map[string]any{
			"type": "object", "additionalProperties": false, "required": []any{"query"},
			"properties": map[string]any{"query": map[string]any{"$ref": "#/$defs/queryDocument"}},
		},
		"condition": map[string]any{
			"oneOf": []any{
				map[string]any{"$ref": "#/$defs/comparison"},
				map[string]any{"$ref": "#/$defs/group"},
				map[string]any{"type": "object", "additionalProperties": false, "required": []any{"exists"}, "properties": map[string]any{"exists": map[string]any{"$ref": "#/$defs/exists"}}},
				map[string]any{"type": "object", "additionalProperties": false, "required": []any{"notExists"}, "properties": map[string]any{"notExists": map[string]any{"$ref": "#/$defs/exists"}}},
				map[string]any{"type": "object", "additionalProperties": false, "required": []any{"isNull"}, "properties": map[string]any{"isNull": map[string]any{"$ref": "#/$defs/expression"}}},
				map[string]any{"type": "object", "additionalProperties": false, "required": []any{"isNotNull"}, "properties": map[string]any{"isNotNull": map[string]any{"$ref": "#/$defs/expression"}}},
			},
		},
	}

	queryProperties := map[string]any{
		"as":      map[string]any{"type": "string", "minLength": 1},
		"from":    map[string]any{"$ref": "#/$defs/from"},
		"where":   map[string]any{"$ref": "#/$defs/condition"},
		"groupBy": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/$defs/expression"}},
		"money": map[string]any{"type": "object", "additionalProperties": false, "required": []any{"minorUnitScale", "divisionScale", "rounding"}, "properties": map[string]any{
			"minorUnitScale": map[string]any{"type": "integer", "minimum": 0, "maximum": 18},
			"divisionScale":  map[string]any{"type": "integer", "minimum": 0, "maximum": 18},
			"rounding":       map[string]any{"const": "halfEven"},
		}},
		"having":  map[string]any{"$ref": "#/$defs/condition"},
		"orderBy": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/$defs/order"}},
		"limit":   map[string]any{"type": "integer", "minimum": 0},
		"offset":  map[string]any{"type": "integer", "minimum": 0},
		"columns": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/$defs/column"}},
	}
	defs["queryDocument"] = map[string]any{"type": "object", "additionalProperties": false, "required": []any{"from"}, "properties": queryProperties}

	return map[string]any{
		"$schema":     "https://json-schema.org/draft/2020-12/schema",
		"$id":         SchemaID,
		"title":       "TugQL",
		"description": "YAML serialization of dalgo's dal.StructuredQuery (core relational read-only subset).",
		"$ref":        "#/$defs/queryDocument",
		"$defs":       defs,
	}
}

func mergeProps(a, b map[string]any) map[string]any {
	out := make(map[string]any, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// comparisonOpEnum returns the in-scope comparison operators (sorted) as the
// schema enum, derived from inScopeComparisonOps so the schema tracks the code.
func comparisonOpEnum() []any {
	ops := make([]string, 0, len(inScopeComparisonOps))
	for op := range inScopeComparisonOps {
		ops = append(ops, string(op))
	}
	sort.Strings(ops)
	enum := make([]any, len(ops))
	for i, op := range ops {
		enum[i] = op
	}
	return enum
}

// SchemaJSON renders the TugQL JSON Schema as canonical, indented JSON. The
// schema document holds only strings, bools, ints, slices and maps, so
// marshaling cannot fail.
func SchemaJSON() []byte {
	b, _ := json.Marshal(schemaDocument(), jsonv1.DefaultOptionsV1(), jsontext.WithIndent("  "), json.Deterministic(true))
	return append(b, '\n')
}

// SchemaYAML renders the TugQL JSON Schema as canonical YAML (identical content).
func SchemaYAML() []byte {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	_ = enc.Encode(schemaDocument())
	_ = enc.Close()
	return buf.Bytes()
}
