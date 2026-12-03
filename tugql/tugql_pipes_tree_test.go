package tugql

import (
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const pipeTreeSample = `pipes (
  lower
  p = 'std:p@1'
)
parameters (
  @N integer default 1
)
with A as (
  with Deep as (
    from Invoice as i
    select i.InvoiceId as Id, i.Total, i.BillingCountry as Country
  ) | lower
  from Deep as d
  select d.Id, d.Total, d.Country
) | lower(a = 1, b = @N, c = 'x', d = true).out
from A as a
select a.Id, a.Total, a.Country
| p(n = @N)`

func parsePipeTree(t *testing.T, source string) TugQLTree {
	t.Helper()
	doc, diagnostics := ParseTugQL(source)
	if len(diagnostics) != 0 {
		t.Fatalf("parse: %#v", diagnostics)
	}
	return *doc.Tree
}

// The tree, its YAML envelope and the text all carry the same pipes.
func TestTugQLPipeTreeRoundTrips(t *testing.T) {
	tree := parsePipeTree(t, pipeTreeSample)
	if printed, diagnostics := PrintTugQL(tree); len(diagnostics) != 0 || printed != pipeTreeSample {
		t.Fatalf("print = %q %#v", printed, diagnostics)
	}
	encoded, err := yaml.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"pipes:\n    - name: lower\n    - name: p\n      target: std:p@1\n", "pipeline:\n    - pipe: p\n      arguments:\n        - name: \"n\"\n          expression:\n            param: \"N\"\n", "output: out\n"} {
		if !strings.Contains(string(encoded), want) {
			t.Fatalf("YAML lacks %q:\n%s", want, encoded)
		}
	}
	var decoded TugQLTree
	if err := yaml.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if printed, diagnostics := PrintTugQL(decoded); len(diagnostics) != 0 || printed != pipeTreeSample {
		t.Fatalf("print of decoded tree = %q %#v", printed, diagnostics)
	}
	again, err := yaml.Marshal(decoded)
	if err != nil || string(again) != string(encoded) {
		t.Fatalf("YAML is not stable: %v\n%s", err, again)
	}
	// A tree paired with its source resolves; a tree whose chain differs from
	// the source does not.
	catalog := newFakePipeCatalog()
	catalog.contracts["p"] = fakePipeContract("fake/p", fakeInvoiceColumns, TugQLPipeParameter{Name: "n", Type: "integer"})
	catalog.contracts["lower"] = fakePipeContract("fake/lower@1.0.0", fakeInvoiceColumns,
		TugQLPipeParameter{Name: "a", Type: "integer"}, TugQLPipeParameter{Name: "b", Type: "integer"}, TugQLPipeParameter{Name: "c", Type: "string"}, TugQLPipeParameter{Name: "d", Type: "boolean"})
	context := TugQLResolveContext{AuthorizedSchemas: fakePipeSchemas(""), Pipes: catalog, Bindings: []TugQLBinding{{Name: "N", Set: true, Value: 4}}}
	metadata := TugQLSourceMetadata{Format: "tugql", Version: 1}
	resolved, diagnostics := ResolveTugQL(TugQLDocument{Source: pipeTreeSample, SourceMetadata: metadata, Tree: &decoded}, context)
	if len(diagnostics) != 0 {
		t.Fatalf("resolve: %#v", diagnostics)
	}
	// Parameters reach chain arguments at every nesting level.
	if got := resolved.Pipes.Sources[1].Calls[0].Parameters; !reflect.DeepEqual(got, map[string]any{"a": int64(1), "b": int64(4), "c": "x", "d": true}) {
		t.Fatalf("parameters = %#v", got)
	}
	if got := resolved.Pipes.Sources[2].Calls[0].Parameters; !reflect.DeepEqual(got, map[string]any{"n": int64(4)}) {
		t.Fatalf("parameters = %#v", got)
	}
	changed := parsePipeTree(t, strings.Replace(pipeTreeSample, "| p(n = @N)", "| p(n = 2)", 1))
	if _, diagnostics := ResolveTugQL(TugQLDocument{Source: pipeTreeSample, SourceMetadata: metadata, Tree: &changed}, context); len(diagnostics) != 1 || diagnostics[0].Code != "source_tree_mismatch" {
		t.Fatalf("diagnostics = %#v", diagnostics)
	}
}

func TestTugQLPipeYAMLRejectsInvalidShapes(t *testing.T) {
	const head = "format: tugqtree\nversion: 1\n"
	const query = "query:\n  from: {name: Invoice}\n"
	for name, tc := range map[string]struct{ yaml, want string }{
		"pipes not a sequence":       {head + "pipes: {name: p}\n" + query + "pipeline: [{pipe: p}]\n", "pipes must be a sequence"},
		"pipe with unknown key":      {head + "pipes: [{name: p, version: 1}]\n" + query + "pipeline: [{pipe: p}]\n", "pipes[0]"},
		"pipeline not a sequence":    {head + "pipes: [{name: p}]\n" + query + "pipeline: {pipe: p}\n", "pipeline must be a sequence"},
		"stage with unknown key":     {head + "pipes: [{name: p}]\n" + query + "pipeline: [{pipe: p, port: out}]\n", "pipeline[0]"},
		"arguments not a sequence":   {head + "pipes: [{name: p}]\n" + query + "pipeline: [{pipe: p, arguments: {name: a}}]\n", "pipeline[0]: arguments must be a sequence"},
		"argument with unknown key":  {head + "pipes: [{name: p}]\n" + query + "pipeline: [{pipe: p, arguments: [{name: a, value: 1}]}]\n", "pipeline[0]"},
		"argument expression shape":  {head + "pipes: [{name: p}]\n" + query + "pipeline: [{pipe: p, arguments: [{name: a, expression: {value: 1, bogus: 2}}]}]\n", "pipeline[0]"},
		"definition pipeline shape":  {head + "pipes: [{name: p}]\ndefinitions:\n  - kind: cte\n    name: A\n    query: {query: {from: {name: Invoice}}}\n    pipeline: {pipe: p}\n" + "query:\n  from: {name: A}\n", "pipeline must be a sequence"},
		"stage pipe is not an alias": {head + "pipes: [{name: p}]\n" + query + "pipeline: [{pipe: select}]\n", "pipeline[0]: pipe must be a declared pipe alias"},
		"import with a pipeline":     {head + "pipes: [{name: p}]\ndefinitions:\n  - kind: import\n    name: A\n    path: ./a\n    pipeline: [{pipe: p}]\n" + "query:\n  from: {name: A}\n", "cannot have query or pipeline"},
		"definition stage invalid":   {head + "pipes: [{name: p}]\ndefinitions:\n  - kind: cte\n    name: A\n    query: {query: {from: {name: Invoice}}}\n    pipeline: [{pipe: p, output: 'a b'}]\n" + "query:\n  from: {name: A}\n", "pipeline[0]: output must be a port name"},
		"scalar body with a chain":   {head + "pipes: [{name: p}]\nquery:\n  from: {name: Invoice}\n  columns:\n    - as: Top\n      query:\n        definitions:\n          - kind: cte\n            name: A\n            query: {query: {from: {name: Invoice}}}\n            pipeline: [{pipe: p}]\n        query: {from: {name: A}}\n", "a pipe chain is not supported inside a scalar subquery"},
	} {
		var tree TugQLTree
		err := yaml.Unmarshal([]byte(tc.yaml), &tree)
		if err == nil {
			// The shape is valid YAML; the values are checked when the tree is used.
			_, err = yaml.Marshal(tree)
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

// A caller-built tree is held to the rules the parser enforces.
func TestTugQLPipeTreeValidation(t *testing.T) {
	value := func(v any) map[string]any { return map[string]any{"value": v} }
	for name, tc := range map[string]struct {
		change func(tree *TugQLTree)
		code   string
		want   string
	}{
		"alias is a keyword":               {func(tree *TugQLTree) { tree.Pipes[0].Name = "select" }, "invalid_pipe", `pipe alias "select"`},
		"reference has a newline":          {func(tree *TugQLTree) { tree.Pipes[1].Target = "a\nb" }, "invalid_pipe", "single line"},
		"reference has a password":         {func(tree *TugQLTree) { tree.Pipes[1].Target = "https://u:secret@host/p" }, "pipe_credentials", "must not carry a password"},
		"alias declared twice":             {func(tree *TugQLTree) { tree.Pipes[1].Name = "LOWER" }, "duplicate_pipe", "LOWER"},
		"undeclared alias in root chain":   {func(tree *TugQLTree) { tree.Pipeline[0].Pipe = "other" }, "undeclared_pipe", `"other"`},
		"undeclared alias in nested chain": {func(tree *TugQLTree) { tree.Definitions[0].Query.Definitions[0].Pipeline[0].Pipe = "other" }, "undeclared_pipe", `"other"`},
		"two undeclared aliases": {func(tree *TugQLTree) {
			tree.Definitions[0].Pipeline[0].Pipe, tree.Pipeline[0].Pipe = "one", "two"
		}, "undeclared_pipe", `"one"`},
		"unused alias":          {func(tree *TugQLTree) { tree.Pipeline = nil }, "unused_pipe", "p"},
		"stage alias invalid":   {func(tree *TugQLTree) { tree.Pipeline[0].Pipe = "a b" }, "invalid_tree", "pipeline[0]: pipe must be a declared pipe alias"},
		"stage output invalid":  {func(tree *TugQLTree) { tree.Pipeline[0].Output = "1" }, "invalid_tree", "output must be a port name"},
		"argument name invalid": {func(tree *TugQLTree) { tree.Pipeline[0].Arguments[0].Name = "a b" }, "invalid_tree", "argument names must be unique words"},
		"argument twice": {func(tree *TugQLTree) {
			tree.Pipeline[0].Arguments = append(tree.Pipeline[0].Arguments, tree.Pipeline[0].Arguments[0])
		}, "invalid_tree", "argument names must be unique words"},
		"argument not a value":   {func(tree *TugQLTree) { tree.Pipeline[0].Arguments[0].Expression = map[string]any{"field": "Id"} }, "invalid_tree", "must be a string, integer or boolean value, or a parameter"},
		"argument is a fraction": {func(tree *TugQLTree) { tree.Pipeline[0].Arguments[0].Expression = value(1.5) }, "invalid_tree", "must be a string, integer or boolean value, or a parameter"},
		"argument is null":       {func(tree *TugQLTree) { tree.Pipeline[0].Arguments[0].Expression = value(nil) }, "invalid_tree", "must be a string, integer or boolean value, or a parameter"},
		"argument malformed":     {func(tree *TugQLTree) { tree.Pipeline[0].Arguments[0].Expression = map[string]any{"bogus": 1} }, "invalid_tree", "pipeline[0]: argument n"},
		"nested stage invalid":   {func(tree *TugQLTree) { tree.Definitions[0].Query.Definitions[0].Pipeline[0].Output = "a b" }, "invalid_tree", "output must be a port name"},
	} {
		tree := parsePipeTree(t, pipeTreeSample)
		tc.change(&tree)
		printed, diagnostics := PrintTugQL(tree)
		if printed != "" || len(diagnostics) != 1 || diagnostics[0].Code != tc.code || !strings.Contains(diagnostics[0].Message, tc.want) {
			t.Fatalf("%s: print = %q %#v, want %s %q", name, printed, diagnostics, tc.code, tc.want)
		}
		resolved, diagnostics := ResolveTugQL(TugQLDocument{SourceMetadata: TugQLSourceMetadata{Format: "tugql", Version: 1}, Tree: &tree}, TugQLResolveContext{AuthorizedSchemas: fakePipeSchemas(""), Pipes: newFakePipeCatalog()})
		if resolved.Query != nil || len(diagnostics) != 1 || !strings.Contains(diagnostics[0].Message, tc.want) {
			t.Fatalf("%s: resolve = %#v", name, diagnostics)
		}
		if _, err := yaml.Marshal(tree); tc.code != "undeclared_pipe" && tc.code != "unused_pipe" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Fatalf("%s: marshal err = %v", name, err)
		}
	}
}

func TestTugQLPipeAliasCannotBeADatabaseAlias(t *testing.T) {
	tree := parsePipeTree(t, "databases (\n  sales\n)\npipes (\n  lower\n)\nfrom sales::Invoice as i\nselect i.InvoiceId as Id, i.Total, i.BillingCountry as Country\n| lower")
	tree.Pipes[0].Name, tree.Pipeline[0].Pipe = "Sales", "Sales"
	if _, err := yaml.Marshal(tree); err == nil || !strings.Contains(err.Error(), "also a database alias: Sales") {
		t.Fatalf("err = %v", err)
	}
	if printed, diagnostics := PrintTugQL(tree); printed != "" || len(diagnostics) != 1 || diagnostics[0].Code != "duplicate_pipe" {
		t.Fatalf("print = %q %#v", printed, diagnostics)
	}
}

// Values the text form cannot spell are refused by the printer.
func TestTugQLPipePrintRefusesUnspellableArguments(t *testing.T) {
	tree := parsePipeTree(t, pipeTreeSample)
	tree.Pipeline[0].Arguments[0].Expression = map[string]any{"value": "a\nb"}
	if printed, diagnostics := PrintTugQL(tree); printed != "" || len(diagnostics) != 1 || diagnostics[0].Code != "unsupported_print" || !strings.Contains(diagnostics[0].Message, "pipe argument n") {
		t.Fatalf("print = %q %#v", printed, diagnostics)
	}
	tree = parsePipeTree(t, pipeTreeSample)
	tree.Definitions[0].Pipeline[0].Arguments[2].Expression = map[string]any{"value": "a\nb"}
	if printed, diagnostics := PrintTugQL(tree); printed != "" || len(diagnostics) != 1 || diagnostics[0].Code != "unsupported_print" {
		t.Fatalf("print = %q %#v", printed, diagnostics)
	}
	// Integers of either Go width print, including negative ones.
	for _, value := range []any{-5, int64(-5)} {
		tree = parsePipeTree(t, pipeTreeSample)
		tree.Pipeline[0].Arguments[0].Expression = map[string]any{"value": value}
		if printed, diagnostics := PrintTugQL(tree); len(diagnostics) != 0 || !strings.HasSuffix(printed, "| p(n = -5)") {
			t.Fatalf("print = %q %#v", printed, diagnostics)
		}
	}
}

// Pipe declarations, stages and arguments count against the node budget.
func TestTugQLPipeTreeBudget(t *testing.T) {
	stages := func(n int) []TugQLPipeStage {
		out := make([]TugQLPipeStage, n)
		for i := range out {
			out[i] = TugQLPipeStage{Pipe: "lower"}
		}
		return out
	}
	for name, change := range map[string]func(tree *TugQLTree){
		"declarations": func(tree *TugQLTree) {
			tree.Pipes = make([]TugQLPipe, maxTugQLSemanticNodes+1)
		},
		"root stages":       func(tree *TugQLTree) { tree.Pipeline = stages(maxTugQLSemanticNodes + 1) },
		"definition stages": func(tree *TugQLTree) { tree.Definitions[0].Pipeline = stages(maxTugQLSemanticNodes + 1) },
		"arguments": func(tree *TugQLTree) {
			tree.Pipeline[0].Arguments = make([]TugQLPipeArgument, maxTugQLSemanticNodes+1)
		},
	} {
		tree := parsePipeTree(t, pipeTreeSample)
		change(&tree)
		_, diagnostics := ResolveTugQL(TugQLDocument{SourceMetadata: TugQLSourceMetadata{Format: "tugql", Version: 1}, Tree: &tree}, TugQLResolveContext{})
		if len(diagnostics) != 1 || diagnostics[0].Code != "document_node_limit" {
			t.Fatalf("%s: diagnostics = %#v", name, diagnostics)
		}
	}
}

func TestTugQLPipeParameterAndImportDiagnostics(t *testing.T) {
	for name, tc := range map[string]struct{ source, code string }{
		"undeclared parameter in root chain":   {"pipes (\n  mask\n)\nfrom Customer as c\nselect c.CustomerId as Id, c.Email\n| mask(keep = @Missing)", "undeclared_parameter"},
		"undeclared parameter in cte chain":    {"pipes (\n  mask\n)\nwith A as (\n  from Customer as c\n  select c.CustomerId as Id, c.Email\n) | mask(keep = @Missing)\nfrom A as a\nselect a.Id", "undeclared_parameter"},
		"undeclared parameter in nested chain": {"pipes (\n  mask\n)\nwith A as (\n  with B as (\n    from Customer as c\n    select c.CustomerId as Id, c.Email\n  ) | mask(keep = @Missing)\n  from B as b\n  select b.Id\n)\nfrom A as a\nselect a.Id", "undeclared_parameter"},
	} {
		doc, diagnostics := ParseTugQL(tc.source)
		if len(diagnostics) == 0 {
			_, diagnostics = ResolveTugQL(doc, TugQLResolveContext{AuthorizedSchemas: fakePipeSchemas(""), Pipes: newFakePipeCatalog()})
		}
		if len(diagnostics) == 0 || diagnostics[0].Code != tc.code {
			t.Fatalf("%s: diagnostics = %#v", name, diagnostics)
		}
	}
	// A saved query is imported as a plain query: it cannot declare pipes.
	doc, diagnostics := ParseTugQL("with Saved from './saved'\nfrom Saved as s\nselect s.Id")
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	_, diagnostics = ResolveTugQL(doc, TugQLResolveContext{
		AuthorizedSchemas: fakePipeSchemas(""), Pipes: newFakePipeCatalog(),
		ProjectRoot: "/repo", ImportingPath: "main.tql", ProjectRevision: "r1",
		PinnedImports: []TugQLPinnedImport{{Path: "saved", Revision: "r1", Source: "pipes (\n  mask\n)\nfrom Customer as c\nselect c.CustomerId as Id, c.Email\n| mask"}},
	})
	if len(diagnostics) != 1 || diagnostics[0].Code != "nested_pipes" {
		t.Fatalf("diagnostics = %#v", diagnostics)
	}
}

// The reserved pipe database cannot be named by a document or a tree.
func TestTugQLPipeDatabaseIsReserved(t *testing.T) {
	if _, diagnostics := ParseTugQL("databases (\n  tugql$pipes\n)\nfrom tugql$pipes::result as r\nselect r.Id"); len(diagnostics) == 0 {
		t.Fatal("the reserved database name parsed as an alias")
	}
	for _, name := range []string{TugQLPipeDatabase, TugQLDefaultDatabase} {
		for _, declared := range []bool{true, false} {
			tree := parsePipeTree(t, "databases (\n  sales\n)\nfrom sales::Invoice as i\nselect i.Total")
			tree.Databases[0].Name = name
			if !declared {
				tree.Databases = nil
			}
			tree.Query["from"].(map[string]any)["database"] = name
			resolved, diagnostics := ResolveTugQL(TugQLDocument{SourceMetadata: TugQLSourceMetadata{Format: "tugql", Version: 1}, Tree: &tree}, TugQLResolveContext{AuthorizedSchemas: fakePipeSchemas("databases (")})
			want := map[bool]string{true: "invalid_database", false: "reserved_database"}[declared]
			if resolved.Query != nil || len(diagnostics) != 1 || diagnostics[0].Code != want {
				t.Fatalf("resolved = %#v %#v", resolved, diagnostics)
			}
		}
	}
}

// `||` is one token and never a pipe chain; a bar inside a string is text.
func TestTugQLPipeBarDoesNotChangeOtherBars(t *testing.T) {
	for _, source := range []string{
		"from Invoice as i\nwhere i.BillingCountry = 'a | b || c'\nselect i.Total",
		"pipes (\n  lower\n)\nfrom Invoice as i\nwhere i.BillingCountry = '| lower'\nselect i.InvoiceId as Id, i.Total, i.BillingCountry as Country\n| lower",
	} {
		tree := parsePipeTree(t, source)
		if printed, diagnostics := PrintTugQL(tree); len(diagnostics) != 0 || printed != source {
			t.Fatalf("print = %q %#v", printed, diagnostics)
		}
	}
	tokens, diagnostics := lexTugQL("a || b | c ||| d")
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	var texts []string
	for _, token := range tokens {
		texts = append(texts, token.Text)
	}
	if got := strings.Join(texts, " "); !strings.HasPrefix(got, "a || b | c || | d") {
		t.Fatalf("tokens = %q", got)
	}
}

func TestTugQLPipeFormatting(t *testing.T) {
	doc, diagnostics := ParseTugQL(pipeTreeSample)
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	same, diagnostics := FormatTugQL(doc, TugQLFormatOptions{})
	if len(diagnostics) != 0 || strings.TrimSuffix(same, "\n") != pipeTreeSample {
		t.Fatalf("format = %q %#v", same, diagnostics)
	}
	upper, diagnostics := FormatTugQL(doc, TugQLFormatOptions{KeywordCase: "uppercase", Indentation: "tab"})
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	for _, want := range []string{"PIPES (\n\tlower\n\tp = 'std:p@1'\n)", "\t) | lower\n", ") | lower(a = 1, b = @N, c = 'x', d = true).out\n", "\n| p(n = @N)"} {
		if !strings.Contains(upper, want) {
			t.Fatalf("formatted text lacks %q:\n%s", want, upper)
		}
	}
	reparsed, diagnostics := ParseTugQL(upper)
	if len(diagnostics) != 0 {
		t.Fatalf("formatted text does not parse: %#v", diagnostics)
	}
	back, diagnostics := FormatTugQL(reparsed, TugQLFormatOptions{KeywordCase: "lowercase", Indentation: "two-spaces"})
	if len(diagnostics) != 0 || strings.TrimSuffix(back, "\n") != pipeTreeSample {
		t.Fatalf("format = %q %#v", back, diagnostics)
	}
}
