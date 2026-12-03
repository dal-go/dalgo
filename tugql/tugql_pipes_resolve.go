package tugql

import (
	"fmt"
	"sort"
	"strings"

	"github.com/dal-go/dalgo/dal"
)

// TugQLPipeDatabase is the reserved database name under which a resolved
// query reads the output of a pipe chain. It is not a valid alias, so it can
// never collide with a declared database, and a document cannot name it.
const TugQLPipeDatabase = "tugql$pipes"

// TugQLDefaultDatabase is the reserved database name of the default database
// in a query that also reads a pipe chain's output. Such a query runs through
// dal.ExecuteFederatedQuery, where every source names a database, so its
// unqualified sources are resolved as written and then lowered under this
// name; ExecuteTugQL serves it with TugQLExecuteOptions.Default. A query that
// reads no pipe output is never changed.
const TugQLDefaultDatabase = "tugql$default"

// tugqlRootPipeSource names the output of the chain written after the root
// query.
const tugqlRootPipeSource = "result"

// TugQLPipeCatalog describes the pipes a document may use. ResolveTugQL calls
// LookupPipe once per chain stage with the alias as declared in the PIPES
// block and that declaration's target ("" when the caller binds the alias).
// The implementation resolves, pins and verifies the pipe; it returns false
// for a pipe the document may not use. It must not read ambient state that
// could make two resolutions of the same document differ.
type TugQLPipeCatalog interface {
	LookupPipe(alias, target string) (TugQLPipeContract, bool)
}

// TugQLPipeContract is the part of a pipe's contract that resolution needs.
// Reference is the resolved, pinned reference; it is opaque to DALgo and is
// handed back to the runner unchanged.
type TugQLPipeContract struct {
	Reference  string               `json:"reference"`
	Inputs     []TugQLPipePort      `json:"inputs,omitempty"`
	Outputs    []TugQLPipePort      `json:"outputs,omitempty"`
	Parameters []TugQLPipeParameter `json:"parameters,omitempty"`
	// FunctionLike reports a pipe that may be called as a scalar function.
	// The scalar form is not implemented; the field is reserved for it.
	FunctionLike bool `json:"functionLike,omitempty"`
}

// TugQLPipePort is one input or output port. Columns is the port's row
// schema; nil means the port is untyped. An output that a chain reads must be
// typed; an input's columns, when given, must be present in the rows fed to it.
//
// SingleValue marks an input port that takes one value per row rather than a
// named record (an OpenFlange port of kind "values", which the host presents
// as a one-column port named after the port). Such an input must be fed
// exactly one column, whatever that column is called; only its type is
// checked, against the port's one declared column when there is one. The host
// unwraps the value on the way in and wraps it on the way out.
type TugQLPipePort struct {
	Name        string            `json:"name"`
	Required    bool              `json:"required,omitempty"`
	SingleValue bool              `json:"singleValue,omitempty"`
	Columns     []TugQLPipeColumn `json:"columns,omitempty"`
}

// TugQLPipeColumn is one column of a pipe port. An output column's Type is
// string, integer, number, boolean or date.
type TugQLPipeColumn struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// TugQLPipeParameter is one parameter of a pipe. Type is string, integer,
// number or boolean; a parameter of another type cannot be given in a query,
// and a number parameter can be given whole numbers only in this version.
// A Required parameter without HasDefault must be given.
type TugQLPipeParameter struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Required   bool   `json:"required,omitempty"`
	HasDefault bool   `json:"hasDefault,omitempty"`
}

// TugQLPipeCall is one resolved chain stage, as handed to TugQLPipeRunner.
// Reference is the catalog's pinned reference. Input and Output name the port
// fed and the port read; InputColumns and OutputColumns are their row shapes.
// Parameters holds the given arguments as string, int64 or bool.
type TugQLPipeCall struct {
	Alias         string            `json:"alias"`
	Reference     string            `json:"reference"`
	Input         string            `json:"input"`
	Output        string            `json:"output"`
	Parameters    map[string]any    `json:"parameters,omitempty"`
	InputColumns  []TugQLPipeColumn `json:"inputColumns"`
	OutputColumns []TugQLPipeColumn `json:"outputColumns"`
}

// TugQLPipeSource is one pipe-backed row source: the rows of Query flow
// through Calls in order and the last call's output is the collection Name of
// TugQLPipeDatabase. Query is lowered exactly like a root query, so its own
// sources keep their push-down. Federated reports that Query reads at least
// one database-qualified source and so runs through dal.ExecuteFederatedQuery.
type TugQLPipeSource struct {
	Name      string              `json:"name"`
	Query     dal.StructuredQuery `json:"query"`
	Federated bool                `json:"federated,omitempty"`
	Input     []TugQLOutputColumn `json:"input"`
	Calls     []TugQLPipeCall     `json:"calls"`
	Columns   []TugQLPipeColumn   `json:"columns"`
}

// TugQLPipePlan lists the pipe-backed sources of a resolved document.
// Federated reports whether the resolved root query reads a database-qualified
// source, which every query that reads a pipe source does.
type TugQLPipePlan struct {
	Sources   []TugQLPipeSource `json:"sources,omitempty"`
	Federated bool              `json:"federated,omitempty"`
}

// tugqlPipeState collects the pipe sources bound while one document resolves.
// The resolve context is copied by value, so it holds a pointer to this.
type tugqlPipeState struct {
	targets  map[string]string
	tables   map[string][]TugQLField
	sources  []TugQLPipeSource
	versions []string
}

func newTugQLPipeState(pipes []tugqlPipe) *tugqlPipeState {
	state := &tugqlPipeState{targets: map[string]string{}, tables: map[string][]TugQLField{}}
	for _, pipe := range pipes {
		state.targets[pipe.Name] = pipe.Target
	}
	return state
}

// schemaVersions merges the versions the pipe inputs matched into the root
// query's, sorted and without duplicates.
func (state *tugqlPipeState) schemaVersions(root []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, version := range append(append([]string(nil), root...), state.versions...) {
		if !seen[version] {
			seen[version] = true
			out = append(out, version)
		}
	}
	sort.Strings(out)
	return out
}

// tugqlPipeFields returns the columns of a bound pipe source.
func (context TugQLResolveContext) tugqlPipeFields(from fromYAML) ([]TugQLField, bool) {
	if context.tugqlPipes == nil || from.Database == nil || *from.Database != TugQLPipeDatabase {
		return nil, false
	}
	fields, ok := context.tugqlPipes.tables[from.Name]
	return fields, ok
}

// validateTugQLReservedDatabase rejects a caller-built tree whose source
// names a reserved database: only resolution may create such a source.
func validateTugQLReservedDatabase(tree tugqlTree) []TugQLDiagnostic {
	reserved := false
	add := func(name string) { reserved = reserved || name == TugQLPipeDatabase || name == TugQLDefaultDatabase }
	collectTugQLDefinitionDatabases(tree.Definitions, add)
	collectTugQLQueryDatabases(tree.Query, add)
	if reserved {
		return []TugQLDiagnostic{formatDiagnostic("reserved_database", "database names starting with tugql$ are reserved for pipe execution")}
	}
	return nil
}

// qualifyTugQLDefaultSources names the default database on the unqualified
// sources of a resolved query that reads a pipe chain's output, so the
// federated executor can route them. Any other query is left untouched.
func qualifyTugQLDefaultSources(query *document) {
	readsPipes := false
	walkTugQLQuerySources(query, func(from *fromYAML) {
		readsPipes = readsPipes || from.Database != nil && *from.Database == TugQLPipeDatabase
	})
	if !readsPipes {
		return
	}
	walkTugQLQuerySources(query, func(from *fromYAML) {
		if from.Database == nil && from.Query == nil {
			from.Database = valueOfString(TugQLDefaultDatabase)
		}
	})
}

// tugqlQueryIsFederated reports whether query reads a database-qualified
// source at any level.
func tugqlQueryIsFederated(query document) bool {
	federated := false
	collectTugQLQueryDatabases(query, func(string) { federated = true })
	return federated
}

// substituteTugQLPipelineValues replaces the query parameters used as pipe
// arguments with their bound values.
func substituteTugQLPipelineValues(stages []tugqlPipeStage, values map[string]exprYAML) *TugQLDiagnostic {
	for i := range stages {
		for j := range stages[i].Arguments {
			if diagnostic := substituteTugQLExpressionValues(&stages[i].Arguments[j].Expression, values); diagnostic != nil {
				return diagnostic
			}
		}
	}
	return nil
}

// bindTugQLPipeline resolves one chain over its input query. It lowers the
// input like a root query, checks every stage against the caller's catalog,
// records the pipe source, and returns the query that reads the chain's
// output: a plain projection of the declared columns of a TugQLPipeDatabase
// source. Whatever a document composes on that query is evaluated by the
// engine-independent executor, never pushed down past the pipe.
func bindTugQLPipeline(name string, stages []tugqlPipeStage, input document, context TugQLResolveContext) (document, []TugQLDiagnostic) {
	state := context.tugqlPipes
	if context.Pipes == nil {
		return document{}, []TugQLDiagnostic{formatDiagnostic("pipes_unsupported", "this document uses pipes, and pipe extensions are not available in this host: no pipe catalog was supplied")}
	}
	query, columns, versions, diagnostics := lowerTugQLQuery(&input, context, nil)
	if len(diagnostics) != 0 {
		return document{}, diagnostics
	}
	source := TugQLPipeSource{Query: query, Federated: tugqlQueryIsFederated(input), Input: columns}
	// Without finer lineage from the pipe, every output column derives from
	// every column the chain was fed.
	lineage := []TugQLOutputLineage{}
	rows := make([]TugQLPipeColumn, 0, len(columns))
	for _, column := range columns {
		lineage = mergeTugQLLineage(lineage, column.Lineage)
		rows = append(rows, TugQLPipeColumn{Name: column.Name, Type: column.Type})
	}
	if lineage == nil {
		lineage = []TugQLOutputLineage{}
	}
	for _, stage := range stages {
		contract, ok := context.Pipes.LookupPipe(stage.Pipe, state.targets[stage.Pipe])
		if !ok {
			return document{}, []TugQLDiagnostic{formatDiagnostic("unknown_pipe", fmt.Sprintf("pipe %q is not available in this host's pipe catalog", stage.Pipe))}
		}
		call, diagnostic := bindTugQLPipeStage(stage, contract, rows)
		if diagnostic != nil {
			return document{}, []TugQLDiagnostic{*diagnostic}
		}
		source.Calls = append(source.Calls, call)
		rows = call.OutputColumns
	}
	source.Name = name
	for suffix := 2; state.tables[source.Name] != nil; suffix++ {
		source.Name = fmt.Sprintf("%s_%d", name, suffix)
	}
	source.Columns = rows
	fields := make([]TugQLField, 0, len(rows))
	output := document{From: fromYAML{Database: valueOfString(TugQLPipeDatabase), Name: source.Name}}
	for _, column := range rows {
		fields = append(fields, TugQLField{Name: column.Name, Type: column.Type, Authorized: true})
		output.Columns = append(output.Columns, columnYAML{exprYAML: exprYAML{Field: column.Name}, tugqlLineage: lineage})
	}
	state.tables[source.Name] = fields
	state.sources = append(state.sources, source)
	state.versions = append(state.versions, versions...)
	return output, nil
}

func valueOfString(value string) *string { return &value }

// bindTugQLPipeStage checks one stage against its contract and the rows it is
// fed, and returns the call the runner receives.
func bindTugQLPipeStage(stage tugqlPipeStage, contract TugQLPipeContract, rows []TugQLPipeColumn) (TugQLPipeCall, *TugQLDiagnostic) {
	fail := func(code, format string, args ...any) (TugQLPipeCall, *TugQLDiagnostic) {
		return TugQLPipeCall{}, ptrTugQLDiagnostic(formatDiagnostic(code, fmt.Sprintf("pipe %q: ", stage.Pipe)+fmt.Sprintf(format, args...)))
	}
	var inputs []TugQLPipePort
	for _, port := range contract.Inputs {
		if port.Required {
			inputs = append(inputs, port)
		}
	}
	if len(inputs) != 1 {
		return fail("pipe_input_arity", "a pipe chain stage feeds exactly one required input, and this pipe has %d", len(inputs))
	}
	expectedColumns := inputs[0].Columns
	if inputs[0].SingleValue {
		if len(rows) != 1 {
			return fail("pipe_input_schema", "input %s takes a single value, and the query gives %d columns", inputs[0].Name, len(rows))
		}
		if len(expectedColumns) > 1 {
			return fail("pipe_input_schema", "input %s is declared single-value with %d columns", inputs[0].Name, len(expectedColumns))
		}
		if len(expectedColumns) == 1 {
			// The value is matched by position, not by name.
			expectedColumns = []TugQLPipeColumn{{Name: rows[0].Name, Type: expectedColumns[0].Type}}
		}
	}
	for _, expected := range expectedColumns {
		found := false
		for _, column := range rows {
			if column.Name == expected.Name {
				found = true
				if expected.Type != "" && tugqlPipeTypeFamily(expected.Type) != tugqlPipeTypeFamily(column.Type) {
					return fail("pipe_input_schema", "input %s needs column %s of type %s, and the query gives %s", inputs[0].Name, expected.Name, expected.Type, column.Type)
				}
			}
		}
		if !found {
			return fail("pipe_input_schema", "input %s needs column %s, which the query does not select", inputs[0].Name, expected.Name)
		}
	}
	declared := make(map[string]TugQLPipeParameter, len(contract.Parameters))
	for _, parameter := range contract.Parameters {
		declared[parameter.Name] = parameter
	}
	var parameters map[string]any
	for _, argument := range stage.Arguments {
		parameter, ok := declared[argument.Name]
		if !ok {
			return fail("pipe_parameter", "there is no parameter %s", argument.Name)
		}
		var given any
		if argument.Expression.Value != nil {
			given = *argument.Expression.Value
		}
		if given == nil {
			// An unbound optional query parameter: the pipe's own default applies.
			continue
		}
		value, ok := coerceTugQLPipeParameter(parameter.Type, given)
		if !ok {
			return fail("pipe_parameter", "parameter %s must be given a value of type %s", argument.Name, parameter.Type)
		}
		if parameters == nil {
			parameters = map[string]any{}
		}
		parameters[argument.Name] = value
	}
	for _, parameter := range contract.Parameters {
		if _, given := parameters[parameter.Name]; parameter.Required && !parameter.HasDefault && !given {
			return fail("pipe_parameter", "required parameter %s is missing", parameter.Name)
		}
	}
	// Without a port suffix the chain reads the only output; else the only
	// required output (optional outputs need no consumer); else `out`.
	selected := stage.Output
	if selected == "" {
		selected = "out"
		var required []string
		for _, port := range contract.Outputs {
			if port.Required {
				required = append(required, port.Name)
			}
		}
		if len(contract.Outputs) == 1 {
			selected = contract.Outputs[0].Name
		} else if len(required) == 1 {
			selected = required[0]
		}
	}
	var output *TugQLPipePort
	for i := range contract.Outputs {
		if contract.Outputs[i].Name == selected {
			output = &contract.Outputs[i]
		}
	}
	if output == nil && stage.Output == "" {
		return fail("pipe_output", "it has %d outputs, not exactly one of them required, and none is named out; select one with .port", len(contract.Outputs))
	}
	if output == nil {
		return fail("pipe_output", "there is no output %s", selected)
	}
	for _, other := range contract.Outputs {
		if other.Name != selected && other.Required {
			return fail("pipe_required_output", "output %s is required and would be discarded; a chain reads one output and never drops a required one", other.Name)
		}
	}
	if len(output.Columns) == 0 {
		return fail("pipe_untyped_output", "output %s declares no columns, so its rows cannot be resolved", selected)
	}
	seen := map[string]bool{}
	columns := make([]TugQLPipeColumn, 0, len(output.Columns))
	for _, column := range output.Columns {
		if column.Name == "" || seen[column.Name] {
			return fail("pipe_output_type", "output %s must declare uniquely named columns", selected)
		}
		seen[column.Name] = true
		typeName := strings.ToLower(column.Type)
		switch typeName {
		case "string", "integer", "number", "boolean", "date":
		default:
			return fail("pipe_output_type", "output column %s has unsupported type %q; use string, integer, number, boolean or date", column.Name, column.Type)
		}
		columns = append(columns, TugQLPipeColumn{Name: column.Name, Type: typeName})
	}
	return TugQLPipeCall{Alias: stage.Pipe, Reference: contract.Reference, Input: inputs[0].Name, Output: selected, Parameters: parameters, InputColumns: rows, OutputColumns: columns}, nil
}

// tugqlPipeTypeFamily groups type names coarsely for the input check: every
// numeric type is one family, and any other type is itself.
func tugqlPipeTypeFamily(typeName string) string {
	if tugqlNumericType(typeName) {
		return "number"
	}
	return strings.ToLower(typeName)
}

// coerceTugQLPipeParameter checks a literal or bound value against a pipe
// parameter type and returns it as string, int64 or bool.
func coerceTugQLPipeParameter(typeName string, value any) (any, bool) {
	switch strings.ToLower(typeName) {
	case "string":
		text, ok := value.(string)
		return text, ok
	case "boolean":
		flag, ok := value.(bool)
		return flag, ok
	case "integer", "number":
		// A query gives whole numbers only: an integer literal, or an INTEGER
		// parameter whose bound value was already checked to be whole.
		switch number := value.(type) {
		case int:
			return int64(number), true
		case int64:
			return number, true
		case float64:
			return int64(number), true
		}
	}
	return nil, false
}
