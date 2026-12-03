package tugql

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// document is the YAML representation of an in-scope dal.StructuredQuery.
// Field order here defines the canonical key order of a TugQL YAML document.
type document struct {
	As      string      `yaml:"as,omitempty"`
	From    fromYAML    `yaml:"from"`
	Where   *condYAML   `yaml:"where,omitempty"`
	GroupBy []exprYAML  `yaml:"groupBy,omitempty"`
	Money   *moneyYAML  `yaml:"money,omitempty"`
	Having  *condYAML   `yaml:"having,omitempty"`
	OrderBy []orderYAML `yaml:"orderBy,omitempty"`
	Limit   int         `yaml:"limit,omitempty"`
	Offset  int         `yaml:"offset,omitempty"`
	// Columns is deliberately last: TugQL's SELECT/projection stage remains at
	// the end of the pipeline rather than inheriting SQL's textual order.
	Columns []columnYAML `yaml:"columns,omitempty"`
	// Source spans are parser-only metadata used to report resource-limit
	// diagnostics before recursively exporting the semantic tree.
	tugqlQuerySpan  tugqlSpan `yaml:"-"`
	tugqlSelectSpan tugqlSpan `yaml:"-"`
}

type moneyYAML struct {
	MinorUnitScale *int   `yaml:"minorUnitScale"`
	DivisionScale  int    `yaml:"divisionScale"`
	Rounding       string `yaml:"rounding"`
}

// fromYAML is the YAML representation of the root dal.CollectionRef source.
type fromYAML struct {
	Database *string    `yaml:"database,omitempty"`
	Scan     *scanYAML  `yaml:"scan,omitempty"`
	Schema   *string    `yaml:"schema,omitempty"`
	Name     string     `yaml:"name,omitempty"`
	Alias    string     `yaml:"alias,omitempty"`
	Query    *document  `yaml:"query,omitempty"`
	Joins    []joinYAML `yaml:"joins,omitempty"`
}

type scanYAML struct {
	OrderBy []orderYAML `yaml:"orderBy,omitempty"`
	Limit   int         `yaml:"limit,omitempty"`
}

// UnmarshalYAML validates and decodes a from source.
// It accepts alias or as, rejects both together, and stores the chosen name in Alias.
func (from *fromYAML) UnmarshalYAML(node *yaml.Node) error {
	if err := validateFromYAMLNode(node); err != nil {
		return err
	}
	var decoded struct {
		Database *string    `yaml:"database,omitempty"`
		Scan     *scanYAML  `yaml:"scan,omitempty"`
		Schema   *string    `yaml:"schema,omitempty"`
		Name     string     `yaml:"name"`
		Alias    *string    `yaml:"alias,omitempty"`
		As       *string    `yaml:"as,omitempty"`
		Query    *document  `yaml:"query,omitempty"`
		Joins    []joinYAML `yaml:"joins,omitempty"`
	}
	if err := node.Decode(&decoded); err != nil {
		return err
	}
	if decoded.Alias != nil && decoded.As != nil {
		return &yaml.TypeError{Errors: []string{"from cannot contain both alias and as"}}
	}
	alias := ""
	if decoded.Alias != nil {
		alias = *decoded.Alias
	} else if decoded.As != nil {
		alias = *decoded.As
	}
	*from = fromYAML{Database: decoded.Database, Scan: decoded.Scan, Schema: decoded.Schema, Name: decoded.Name, Alias: alias, Query: decoded.Query, Joins: decoded.Joins}
	return nil
}

// joinYAML represents one recursively joined relation. The canonical spelling
// is type/from/on/hints; type and hints are omitted when absent.
type joinYAML struct {
	Type          string     `yaml:"type,omitempty"`
	From          *fromYAML  `yaml:"from"`
	On            []condYAML `yaml:"on"`
	Hints         *yaml.Node `yaml:"-"`
	hintsRepeated bool
}

// UnmarshalYAML decodes a join mapping of type, from, on, and hints.
// Any other field is rejected, and a repeated hints key is recorded on the join.
func (join *joinYAML) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return &yaml.TypeError{Errors: []string{"join must be a mapping"}}
	}
	clean := *node
	clean.Content = nil
	var hints *yaml.Node
	var hintsRepeated bool
	for i := 0; i+1 < len(node.Content); i += 2 {
		switch node.Content[i].Value {
		case "type", "from", "on", "hints":
		default:
			return &yaml.TypeError{Errors: []string{"field " + node.Content[i].Value + " not found in join"}}
		}
		if node.Content[i].Value == "hints" {
			if hints != nil {
				hintsRepeated = true
			}
			hints = node.Content[i+1]
		} else {
			clean.Content = append(clean.Content, node.Content[i], node.Content[i+1])
		}
	}
	type plainJoin joinYAML
	var decoded plainJoin
	if err := clean.Decode(&decoded); err != nil {
		return err
	}
	*join = joinYAML(decoded)
	join.Hints = hints
	join.hintsRepeated = hintsRepeated
	return nil
}

// MarshalYAML encodes the join as type, from, on, and hints.
// A nil hints node is omitted.
func (join joinYAML) MarshalYAML() (any, error) {
	return struct {
		Type  string     `yaml:"type,omitempty"`
		From  *fromYAML  `yaml:"from"`
		On    []condYAML `yaml:"on"`
		Hints *yaml.Node `yaml:"hints,omitempty"`
	}{join.Type, join.From, join.On, join.Hints}, nil
}

func validateFromYAMLNode(node *yaml.Node) error {
	return validateFromYAMLNodeWithState(node, map[*yaml.Node]bool{}, map[*yaml.Node]bool{})
}

func validateFromYAMLNodeWithState(node *yaml.Node, visiting, validated map[*yaml.Node]bool) error {
	node = resolvedYAMLAlias(node)
	if node.Kind != yaml.MappingNode {
		return &yaml.TypeError{Errors: []string{"from must be a mapping"}}
	}
	if validated[node] {
		return nil
	}
	if visiting[node] {
		return &yaml.TypeError{Errors: []string{"from merge contains a recursive alias"}}
	}
	visiting[node] = true
	defer delete(visiting, node)
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i].Value, node.Content[i+1]
		switch key {
		case "<<":
			if node.Content[i].Tag != "!!merge" {
				return &yaml.TypeError{Errors: []string{"field << not found in from"}}
			}
			if err := validateFromYAMLMerge(value, visiting, validated); err != nil {
				return err
			}
		case "schema", "database":
			value = resolvedYAMLAlias(value)
			if value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
				return &yaml.TypeError{Errors: []string{"from.schema must be a string"}}
			}
		case "name", "alias", "as":
			value = resolvedYAMLAlias(value)
			if value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
				return &yaml.TypeError{Errors: []string{"from." + key + " must be a string"}}
			}
		case "scan":
			value = resolvedYAMLAlias(value)
			if value.Kind != yaml.MappingNode {
				return &yaml.TypeError{Errors: []string{"from.scan must be a mapping"}}
			}
		case "joins":
			value = resolvedYAMLAlias(value)
			if value.Kind != yaml.SequenceNode {
				return &yaml.TypeError{Errors: []string{"from.joins must be a sequence"}}
			}
		case "query":
			value = resolvedYAMLAlias(value)
			if value.Kind != yaml.MappingNode {
				return &yaml.TypeError{Errors: []string{"from.query must be a mapping"}}
			}
			if err := validateDocumentYAMLNode(value, visiting, validated); err != nil {
				return err
			}
			for _, item := range value.Content {
				item = resolvedYAMLAlias(item)
				if item.Kind != yaml.MappingNode {
					// joinYAML.UnmarshalYAML owns the shape diagnostic. Do not
					// preempt it here while walking aliases for nested sources.
					continue
				}
				for j := 0; j+1 < len(item.Content); j += 2 {
					if item.Content[j].Value == "from" {
						if err := validateFromYAMLNodeWithState(item.Content[j+1], visiting, validated); err != nil {
							return err
						}
					}
				}
			}
		default:
			return &yaml.TypeError{Errors: []string{"field " + key + " not found in from"}}
		}
	}
	validated[node] = true
	return nil
}

func validateDocumentYAMLNode(node *yaml.Node, visiting, validated map[*yaml.Node]bool) error {
	node = resolvedYAMLAlias(node)
	if node.Kind != yaml.MappingNode {
		return &yaml.TypeError{Errors: []string{"query must be a mapping"}}
	}
	if validated[node] {
		return nil
	}
	if visiting[node] {
		return &yaml.TypeError{Errors: []string{"query contains a recursive alias"}}
	}
	visiting[node] = true
	defer delete(visiting, node)
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == "from" {
			if err := validateFromYAMLNodeWithState(node.Content[i+1], visiting, validated); err != nil {
				return err
			}
		}
	}
	validated[node] = true
	return nil
}

func validateFromYAMLMerge(node *yaml.Node, visiting, validated map[*yaml.Node]bool) error {
	node = resolvedYAMLAlias(node)
	switch node.Kind {
	case yaml.MappingNode:
		return validateFromYAMLNodeWithState(node, visiting, validated)
	case yaml.SequenceNode:
		if visiting[node] {
			return &yaml.TypeError{Errors: []string{"from merge contains a recursive alias"}}
		}
		visiting[node] = true
		defer delete(visiting, node)
		for _, merged := range node.Content {
			if err := validateFromYAMLNodeWithState(merged, visiting, validated); err != nil {
				return err
			}
		}
		return nil
	default:
		return &yaml.TypeError{Errors: []string{"from merge value must be a mapping or sequence of mappings"}}
	}
}

func resolvedYAMLAlias(node *yaml.Node) *yaml.Node {
	for node.Kind == yaml.AliasNode && node.Alias != nil && node.Alias != node {
		node = node.Alias
	}
	return node
}

// exprYAML is the YAML representation of an in-scope dal.Expression.
// Exactly one discriminator is set.
type exprYAML struct {
	Field          string         `yaml:"field,omitempty"`
	Source         string         `yaml:"source,omitempty"`
	Value          *any           `yaml:"value,omitempty"`
	Values         any            `yaml:"values,omitempty"`
	Param          string         `yaml:"param,omitempty"`
	Star           bool           `yaml:"star,omitempty"`
	Aggregate      *aggregateYAML `yaml:"aggregate,omitempty"`
	Binary         *binaryYAML    `yaml:"binary,omitempty"`
	Query          *document      `yaml:"query,omitempty"`
	tugqlQueryBody *tugqlBody
	tugqlCall      *tugqlCallYAML
	sourcePresent  bool
}

type tugqlCallYAML struct {
	Function string     `yaml:"function"`
	Args     []exprYAML `yaml:"args"`
}

type aggregateYAML struct {
	Function     string      `yaml:"function"`
	Distinct     bool        `yaml:"distinct,omitempty"`
	Args         []exprYAML  `yaml:"args"`
	OrderBy      []orderYAML `yaml:"orderBy,omitempty"`
	orderPresent bool
}

// UnmarshalYAML decodes an aggregate mapping.
// It allows function, distinct, args, and a single orderBy, and rejects every other field.
func (aggregate *aggregateYAML) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return &yaml.TypeError{Errors: []string{"aggregate must be a mapping"}}
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		switch node.Content[i].Value {
		case "function", "distinct", "args":
		case "orderBy":
			if aggregate.orderPresent {
				return &yaml.TypeError{Errors: []string{"aggregate.orderBy must appear once"}}
			}
			aggregate.orderPresent = true
		default:
			return &yaml.TypeError{Errors: []string{"field " + node.Content[i].Value + " not found in aggregate"}}
		}
	}
	type plain aggregateYAML
	return node.Decode((*plain)(aggregate))
}

type binaryYAML struct {
	Op    string    `yaml:"op"`
	Left  *exprYAML `yaml:"left"`
	Right *exprYAML `yaml:"right"`
}

// UnmarshalYAML decodes one expression mapping into expression.
func (expression *exprYAML) UnmarshalYAML(node *yaml.Node) error {
	return decodeExpressionNode(node, expression, nil)
}

// MarshalYAML encodes the one expression form that is set.
func (expression exprYAML) MarshalYAML() (any, error) {
	return encodeExpressionNode(expression, nil)
}

// columnYAML is the YAML representation of a dal.Column.
type columnYAML struct {
	exprYAML           `yaml:",inline"`
	As                 string        `yaml:"as,omitempty"` // dal.Column.Alias
	Wildcard           *wildcardYAML `yaml:"wildcard,omitempty"`
	tugqlLineage       []TugQLOutputLineage
	asPresent          bool
	expressionKeyCount int
}

// wildcardYAML is a column-set projection: all columns from the optional
// source except the explicitly named columns.
type wildcardYAML struct {
	Source  string   `yaml:"source,omitempty"`
	Exclude []string `yaml:"exclude"`
}

// UnmarshalYAML decodes a column as an expression plus optional as and wildcard fields.
// A wildcard must be a mapping, and its source, when set, must be a non-empty string.
func (column *columnYAML) UnmarshalYAML(node *yaml.Node) error {
	extra := map[string]func(*yaml.Node) error{
		"as": func(value *yaml.Node) error {
			column.asPresent = true
			return value.Decode(&column.As)
		},
		"wildcard": func(value *yaml.Node) error {
			if value.Kind != yaml.MappingNode {
				return &yaml.TypeError{Errors: []string{"column wildcard must be a mapping"}}
			}
			for i := 0; i+1 < len(value.Content); i += 2 {
				switch value.Content[i].Value {
				case "source":
					if value.Content[i+1].Kind != yaml.ScalarNode || value.Content[i+1].Tag != "!!str" || value.Content[i+1].Value == "" {
						return &yaml.TypeError{Errors: []string{"column wildcard source must be a non-empty string"}}
					}
				case "exclude":
				default:
					return &yaml.TypeError{Errors: []string{"field " + value.Content[i].Value + " not found in column wildcard"}}
				}
			}
			var wildcard wildcardYAML
			if err := value.Decode(&wildcard); err != nil {
				return err
			}
			column.Wildcard = &wildcard
			return nil
		},
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		switch node.Content[i].Value {
		case "field", "value", "values", "param", "star", "aggregate", "binary", "query":
			column.expressionKeyCount++
		}
	}
	return decodeExpressionNode(node, &column.exprYAML, extra)
}

// MarshalYAML encodes the column expression and appends wildcard and as when they are set.
func (column columnYAML) MarshalYAML() (any, error) {
	extra := []yaml.Node{}
	if column.Wildcard != nil {
		var encoded yaml.Node
		// wildcardYAML contains only strings and string slices, so it is always
		// representable by yaml.Node.
		_ = encoded.Encode(column.Wildcard)
		extra = append(extra, yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "wildcard"}, encoded)
	}
	if column.As != "" {
		extra = append(extra, yaml.Node{Kind: yaml.ScalarNode, Value: "as"}, yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: column.As})
	}
	return encodeExpressionNode(column.exprYAML, extra)
}

// orderYAML is the YAML representation of a dal.OrderExpression.
type orderYAML struct {
	exprYAML `yaml:",inline"`
	Desc     bool `yaml:"desc,omitempty"` // descending order
}

// UnmarshalYAML decodes an order expression and its desc flag.
func (order *orderYAML) UnmarshalYAML(node *yaml.Node) error {
	extra := map[string]func(*yaml.Node) error{
		"desc": func(value *yaml.Node) error { return value.Decode(&order.Desc) },
	}
	return decodeExpressionNode(node, &order.exprYAML, extra)
}

// MarshalYAML encodes the order expression and appends desc set to true when Desc is set.
func (order orderYAML) MarshalYAML() (any, error) {
	extra := []yaml.Node{}
	if order.Desc {
		extra = append(extra, yaml.Node{Kind: yaml.ScalarNode, Value: "desc"}, yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
	}
	return encodeExpressionNode(order.exprYAML, extra)
}

func encodeExpressionNode(expression exprYAML, extra []yaml.Node) (*yaml.Node, error) {
	node := &yaml.Node{Kind: yaml.MappingNode}
	var key string
	var value any
	switch {
	case expression.Field != "":
		key, value = "field", expression.Field
	case expression.Value != nil:
		key, value = "value", *expression.Value
	case expression.Values != nil:
		key, value = "values", expression.Values
	case expression.Param != "":
		key, value = "param", expression.Param
	case expression.Star:
		key, value = "star", true
	case expression.Aggregate != nil:
		key, value = "aggregate", expression.Aggregate
	case expression.Binary != nil:
		key, value = "binary", expression.Binary
	case expression.tugqlQueryBody != nil:
		key, value = "query", struct {
			Definitions []tugqlDefinition `yaml:"definitions,omitempty"`
			Query       *document         `yaml:"query"`
		}{expression.tugqlQueryBody.Definitions, expression.Query}
	case expression.Query != nil:
		key, value = "query", expression.Query
	case expression.tugqlCall != nil:
		key, value = "call", expression.tugqlCall
	}
	if key != "" {
		var encoded yaml.Node
		if err := encodeYAMLNode(&encoded, value); err != nil {
			return nil, err
		}
		node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &encoded)
		if key == "field" && expression.Source != "" {
			node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "source"}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: expression.Source})
		}
	}
	for i := range extra {
		node.Content = append(node.Content, &extra[i])
	}
	return node, nil
}

func encodeYAMLNode(node *yaml.Node, value any) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("encode expression: %v", recovered)
		}
	}()
	return node.Encode(value)
}

func decodeExpressionNode(node *yaml.Node, expression *exprYAML, extra map[string]func(*yaml.Node) error) error {
	if node.Kind != yaml.MappingNode {
		return &yaml.TypeError{Errors: []string{"expression must be a mapping"}}
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i].Value, node.Content[i+1]
		var err error
		switch key {
		case "field":
			err = value.Decode(&expression.Field)
		case "source":
			expression.sourcePresent = true
			if value.Kind != yaml.ScalarNode || value.Tag != "!!str" || value.Value == "" {
				return &yaml.TypeError{Errors: []string{"expression source must be a non-empty string"}}
			}
			err = value.Decode(&expression.Source)
		case "value":
			var decoded any
			err = value.Decode(&decoded)
			expression.Value = &decoded
		case "values":
			err = value.Decode(&expression.Values)
		case "param":
			err = value.Decode(&expression.Param)
		case "star":
			err = value.Decode(&expression.Star)
		case "aggregate":
			if err = validateExpressionObjectKeys(value, "aggregate", map[string]bool{"function": true, "distinct": true, "args": true, "orderBy": true}); err != nil {
				break
			}
			var decoded aggregateYAML
			err = value.Decode(&decoded)
			expression.Aggregate = &decoded
		case "binary":
			if err = validateExpressionObjectKeys(value, "binary", map[string]bool{"op": true, "left": true, "right": true}); err != nil {
				break
			}
			var decoded binaryYAML
			err = value.Decode(&decoded)
			expression.Binary = &decoded
		case "query":
			if isTugQLBodyYAML(value) {
				if err = validateTugQLBodyYAMLKeys(value); err != nil {
					break
				}
				var decoded struct {
					Definitions []tugqlDefinition `yaml:"definitions,omitempty"`
					Query       *document         `yaml:"query"`
				}
				err = value.Decode(&decoded)
				if err == nil && decoded.Query == nil {
					err = fmt.Errorf("scalar query body requires query")
				}
				if err == nil && tugqlDefinitionsHavePipeline(decoded.Definitions) {
					err = fmt.Errorf("a pipe chain is not supported inside a scalar subquery")
				}
				if err == nil {
					expression.Query = decoded.Query
					expression.tugqlQueryBody = &tugqlBody{Definitions: decoded.Definitions, Query: *decoded.Query}
				}
			} else {
				var decoded document
				err = value.Decode(&decoded)
				expression.Query = &decoded
			}
		case "call":
			if err = validateExpressionObjectKeys(value, "call", map[string]bool{"function": true, "args": true}); err != nil {
				break
			}
			var decoded tugqlCallYAML
			err = value.Decode(&decoded)
			expression.tugqlCall = &decoded
		default:
			if decode := extra[key]; decode != nil {
				err = decode(value)
			} else {
				return &yaml.TypeError{Errors: []string{"field " + key + " not found in expression"}}
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func isTugQLBodyYAML(node *yaml.Node) bool {
	if node == nil || node.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == "query" {
			return true
		}
	}
	return false
}

func validateTugQLBodyYAMLKeys(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("scalar query body must be a mapping")
	}
	seen := map[string]bool{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i].Value
		if key != "definitions" && key != "query" {
			return fmt.Errorf("unknown scalar query body field %q", key)
		}
		if seen[key] {
			return fmt.Errorf("duplicate scalar query body field %q", key)
		}
		seen[key] = true
	}
	if !seen["query"] {
		return fmt.Errorf("scalar query body requires query")
	}
	return nil
}

func validateExpressionObjectKeys(node *yaml.Node, label string, allowed map[string]bool) error {
	if node.Kind != yaml.MappingNode {
		return &yaml.TypeError{Errors: []string{label + " must be a mapping"}}
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if !allowed[node.Content[i].Value] {
			return &yaml.TypeError{Errors: []string{"field " + node.Content[i].Value + " not found in " + label}}
		}
	}
	return nil
}

// condYAML is the YAML representation of a dal.Condition.
// A Comparison sets Op/Left/Right; a GroupCondition sets And or Or; an
// IsNullCondition sets IsNull or IsNotNull to its operand expression.
type condYAML struct {
	Op        string      `yaml:"op,omitempty"`    // dal.Comparison.Operator
	Left      *exprYAML   `yaml:"left,omitempty"`  // dal.Comparison.Left
	Right     *exprYAML   `yaml:"right,omitempty"` // dal.Comparison.Right
	And       []condYAML  `yaml:"and,omitempty"`   // dal.GroupCondition (And)
	Or        []condYAML  `yaml:"or,omitempty"`    // dal.GroupCondition (Or)
	Exists    *existsYAML `yaml:"exists,omitempty"`
	NotExists *existsYAML `yaml:"notExists,omitempty"`
	IsNull    *exprYAML   `yaml:"isNull,omitempty"`    // dal.IsNullCondition
	IsNotNull *exprYAML   `yaml:"isNotNull,omitempty"` // dal.IsNullCondition (negated)
}

type existsYAML struct {
	Query *document `yaml:"query"`
}
