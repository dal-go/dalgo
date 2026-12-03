package tugql

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
)

func pipeRowsText(rows []map[string]any) string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		keys := make([]string, 0, len(row))
		for key := range row {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, fmt.Sprintf("%s=%v", key, row[key]))
		}
		out = append(out, strings.Join(parts, " "))
	}
	sort.Strings(out)
	return strings.Join(out, "; ")
}

// The stats example of the README: a CTE is sent through two pipes, and the
// query on top filters and projects the aggregate the last pipe produced.
func TestTugQLPipesEndToEndCTEChain(t *testing.T) {
	const source = `databases (
  sales
)
pipes (
  stats = 'openflange/r-summary@^0.1'
  lower
)
with Stat as (
  from sales::Invoice as i
  where i.BillingCountry = 'USA'
  select i.InvoiceId as Id, i.Total, i.BillingCountry as Country
) | lower | stats(digits = 1)
from Stat as s
where s.count > 1
select s.mean as Mean, s.count as Invoices
`
	catalog := newFakePipeCatalog()
	resolved := mustResolvePipes(t, source, TugQLResolveContext{Pipes: catalog})
	if want := []string{"lower=", "stats=openflange/r-summary@^0.1"}; !reflect.DeepEqual(catalog.lookups, want) {
		t.Fatalf("lookups = %v, want %v", catalog.lookups, want)
	}
	if resolved.SchemaVersion != "sales-v1" {
		t.Fatalf("schema version = %q", resolved.SchemaVersion)
	}
	lineage := []TugQLOutputLineage{{Source: "i", Field: "InvoiceId"}, {Source: "i", Field: "Total"}, {Source: "i", Field: "BillingCountry"}}
	wantColumns := []TugQLOutputColumn{{Name: "Mean", Type: "number", Lineage: lineage}, {Name: "Invoices", Type: "integer", Lineage: lineage}}
	if !reflect.DeepEqual(resolved.Columns, wantColumns) {
		t.Fatalf("columns = %#v", resolved.Columns)
	}
	plan := resolved.Pipes
	if plan == nil || !plan.Federated || len(plan.Sources) != 1 {
		t.Fatalf("plan = %#v", plan)
	}
	stat := plan.Sources[0]
	if stat.Name != "Stat" || !stat.Federated || len(stat.Calls) != 2 || !reflect.DeepEqual(stat.Columns, fakePipeColumns("count", "integer", "mean", "number")) {
		t.Fatalf("source = %#v", stat)
	}
	wantCall := TugQLPipeCall{Alias: "stats", Reference: "fake/stats@1.0.0", Input: "in", Output: "out", Parameters: map[string]any{"digits": int64(1)}, InputColumns: fakeInvoiceColumns, OutputColumns: stat.Columns}
	if !reflect.DeepEqual(stat.Calls[1], wantCall) {
		t.Fatalf("call = %#v", stat.Calls[1])
	}
	if stat.Calls[0].Parameters != nil || !reflect.DeepEqual(stat.Calls[0].InputColumns, fakeInvoiceColumns) {
		t.Fatalf("call = %#v", stat.Calls[0])
	}
	// The input query is lowered like any root query: its filter stays in it.
	if text := stat.Query.String(); !strings.Contains(text, "BillingCountry = 'USA'") {
		t.Fatalf("input query = %s", text)
	}
	// The root query reads the chain's output as a source of the pipe database.
	if text := resolved.Query.String(); strings.Contains(text, "BillingCountry") {
		t.Fatalf("root query = %s", text)
	}

	sales, runner := newFakeSalesDatabase(t), &fakePipeRunner{}
	reader, err := ExecuteTugQL(context.Background(), resolved, TugQLExecuteOptions{Pipes: runner, Databases: fakeDatabases(sales)})
	if got := pipeRowsText(readPipeRows(t, reader, err)); got != "Invoices=2 Mean=550.5" {
		t.Fatalf("rows = %s", got)
	}
	if sales.queries != 1 || len(runner.calls) != 2 {
		t.Fatalf("queries = %d, pipe calls = %d", sales.queries, len(runner.calls))
	}

	// The filter on the pipe's output is evaluated above the pipe.
	filtered := mustResolvePipes(t, strings.Replace(source, "s.count > 1", "s.count > 2", 1), TugQLResolveContext{})
	reader, err = ExecuteTugQL(context.Background(), filtered, TugQLExecuteOptions{Pipes: &fakePipeRunner{}, Databases: fakeDatabases(sales)})
	if rows := readPipeRows(t, reader, err); len(rows) != 0 {
		t.Fatalf("rows = %v", rows)
	}
}

// The email-masking example of the README: the chain follows the root query,
// so the document's result is the pipe's output. The query reads the default
// database.
func TestTugQLPipesEndToEndRootChain(t *testing.T) {
	const source = `pipes (
  mask = './pipes/mask-email'
)
parameters (
  @Keep integer default 2
)
from Customer as c
where c.Country = 'usa'
select c.CustomerId as Id, c.Email
| mask(character = '#', keep = @Keep)
`
	resolved := mustResolvePipes(t, source, TugQLResolveContext{})
	if resolved.SchemaVersion != "default-v1" || !resolved.Pipes.Federated || resolved.Pipes.Sources[0].Federated || resolved.Pipes.Sources[0].Name != "result" {
		t.Fatalf("resolved = %#v", resolved)
	}
	lineage := []TugQLOutputLineage{{Source: "c", Field: "CustomerId"}, {Source: "c", Field: "Email"}}
	if want := []TugQLOutputColumn{{Name: "Id", Type: "integer", Lineage: lineage}, {Name: "Email", Type: "string", Lineage: lineage}}; !reflect.DeepEqual(resolved.Columns, want) {
		t.Fatalf("columns = %#v", resolved.Columns)
	}
	database, runner := newFakeSalesDatabase(t), &fakePipeRunner{}
	reader, err := ExecuteTugQL(context.Background(), resolved, TugQLExecuteOptions{Pipes: runner, Default: database})
	if got := pipeRowsText(readPipeRows(t, reader, err)); got != "Email=al###@example.com Id=1" {
		t.Fatalf("rows = %s", got)
	}
	if want := map[string]any{"character": "#", "keep": int64(2)}; !reflect.DeepEqual(runner.calls[0].Parameters, want) {
		t.Fatalf("parameters = %#v", runner.calls[0].Parameters)
	}
	// A bound value replaces the default.
	bound := mustResolvePipes(t, source, TugQLResolveContext{Bindings: []TugQLBinding{{Name: "Keep", Set: true, Value: 1}}})
	reader, err = ExecuteTugQL(context.Background(), bound, TugQLExecuteOptions{Pipes: &fakePipeRunner{}, Default: database})
	if got := pipeRowsText(readPipeRows(t, reader, err)); got != "Email=a####@example.com Id=1" {
		t.Fatalf("rows = %s", got)
	}
}

// A pipe-backed CTE composes like any other: it is joined to a table, read
// twice, limited and ordered by the engine-independent executor, and its chain
// runs once.
func TestTugQLPipesEndToEndComposition(t *testing.T) {
	const source = `databases (
  sales
)
pipes (
  lower
  upper
  mask
)
with Lowered as (
  from sales::Invoice as i
  select i.InvoiceId as Id, i.Total, i.BillingCountry as Country
) | upper | lower
with Masked as (
  from sales::Customer as c
  select c.CustomerId as Id, c.Email
) | mask
from Lowered as l
join sales::Customer as c
  on c.Country = l.Country
join Masked as m
  on m.Id = c.CustomerId
join Lowered as again
  on again.Id = l.Id
where l.Total > 100
order by l.Id desc
limit 5
select l.Id, m.Email, again.Country
`
	resolved := mustResolvePipes(t, source, TugQLResolveContext{})
	if names := []string{resolved.Pipes.Sources[0].Name, resolved.Pipes.Sources[1].Name}; !reflect.DeepEqual(names, []string{"Lowered", "Masked"}) {
		t.Fatalf("sources = %v", names)
	}
	sales, runner := newFakeSalesDatabase(t), &fakePipeRunner{}
	reader, err := ExecuteTugQL(context.Background(), resolved, TugQLExecuteOptions{Pipes: runner, Databases: fakeDatabases(sales)})
	rows := readPipeRows(t, reader, err)
	if got := pipeRowsText(rows); got != "Country=usa Email=a****@example.com Id=1; Country=usa Email=a****@example.com Id=2" {
		t.Fatalf("rows = %s", got)
	}
	if fmt.Sprint(rows[0]["Id"]) != "2" {
		t.Fatalf("order = %v", rows)
	}
	if len(runner.calls) != 3 {
		t.Fatalf("a chain must run once however often its output is read: %d calls", len(runner.calls))
	}
}

// A query that reads a pipe's output and the default database runs through
// the federated executor, with the default database under its reserved name.
func TestTugQLPipesEndToEndDefaultDatabaseComposition(t *testing.T) {
	const source = `pipes (
  mask
  upper
)
with Masked as (
  from Customer as c
  select c.CustomerId as Id, c.Email
) | mask
with Loud as (
  from Masked as m
  join Invoice as i
    on i.InvoiceId = m.Id
  select m.Id, i.Total, i.BillingCountry as Country
) | upper
from Loud as l
join Customer as c
  on c.CustomerId = l.Id
join Masked as m
  on m.Id = l.Id
where l.Total > 100
select l.Country, m.Email, c.Country as Home
`
	resolved := mustResolvePipes(t, source, TugQLResolveContext{})
	if !resolved.Pipes.Federated || resolved.Pipes.Sources[0].Federated || !resolved.Pipes.Sources[1].Federated {
		t.Fatalf("plan = %#v", resolved.Pipes)
	}
	database, runner := newFakeSalesDatabase(t), &fakePipeRunner{}
	reader, err := ExecuteTugQL(context.Background(), resolved, TugQLExecuteOptions{Pipes: runner, Default: database})
	if got := pipeRowsText(readPipeRows(t, reader, err)); got != "Country=USA Email=a****@example.com Home=usa; Country=USA Email=b**@example.org Home=canada" {
		t.Fatalf("rows = %s", got)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("pipe calls = %d", len(runner.calls))
	}
	// Without a default executor the default database cannot be read.
	if _, err := ExecuteTugQL(context.Background(), resolved, TugQLExecuteOptions{Pipes: &fakePipeRunner{}}); err == nil || !strings.Contains(err.Error(), "no default executor was supplied") {
		t.Fatalf("err = %v", err)
	}
}

// Without pipes a document resolves and runs exactly as before; ExecuteTugQL
// only picks the existing executor.
func TestTugQLPipesLeavePipeFreeDocumentsAlone(t *testing.T) {
	const source = "databases (\n  sales\n)\nfrom sales::Invoice as i\nwhere i.Total > 100\nselect i.InvoiceId"
	resolved, diagnostics := resolvePipes(t, source, TugQLResolveContext{})
	if len(diagnostics) != 0 || resolved.Pipes != nil {
		t.Fatalf("resolved = %#v %#v", resolved, diagnostics)
	}
	withCatalog, diagnostics := resolvePipes(t, source, TugQLResolveContext{Pipes: newFakePipeCatalog()})
	if len(diagnostics) != 0 || withCatalog.Pipes != nil || withCatalog.Query.String() != resolved.Query.String() || !reflect.DeepEqual(withCatalog.Columns, resolved.Columns) {
		t.Fatalf("a catalog changed a pipe-free resolution: %#v", withCatalog)
	}
	sales := newFakeSalesDatabase(t)
	reader, err := ExecuteTugQL(context.Background(), resolved, TugQLExecuteOptions{Databases: fakeDatabases(sales)})
	if rows := readPipeRows(t, reader, err); len(rows) != 2 {
		t.Fatalf("rows = %v", rows)
	}
	direct, err := dal.ExecuteFederatedQuery(context.Background(), resolved.Query, fakeDatabases(sales))
	if rows := readPipeRows(t, direct, err); len(rows) != 2 {
		t.Fatalf("rows = %v", rows)
	}
	local, diagnostics := resolvePipes(t, "from Invoice as i\nselect i.InvoiceId", TugQLResolveContext{})
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	reader, err = ExecuteTugQL(context.Background(), local, TugQLExecuteOptions{Default: sales})
	if rows := readPipeRows(t, reader, err); len(rows) != 3 {
		t.Fatalf("rows = %v", rows)
	}
	if _, err = ExecuteTugQL(context.Background(), local, TugQLExecuteOptions{}); err == nil || !strings.Contains(err.Error(), "no default executor") {
		t.Fatalf("err = %v", err)
	}
	if _, err = ExecuteTugQL(context.Background(), TugQLResolved{}, TugQLExecuteOptions{}); err == nil || !strings.Contains(err.Error(), "no query") {
		t.Fatalf("err = %v", err)
	}
}

// The canonical example end to end, with the host mapping a catalog applies
// to single-value ports: the one input column's value is unwrapped to the
// item, and the produced item is wrapped as {<output port name>: value}.
func TestTugQLPipesEndToEndSingleValuePorts(t *testing.T) {
	single := func(port string) []TugQLPipePort {
		return []TugQLPipePort{{Name: port, Required: true, SingleValue: true, Columns: fakePipeColumns(port, "string")}}
	}
	catalog := &fakePipeCatalog{contracts: map[string]TugQLPipeContract{
		"lower": {Reference: "std/lower@1", Inputs: single("text"), Outputs: []TugQLPipePort{{Name: "text", Required: true, Columns: fakePipeColumns("text", "string")}}},
		"mask": {Reference: "openflange/mask-email@1", Inputs: single("email"), Outputs: []TugQLPipePort{
			{Name: "email", Required: true, Columns: fakePipeColumns("email", "string")},
			{Name: "rejected", Columns: fakePipeColumns("rejected", "string")},
		}},
	}}
	values := func(apply func(string) string) pipeOverride {
		return func(_ context.Context, call TugQLPipeCall, input TugQLRowIterator) (TugQLRowIterator, error) {
			return &fakeMapRows{input: input, apply: func(row map[string]any) map[string]any {
				item, _ := row[call.InputColumns[0].Name].(string)
				return map[string]any{call.Output: apply(item)}
			}}, nil
		}
	}
	runner := &fakePipeRunner{override: map[string]pipeOverride{
		"lower": values(strings.ToLower),
		"mask": values(func(email string) string {
			at := strings.IndexByte(email, '@')
			return email[:1] + strings.Repeat("*", at-1) + email[at:]
		}),
	}}
	const source = "pipes (\n  lower\n  mask\n)\nwith Masked as (\n  from Customer as c\n  select c.Email\n) | lower | mask\nfrom Masked as m\nselect m.email"
	resolved := mustResolvePipes(t, source, TugQLResolveContext{Pipes: catalog})
	reader, err := ExecuteTugQL(context.Background(), resolved, TugQLExecuteOptions{Pipes: runner, Default: newFakeSalesDatabase(t)})
	if got := pipeRowsText(readPipeRows(t, reader, err)); got != "email=a****@example.com; email=b**@example.org" {
		t.Fatalf("rows = %s", got)
	}
}
