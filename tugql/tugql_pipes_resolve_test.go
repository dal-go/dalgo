package tugql

import (
	"reflect"
	"strings"
	"testing"
)

const pipeRootQuery = "from Invoice as i\nselect i.InvoiceId as Id, i.Total, i.BillingCountry as Country\n"

// Every resolve failure is closed: one diagnostic, no resolved query. Resolve
// diagnostics carry no source position (1:1), like every other resolve
// diagnostic of this package.
func TestTugQLPipeResolveDiagnostics(t *testing.T) {
	typed := fakeInvoiceColumns
	in := []TugQLPipePort{{Name: "in", Required: true}}
	out := []TugQLPipePort{{Name: "out", Required: true, Columns: typed}}
	source := func(chain string) string { return "pipes (\n  p\n)\n" + pipeRootQuery + chain }
	for _, tc := range []struct {
		name     string
		source   string
		contract *TugQLPipeContract
		bindings []TugQLBinding
		code     string
		message  string
	}{
		{name: "unknown pipe", source: source("| p"), code: "unknown_pipe", message: `pipe "p" is not available`},
		{name: "no required input", source: source("| p"), contract: &TugQLPipeContract{Inputs: []TugQLPipePort{{Name: "side"}}, Outputs: out}, code: "pipe_input_arity", message: "this pipe has 0"},
		{name: "two required inputs", source: source("| p"), contract: &TugQLPipeContract{Inputs: []TugQLPipePort{{Name: "a", Required: true}, {Name: "b", Required: true}}, Outputs: out}, code: "pipe_input_arity", message: "this pipe has 2"},
		{name: "input column missing", source: source("| p"), contract: &TugQLPipeContract{Inputs: []TugQLPipePort{{Name: "in", Required: true, Columns: fakePipeColumns("Email", "string")}}, Outputs: out}, code: "pipe_input_schema", message: "input in needs column Email, which the query does not select"},
		{name: "input column type", source: source("| p"), contract: &TugQLPipeContract{Inputs: []TugQLPipePort{{Name: "in", Required: true, Columns: fakePipeColumns("Country", "integer")}}, Outputs: out}, code: "pipe_input_schema", message: "needs column Country of type integer, and the query gives string"},
		{name: "unknown parameter", source: source("| p(digits = 1)"), contract: &TugQLPipeContract{Inputs: in, Outputs: out}, code: "pipe_parameter", message: "there is no parameter digits"},
		{name: "string for integer", source: source("| p(digits = 'x')"), contract: &TugQLPipeContract{Inputs: in, Outputs: out, Parameters: []TugQLPipeParameter{{Name: "digits", Type: "integer"}}}, code: "pipe_parameter", message: "parameter digits must be given a value of type integer"},
		{name: "integer for string", source: source("| p(name = 1)"), contract: &TugQLPipeContract{Inputs: in, Outputs: out, Parameters: []TugQLPipeParameter{{Name: "name", Type: "string"}}}, code: "pipe_parameter", message: "type string"},
		{name: "string for boolean", source: source("| p(strict = 'true')"), contract: &TugQLPipeContract{Inputs: in, Outputs: out, Parameters: []TugQLPipeParameter{{Name: "strict", Type: "boolean"}}}, code: "pipe_parameter", message: "type boolean"},
		{name: "boolean for number", source: source("| p(ratio = true)"), contract: &TugQLPipeContract{Inputs: in, Outputs: out, Parameters: []TugQLPipeParameter{{Name: "ratio", Type: "number"}}}, code: "pipe_parameter", message: "type number"},
		{name: "parameter of a type a query cannot give", source: source("| p(options = 'x')"), contract: &TugQLPipeContract{Inputs: in, Outputs: out, Parameters: []TugQLPipeParameter{{Name: "options", Type: "object"}}}, code: "pipe_parameter", message: "type object"},
		{name: "required parameter missing", source: source("| p"), contract: &TugQLPipeContract{Inputs: in, Outputs: out, Parameters: []TugQLPipeParameter{{Name: "digits", Type: "integer", Required: true}}}, code: "pipe_parameter", message: "required parameter digits is missing"},
		{name: "required parameter bound to null", source: "pipes (\n  p\n)\nparameters (\n  @D integer default 1\n)\n" + pipeRootQuery + "| p(digits = @D)", bindings: []TugQLBinding{{Name: "D", Set: true}}, contract: &TugQLPipeContract{Inputs: in, Outputs: out, Parameters: []TugQLPipeParameter{{Name: "digits", Type: "integer", Required: true}}}, code: "pipe_parameter", message: "required parameter digits is missing"},
		{name: "no default output", source: source("| p"), contract: &TugQLPipeContract{Inputs: in, Outputs: []TugQLPipePort{{Name: "accepted", Columns: typed}, {Name: "rejected", Columns: typed}}}, code: "pipe_output", message: "it has 2 outputs, not exactly one of them required, and none is named out"},
		{name: "two required outputs", source: source("| p"), contract: &TugQLPipeContract{Inputs: in, Outputs: []TugQLPipePort{{Name: "email", Required: true, Columns: typed}, {Name: "audit", Required: true, Columns: typed}}}, code: "pipe_output", message: "it has 2 outputs, not exactly one of them required"},
		{name: "two required outputs one named out", source: source("| p"), contract: &TugQLPipeContract{Inputs: in, Outputs: []TugQLPipePort{{Name: "out", Required: true, Columns: typed}, {Name: "audit", Required: true, Columns: typed}}}, code: "pipe_required_output", message: "output audit is required"},
		{name: "optional output selected over the required one", source: source("| p.rejected"), contract: &TugQLPipeContract{Inputs: in, Outputs: []TugQLPipePort{{Name: "email", Required: true, Columns: typed}, {Name: "rejected", Columns: typed}}}, code: "pipe_required_output", message: "output email is required and would be discarded"},
		{name: "single value fed several columns", source: source("| p"), contract: &TugQLPipeContract{Inputs: []TugQLPipePort{{Name: "text", Required: true, SingleValue: true, Columns: fakePipeColumns("text", "string")}}, Outputs: out}, code: "pipe_input_schema", message: "input text takes a single value, and the query gives 3 columns"},
		{name: "single value of the wrong type", source: "pipes (\n  p\n)\nfrom Invoice as i\nselect i.Total\n| p", contract: &TugQLPipeContract{Inputs: []TugQLPipePort{{Name: "text", Required: true, SingleValue: true, Columns: fakePipeColumns("text", "string")}}, Outputs: out}, code: "pipe_input_schema", message: "needs column Total of type string, and the query gives integer"},
		{name: "single value declared with two columns", source: "pipes (\n  p\n)\nfrom Invoice as i\nselect i.Total\n| p", contract: &TugQLPipeContract{Inputs: []TugQLPipePort{{Name: "text", Required: true, SingleValue: true, Columns: fakePipeColumns("a", "string", "b", "string")}}, Outputs: out}, code: "pipe_input_schema", message: "declared single-value with 2 columns"},
		{name: "no outputs", source: source("| p"), contract: &TugQLPipeContract{Inputs: in}, code: "pipe_output", message: "it has 0 outputs"},
		{name: "unknown output", source: source("| p.rejected"), contract: &TugQLPipeContract{Inputs: in, Outputs: out}, code: "pipe_output", message: "there is no output rejected"},
		{name: "required output discarded", source: source("| p.accepted"), contract: &TugQLPipeContract{Inputs: in, Outputs: []TugQLPipePort{{Name: "accepted", Columns: typed}, {Name: "rejected", Required: true, Columns: typed}}}, code: "pipe_required_output", message: "output rejected is required and would be discarded"},
		{name: "untyped output", source: source("| p"), contract: &TugQLPipeContract{Inputs: in, Outputs: []TugQLPipePort{{Name: "out"}}}, code: "pipe_untyped_output", message: "output out declares no columns"},
		{name: "output column without a name", source: source("| p"), contract: &TugQLPipeContract{Inputs: in, Outputs: []TugQLPipePort{{Name: "out", Columns: fakePipeColumns("", "string")}}}, code: "pipe_output_type", message: "uniquely named columns"},
		{name: "output column twice", source: source("| p"), contract: &TugQLPipeContract{Inputs: in, Outputs: []TugQLPipePort{{Name: "out", Columns: fakePipeColumns("a", "string", "a", "string")}}}, code: "pipe_output_type", message: "uniquely named columns"},
		{name: "output column type", source: source("| p"), contract: &TugQLPipeContract{Inputs: in, Outputs: []TugQLPipePort{{Name: "out", Columns: fakePipeColumns("a", "object")}}}, code: "pipe_output_type", message: `output column a has unsupported type "object"`},
		{name: "second stage input", source: "pipes (\n  lower\n  p\n)\n" + pipeRootQuery + "| lower | p", contract: &TugQLPipeContract{Inputs: []TugQLPipePort{{Name: "in", Required: true, Columns: fakePipeColumns("Email", "string")}}, Outputs: out}, code: "pipe_input_schema", message: "needs column Email"},
		{name: "input query does not resolve", source: "pipes (\n  p\n)\nfrom Invoice as i\nselect i.Secret\n| p", contract: &TugQLPipeContract{Inputs: in, Outputs: out}, code: "unauthorized_field"},
		{name: "cte input query does not resolve", source: "pipes (\n  p\n)\nwith A as (\n  from Invoice as i\n  select i.Secret\n) | p\nfrom A as a\nselect a.Id", contract: &TugQLPipeContract{Inputs: in, Outputs: out}, code: "unauthorized_field"},
		{name: "column the pipe does not produce", source: "pipes (\n  p\n)\nwith A as (\n" + "  from Invoice as i\n  select i.InvoiceId as Id, i.Secret2\n) | p\nfrom A as a\nselect a.Id", contract: &TugQLPipeContract{Inputs: in, Outputs: out}, code: "unauthorized_field"},
		{name: "outer query reads a column the pipe dropped", source: "pipes (\n  stats\n)\nwith A as (\n  " + strings.ReplaceAll(strings.TrimSpace(pipeRootQuery), "\n", "\n  ") + "\n) | stats\nfrom A as a\nselect a.Total", code: "unauthorized_field"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := newFakePipeCatalog()
			if tc.contract != nil {
				catalog.contracts["p"] = *tc.contract
			}
			resolved, diagnostics := resolvePipes(t, tc.source, TugQLResolveContext{Pipes: catalog, Bindings: tc.bindings})
			if len(diagnostics) != 1 || diagnostics[0].Code != tc.code || !strings.Contains(diagnostics[0].Message, tc.message) {
				t.Fatalf("diagnostics = %#v, want %s %q", diagnostics, tc.code, tc.message)
			}
			if diagnostics[0].Span.Start != (TugQLPosition{Line: 1, Column: 1}) {
				t.Fatalf("span = %#v", diagnostics[0].Span)
			}
			if resolved.Query != nil || resolved.Pipes != nil {
				t.Fatalf("a failed resolution returned a query: %#v", resolved)
			}
		})
	}
}

// A document that uses pipes cannot resolve in a host without pipe support.
func TestTugQLPipeResolveWithoutCatalogFailsClosed(t *testing.T) {
	for _, source := range []string{
		"pipes (\n  lower\n)\n" + pipeRootQuery + "| lower",
		"pipes (\n  lower\n)\nwith A as (\n  from Invoice as i\n  select i.InvoiceId as Id\n) | lower\nfrom A as a\nselect a.Id",
	} {
		resolved, diagnostics := resolvePipes(t, source, TugQLResolveContext{})
		if len(diagnostics) != 1 || diagnostics[0].Code != "pipes_unsupported" || !strings.Contains(diagnostics[0].Message, "pipe extensions are not available in this host") || resolved.Query != nil {
			t.Fatalf("diagnostics = %#v", diagnostics)
		}
	}
}

func TestTugQLPipeResolveAcceptedShapes(t *testing.T) {
	in := []TugQLPipePort{{Name: "in", Required: true, Columns: fakePipeColumns("Total", "number", "Country", "")}, {Name: "lookup"}}
	catalog := newFakePipeCatalog()
	catalog.contracts["p"] = TugQLPipeContract{
		Reference: "fake/p@2",
		Inputs:    in,
		// The only output is the default one whatever its name; type names
		// are matched case-insensitively.
		Outputs: []TugQLPipePort{{Name: "rows", Required: true, Columns: fakePipeColumns("s", "String", "i", "INTEGER", "n", "number", "b", "boolean", "d", "date")}},
		Parameters: []TugQLPipeParameter{
			{Name: "text", Type: "string"}, {Name: "whole", Type: "integer"}, {Name: "ratio", Type: "number"},
			{Name: "flag", Type: "boolean"}, {Name: "skipped", Type: "integer"}, {Name: "defaulted", Type: "integer", Required: true, HasDefault: true},
			{Name: "bound", Type: "integer"}, {Name: "wide", Type: "Number"},
		},
	}
	// split has two optional outputs, one of them named out.
	catalog.contracts["split"] = TugQLPipeContract{Reference: "fake/split@1", Inputs: []TugQLPipePort{{Name: "in", Required: true}}, Outputs: []TugQLPipePort{
		{Name: "rejected", Columns: fakePipeColumns("reason", "string")}, {Name: "out", Columns: fakeInvoiceColumns},
	}}
	const source = `pipes (
  p = 'std:p@2'
  split
)
parameters (
  @Ratio integer default 2
  @Skipped integer default 3
  @Bound integer default 1
  @Wide integer default 7
)
with Kept as (
  from Invoice as i
  select i.InvoiceId as Id, i.Total, i.BillingCountry as Country
) | split
with Rejected as (
  from Invoice as i
  select i.InvoiceId as Id, i.Total, i.BillingCountry as Country
) | split.rejected
with Result as (
  from Kept as k
  select k.Id, k.Total, k.Country
) | p(text = 'a', whole = -3, ratio = @Ratio, flag = true, skipped = @Skipped, bound = @Bound, wide = @Wide)
from Result as r
join Rejected as x
  on x.reason = r.s
select r.s, r.i, r.n, r.b, r.d, x.reason
`
	resolved := mustResolvePipes(t, source, TugQLResolveContext{Pipes: catalog, Bindings: []TugQLBinding{{Name: "Bound", Set: true, Value: int64(9)}, {Name: "Wide", Set: true, Value: float64(7)}, {Name: "Skipped", Set: true}}})
	types := map[string]string{}
	for _, column := range resolved.Columns {
		types[column.Name] = column.Type
	}
	if want := map[string]string{"s": "string", "i": "integer", "n": "number", "b": "boolean", "d": "date", "reason": "string"}; !reflect.DeepEqual(types, want) {
		t.Fatalf("types = %v", types)
	}
	if len(resolved.Pipes.Sources) != 3 {
		t.Fatalf("sources = %#v", resolved.Pipes.Sources)
	}
	result := resolved.Pipes.Sources[2]
	// A chain over a pipe-backed CTE reads the pipe database, so it is federated.
	if result.Name != "Result" || !result.Federated || resolved.Pipes.Sources[0].Federated {
		t.Fatalf("source = %#v", result)
	}
	call := result.Calls[0]
	want := map[string]any{"text": "a", "whole": int64(-3), "ratio": int64(2), "flag": true, "bound": int64(9), "wide": int64(7)}
	if !reflect.DeepEqual(call.Parameters, want) || call.Reference != "fake/p@2" || call.Input != "in" || call.Output != "rows" {
		t.Fatalf("call = %#v", call)
	}
	if got := resolved.Pipes.Sources[1].Calls[0].Output; got != "rejected" {
		t.Fatalf("output = %s", got)
	}
	if resolved.SchemaVersion != "default-v1" {
		t.Fatalf("schema version = %q", resolved.SchemaVersion)
	}
}

// Two chains may have the same name at different nesting levels, and a CTE may
// be called like the root chain's output; their sources stay distinct.
func TestTugQLPipeSourceNamesAreUnique(t *testing.T) {
	const source = `pipes (
  lower
)
with result as (
  with Deep as (
    from Invoice as i
    select i.InvoiceId as Id, i.Total, i.BillingCountry as Country
  ) | lower
  from Deep as r
  select r.Id, r.Total, r.Country
) | lower
with Other as (
  with Deep as (
    from Invoice as i
    select i.InvoiceId as Id, i.Total, i.BillingCountry as Country
  ) | lower
  from Deep as r
  select r.Id, r.Total, r.Country
)
from Other as r
join result as x
  on x.Id = r.Id
select r.Id, r.Total, x.Country
| lower
`
	resolved := mustResolvePipes(t, source, TugQLResolveContext{})
	var names []string
	for _, pipeSource := range resolved.Pipes.Sources {
		names = append(names, pipeSource.Name)
	}
	if want := []string{"Deep", "result", "Deep_2", "result_2"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("names = %v", names)
	}
}

// A chain whose input has no lineage still resolves, with empty lineage.
func TestTugQLPipeLineageOfConstantInput(t *testing.T) {
	catalog := newFakePipeCatalog()
	catalog.contracts["p"] = fakePipeContract("fake/p", fakePipeColumns("n", "integer"))
	resolved := mustResolvePipes(t, "pipes (\n  p\n)\nfrom Invoice as i\nselect 1 as One\n| p", TugQLResolveContext{Pipes: catalog})
	if len(resolved.Columns) != 1 || resolved.Columns[0].Name != "n" || len(resolved.Columns[0].Lineage) != 0 {
		t.Fatalf("columns = %#v", resolved.Columns)
	}
}

// The canonical OpenFlange example: `select c.Email` then `| lower | mask`.
// Both pipes take a single value, so the column name the query or the
// previous stage uses does not have to match the port's; and mask has a
// required output `email` and an optional `rejected`, so the chain reads
// `email` without a port suffix.
func TestTugQLPipeSingleValueChainAndRequiredDefaultOutput(t *testing.T) {
	catalog := &fakePipeCatalog{contracts: map[string]TugQLPipeContract{
		"lower": {Reference: "std/lower@1",
			Inputs:  []TugQLPipePort{{Name: "text", Required: true, SingleValue: true, Columns: fakePipeColumns("text", "string")}},
			Outputs: []TugQLPipePort{{Name: "text", Required: true, Columns: fakePipeColumns("text", "string")}}},
		"mask": {Reference: "openflange/mask-email@1",
			Inputs: []TugQLPipePort{{Name: "email", Required: true, SingleValue: true, Columns: fakePipeColumns("email", "string")}},
			Outputs: []TugQLPipePort{
				{Name: "rejected", Columns: fakePipeColumns("rejected", "string")},
				{Name: "email", Required: true, Columns: fakePipeColumns("email", "string")},
			}},
		// untyped takes one value of any type.
		"untyped": {Reference: "std/any@1",
			Inputs:  []TugQLPipePort{{Name: "item", Required: true, SingleValue: true}},
			Outputs: []TugQLPipePort{{Name: "item", Required: true, Columns: fakePipeColumns("item", "integer")}}},
	}}
	const source = "pipes (\n  lower\n  mask\n  untyped\n)\nwith Masked as (\n  from Customer as c\n  select c.Email\n) | lower | mask\nwith Counted as (\n  from Customer as c\n  select c.CustomerId\n) | untyped\nfrom Masked as m\njoin Counted as n\n  on n.item = n.item\nselect m.email, n.item"
	resolved := mustResolvePipes(t, source, TugQLResolveContext{Pipes: catalog})
	calls := resolved.Pipes.Sources[0].Calls
	if calls[0].Input != "text" || calls[0].Output != "text" || !reflect.DeepEqual(calls[0].InputColumns, fakePipeColumns("Email", "string")) {
		t.Fatalf("lower = %#v", calls[0])
	}
	if calls[1].Input != "email" || calls[1].Output != "email" || !reflect.DeepEqual(calls[1].InputColumns, fakePipeColumns("text", "string")) || !reflect.DeepEqual(calls[1].OutputColumns, fakePipeColumns("email", "string")) {
		t.Fatalf("mask = %#v", calls[1])
	}
	if resolved.Columns[0].Name != "email" || resolved.Columns[0].Type != "string" || !reflect.DeepEqual(resolved.Columns[0].Lineage, []TugQLOutputLineage{{Source: "c", Field: "Email"}}) {
		t.Fatalf("columns = %#v", resolved.Columns)
	}
}
