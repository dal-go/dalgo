package tugql

import (
	"context"
	jsonv1 "encoding/json"
	"errors"
	"io"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/recordset"
	"github.com/dal-go/record"
)

const pipeRootChain = "pipes (\n  lower\n)\n" + pipeRootQuery + "| lower"

// fakeRecords is a records reader over prepared records. It counts Close.
type fakeRecords struct {
	records  []record.Record
	next     int
	nextErr  error
	closed   int
	closeErr error
}

func (r *fakeRecords) Cursor() (string, error) { return "", nil }
func (r *fakeRecords) Close() error            { r.closed++; return r.closeErr }
func (r *fakeRecords) Next() (record.Record, error) {
	if r.next >= len(r.records) {
		if r.nextErr != nil {
			return nil, r.nextErr
		}
		return nil, dal.ErrNoMoreRecords
	}
	r.next++
	return r.records[r.next-1], nil
}

// fakeReaderExecutor answers every query with one reader.
type fakeReaderExecutor struct {
	reader  *fakeRecords
	err     error
	queries int
}

func (e *fakeReaderExecutor) ExecuteQueryToRecordsReader(context.Context, dal.Query) (dal.RecordsReader, error) {
	e.queries++
	if e.err != nil {
		return nil, e.err
	}
	return e.reader, nil
}

func (e *fakeReaderExecutor) ExecuteQueryToRecordsetReader(context.Context, dal.Query, ...recordset.Option) (dal.RecordsetReader, error) {
	return nil, errors.New("not used")
}

func fakeInvoiceRecords(rows ...map[string]any) *fakeRecords {
	reader := &fakeRecords{}
	for i, row := range rows {
		reader.records = append(reader.records, record.NewRecordWithData(record.NewKeyWithID("Invoice", i+1), row))
	}
	return reader
}

func threeInvoices() *fakeRecords {
	return fakeInvoiceRecords(
		map[string]any{"Id": 1, "Total": 600, "Country": "USA", "Secret": "not selected"},
		map[string]any{"Id": 2, "Total": 501, "Country": "USA"},
		map[string]any{"Id": 3, "Total": 5, "Country": "Canada"},
	)
}

type pipeOverride = func(ctx context.Context, call TugQLPipeCall, input TugQLRowIterator) (TugQLRowIterator, error)

// runRootChain runs `<query> | lower` over three invoices with lower replaced.
func runRootChain(t *testing.T, ctx context.Context, lower pipeOverride, options TugQLExecuteOptions) ([]map[string]any, *fakeRecords, error) {
	t.Helper()
	resolved := mustResolvePipes(t, pipeRootChain, TugQLResolveContext{})
	reader := threeInvoices()
	options.Default = &fakeReaderExecutor{reader: reader}
	runner := &fakePipeRunner{}
	if lower != nil {
		runner.override = map[string]pipeOverride{"lower": lower}
	}
	options.Pipes = runner
	result, err := ExecuteTugQL(ctx, resolved, options)
	if err != nil {
		return nil, reader, err
	}
	return readPipeRows(t, result, nil), reader, nil
}

func staticPipe(rows *fakeRows) pipeOverride {
	return func(_ context.Context, _ TugQLPipeCall, _ TugQLRowIterator) (TugQLRowIterator, error) {
		return rows, nil
	}
}

func TestTugQLPipeExecutionFeedsOnlyProjectedColumns(t *testing.T) {
	var fed []map[string]any
	rows, reader, err := runRootChain(t, context.Background(), func(ctx context.Context, call TugQLPipeCall, input TugQLRowIterator) (TugQLRowIterator, error) {
		for {
			row, err := input.Next(ctx)
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			fed = append(fed, row)
		}
		// Missing columns become null; integers of any Go width are accepted.
		return &fakeRows{rows: []map[string]any{{"Id": int8(7), "Total": jsonv1.Number("12")}, {"Id": uint16(8), "Total": float32(3), "Country": "x"}, {}}}, nil
	}, TugQLExecuteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(fed) != 3 || !reflect.DeepEqual(fed[0], map[string]any{"Id": 1, "Total": 600, "Country": "USA"}) {
		t.Fatalf("fed = %#v", fed)
	}
	if got := pipeRowsText(rows); got != "Country=<nil> Id=7 Total=12; Country=<nil> Id=<nil> Total=<nil>; Country=x Id=8 Total=3" {
		t.Fatalf("rows = %s", got)
	}
	if reader.closed != 1 {
		t.Fatalf("input reader closed %d times", reader.closed)
	}
}

func TestTugQLPipeExecutionFailsClosed(t *testing.T) {
	boom := errors.New("boom")
	for _, tc := range []struct {
		name    string
		lower   pipeOverride
		options TugQLExecuteOptions
		want    string
	}{
		{name: "runner error", lower: func(context.Context, TugQLPipeCall, TugQLRowIterator) (TugQLRowIterator, error) { return nil, boom }, want: `pipe source "result": pipe lower: boom`},
		{name: "runner returns no stream", lower: func(context.Context, TugQLPipeCall, TugQLRowIterator) (TugQLRowIterator, error) { return nil, nil }, want: "pipe lower: the pipe runner returned no output stream"},
		{name: "output stream fails", lower: staticPipe(&fakeRows{rows: []map[string]any{{"Id": 1}}, nextErr: boom}), want: "pipe lower: boom"},
		{name: "undeclared column", lower: staticPipe(&fakeRows{rows: []map[string]any{{"Id": 1, "Extra": 1}}}), want: `pipe lower: output out: undeclared column "Extra"`},
		{name: "wrong type", lower: staticPipe(&fakeRows{rows: []map[string]any{{"Id": "one"}}}), want: "pipe lower: output out: column Id: value one (string) is not a integer"},
		{name: "fraction for integer", lower: staticPipe(&fakeRows{rows: []map[string]any{{"Id": 1.5}}}), want: "column Id: value 1.5 (float64) is not a integer"},
		{name: "number for string", lower: staticPipe(&fakeRows{rows: []map[string]any{{"Country": 1}}}), want: "column Country: value 1 (int) is not a string"},
		{name: "close fails", lower: staticPipe(&fakeRows{closeErr: boom}), want: `pipe source "result": boom`},
		{name: "too many rows", lower: nil, options: TugQLExecuteOptions{MaxPipeRows: 2}, want: "the chain produced more than 2 rows"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, reader, err := runRootChain(t, context.Background(), tc.lower, tc.options)
			if err == nil || !strings.Contains(err.Error(), tc.want) || rows != nil {
				t.Fatalf("rows = %v, err = %v, want %q", rows, err, tc.want)
			}
			if reader.closed != 1 {
				t.Fatalf("input reader closed %d times", reader.closed)
			}
		})
	}
	// A row count exactly at the bound is not an error.
	if rows, _, err := runRootChain(t, context.Background(), nil, TugQLExecuteOptions{MaxPipeRows: 3}); err != nil || len(rows) != 3 {
		t.Fatalf("rows = %v, err = %v", rows, err)
	}
	// The first error wins over a close error.
	rows := &fakeRows{rows: []map[string]any{{"Extra": 1}}, closeErr: boom}
	if _, _, err := runRootChain(t, context.Background(), staticPipe(rows), TugQLExecuteOptions{}); err == nil || !strings.Contains(err.Error(), "undeclared column") || rows.closed != 1 {
		t.Fatalf("err = %v, closed = %d", err, rows.closed)
	}
}

func TestTugQLPipeExecutionWithoutRunnerContactsNoEngine(t *testing.T) {
	resolved := mustResolvePipes(t, pipeRootChain, TugQLResolveContext{})
	executor, resolves := &fakeReaderExecutor{reader: threeInvoices()}, 0
	_, err := ExecuteTugQL(context.Background(), resolved, TugQLExecuteOptions{Default: executor, Databases: func(context.Context, string) (dal.QueryExecutor, error) {
		resolves++
		return executor, nil
	}})
	if err == nil || !strings.Contains(err.Error(), "pipe extensions are not available in this host") {
		t.Fatalf("err = %v", err)
	}
	if executor.queries != 0 || resolves != 0 {
		t.Fatalf("an engine was contacted: %d queries, %d resolves", executor.queries, resolves)
	}
}

func TestTugQLPipeExecutionHonoursCancellation(t *testing.T) {
	// Cancelled before the run: the input query is never read.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, reader, err := runRootChain(t, cancelled, nil, TugQLExecuteOptions{}); !errors.Is(err, context.Canceled) || reader.next != 0 || reader.closed != 1 {
		t.Fatalf("err = %v, read = %d, closed = %d", err, reader.next, reader.closed)
	}
	// Cancelled while the chain streams: the run stops at the next row and
	// closes both the pipe's output and the input reader.
	ctx, cancelMid := context.WithCancel(context.Background())
	defer cancelMid()
	var stream *fakeMapRows
	_, reader, err := runRootChain(t, ctx, func(_ context.Context, _ TugQLPipeCall, input TugQLRowIterator) (TugQLRowIterator, error) {
		stream = &fakeMapRows{input: input, apply: func(row map[string]any) map[string]any {
			cancelMid()
			return row
		}}
		return stream, nil
	}, TugQLExecuteOptions{})
	if !errors.Is(err, context.Canceled) || reader.next != 1 || reader.closed != 1 {
		t.Fatalf("err = %v, read = %d, closed = %d", err, reader.next, reader.closed)
	}
	// Cancelled between two stages: the second stage's output is not read.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	resolved := mustResolvePipes(t, "pipes (\n  lower\n  upper\n)\n"+pipeRootQuery+"| lower | upper", TugQLResolveContext{})
	input, upper := threeInvoices(), &fakeRows{rows: []map[string]any{{"Id": 1}}}
	runner := &fakePipeRunner{override: map[string]pipeOverride{"upper": func(context.Context, TugQLPipeCall, TugQLRowIterator) (TugQLRowIterator, error) {
		cancel2()
		return upper, nil
	}}}
	if _, err := ExecuteTugQL(ctx2, resolved, TugQLExecuteOptions{Pipes: runner, Default: &fakeReaderExecutor{reader: input}}); !errors.Is(err, context.Canceled) || upper.next != 0 || upper.closed != 1 || input.closed != 1 {
		t.Fatalf("err = %v, upper read = %d closed = %d, input closed = %d", err, upper.next, upper.closed, input.closed)
	}
}

// A runner that reads its input after cancellation gets the context's error,
// and a record that is not a map is read through its JSON form.
func TestTugQLPipeInputRows(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, reader, err := runRootChain(t, ctx, func(ctx context.Context, _ TugQLPipeCall, input TugQLRowIterator) (TugQLRowIterator, error) {
		cancel()
		_, err := input.Next(ctx)
		return nil, err
	}, TugQLExecuteOptions{})
	if !errors.Is(err, context.Canceled) || reader.next != 0 || reader.closed != 1 {
		t.Fatalf("err = %v, read = %d, closed = %d", err, reader.next, reader.closed)
	}
	resolved := mustResolvePipes(t, pipeRootChain, TugQLResolveContext{})
	typed := fakeInvoiceRecordsOf(struct {
		Id      int
		Total   float64
		Country string
		Secret  string
	}{42, 1.5, "USA", "not selected"})
	result, err := ExecuteTugQL(context.Background(), resolved, TugQLExecuteOptions{Pipes: &fakePipeRunner{override: map[string]pipeOverride{"lower": func(ctx context.Context, _ TugQLPipeCall, input TugQLRowIterator) (TugQLRowIterator, error) {
		row, err := input.Next(ctx)
		if err != nil {
			return nil, err
		}
		if len(row) != 3 || row["Total"] != jsonv1.Number("1.5") {
			return nil, errors.New("unexpected input row")
		}
		return &fakeRows{rows: []map[string]any{{"Id": row["Id"], "Country": row["Country"]}}}, nil
	}}}, Default: &fakeReaderExecutor{reader: typed}})
	if got := pipeRowsText(readPipeRows(t, result, err)); got != "Country=USA Id=42 Total=<nil>" {
		t.Fatalf("rows = %s", got)
	}
}

func TestTugQLPipeExecutionInputQueryErrors(t *testing.T) {
	boom := errors.New("boom")
	resolved := mustResolvePipes(t, pipeRootChain, TugQLResolveContext{})
	failing := record.NewRecordWithData(record.NewKeyWithID("Invoice", 1), map[string]any{}).SetError(boom)
	for _, tc := range []struct {
		name     string
		executor dal.QueryExecutor
		want     string
	}{
		{name: "no default executor", want: `pipe source "result": input query: tugql: the query reads the default database and no default executor was supplied`},
		{name: "query fails", executor: &fakeReaderExecutor{err: boom}, want: "input query: boom"},
		{name: "reader fails", executor: &fakeReaderExecutor{reader: &fakeRecords{nextErr: boom}}, want: "pipe lower: input query: boom"},
		{name: "record has an error", executor: &fakeReaderExecutor{reader: &fakeRecords{records: []record.Record{failing}}}, want: "input query: boom"},
		{name: "record is not an object", executor: &fakeReaderExecutor{reader: fakeInvoiceRecordsOf("text")}, want: "input query: record data is not an object"},
		{name: "record is not serializable", executor: &fakeReaderExecutor{reader: fakeInvoiceRecordsOf(make(chan int))}, want: "input query: record is not JSON serializable"},
		{name: "reader close fails", executor: &fakeReaderExecutor{reader: &fakeRecords{closeErr: boom}}, want: `pipe source "result": boom`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := TugQLExecuteOptions{Pipes: &fakePipeRunner{}}
			if tc.executor != nil {
				options.Default = tc.executor
			}
			if _, err := ExecuteTugQL(context.Background(), resolved, options); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	// A database-qualified input needs the caller's resolver.
	const qualified = "databases (\n  sales\n)\npipes (\n  lower\n)\nfrom sales::Invoice as i\nselect i.InvoiceId as Id, i.Total, i.BillingCountry as Country\n| lower"
	federated := mustResolvePipes(t, qualified, TugQLResolveContext{})
	if _, err := ExecuteTugQL(context.Background(), federated, TugQLExecuteOptions{Pipes: &fakePipeRunner{}}); err == nil || !strings.Contains(err.Error(), `the query reads database "sales" and no database resolver was supplied`) {
		t.Fatalf("err = %v", err)
	}
	if _, err := ExecuteTugQL(context.Background(), federated, TugQLExecuteOptions{Pipes: &fakePipeRunner{}, Databases: func(context.Context, string) (dal.QueryExecutor, error) { return nil, boom }}); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}

func fakeInvoiceRecordsOf(data any) *fakeRecords {
	return &fakeRecords{records: []record.Record{record.NewRecordWithData(record.NewKeyWithID("Invoice", 1), data)}}
}

// The pipe source serves plain scans only. Resolution never asks it for more;
// a caller-built query that does is refused rather than answered approximately.
func TestTugQLPipeSourceAcceptsOnlyPlainScans(t *testing.T) {
	resolved := mustResolvePipes(t, pipeRootChain, TugQLResolveContext{})
	run := &tugqlPipeRun{
		options: TugQLExecuteOptions{Pipes: &fakePipeRunner{}, Default: &fakeReaderExecutor{reader: threeInvoices()}, MaxPipeRows: 10},
		sources: map[string]*tugqlPipeSourceRun{"result": {source: resolved.Pipes.Sources[0]}},
	}
	executor, err := run.resolve(context.Background(), TugQLPipeDatabase)
	if err != nil {
		t.Fatal(err)
	}
	query := func(yaml string) dal.StructuredQuery {
		t.Helper()
		q, err := Deserialize([]byte(yaml))
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	const from = "from: {database: tugql$pipes, name: result}\n"
	for name, tc := range map[string]struct{ yaml, want string }{
		"unknown source":   {"from: {database: tugql$pipes, name: other}\n", `unknown pipe source "other"`},
		"join":             {"from: {database: tugql$pipes, name: result, joins: [{type: inner, from: {database: tugql$pipes, name: result, as: r}, on: [{op: \"==\", left: {field: Id, source: result}, right: {field: Id, source: r}}]}]}\n", "only a single-source structured query"},
		"where":            {from + "where: {op: \"==\", left: {field: Id}, right: {value: 1}}\n", "accepts only a plain scan; nothing is pushed down past a pipe"},
		"group by":         {from + "groupBy: [{field: Country}]\ncolumns: [{field: Country}]\n", "accepts only a plain scan"},
		"order by":         {from + "orderBy: [{field: Id}]\n", "accepts only a plain scan"},
		"offset":           {from + "offset: 1\n", "accepts only a plain scan"},
		"computed column":  {from + "columns: [{value: 1, as: One}]\n", "plain scan of its declared columns"},
		"undeclared field": {from + "columns: [{field: Secret}]\n", "plain scan of its declared columns"},
		"renamed column":   {from + "columns: [{field: Id, as: Other}]\n", "plain scan of its declared columns"},
	} {
		if _, err := executor.ExecuteQueryToRecordsReader(context.Background(), query(tc.yaml)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	if _, err := executor.ExecuteQueryToRecordsReader(context.Background(), nil); err == nil {
		t.Fatal("a non-structured query was accepted")
	}
	if _, err := executor.ExecuteQueryToRecordsetReader(context.Background(), query(from)); err == nil || !strings.Contains(err.Error(), "does not serve recordsets") {
		t.Fatalf("err = %v", err)
	}
	reader, err := executor.ExecuteQueryToRecordsReader(context.Background(), query(from+"columns: [{field: Id}, {field: Country, as: Country}]\nlimit: 2\n"))
	if rows := readPipeRows(t, reader, err); !reflect.DeepEqual(rows, []map[string]any{{"Id": int64(1), "Country": "usa"}, {"Id": int64(2), "Country": "usa"}}) {
		t.Fatalf("rows = %#v", rows)
	}
	reader, err = executor.ExecuteQueryToRecordsReader(context.Background(), query(from+"limit: 9\n"))
	if rows := readPipeRows(t, reader, err); len(rows) != 3 || len(rows[0]) != 3 {
		t.Fatalf("rows = %#v", rows)
	}
	if calls := run.options.Pipes.(*fakePipeRunner).calls; len(calls) != 1 {
		t.Fatalf("the chain ran %d times", len(calls))
	}
	// The default database of a piped query is served by the default executor.
	if got, err := run.resolve(context.Background(), TugQLDefaultDatabase); err != nil || got != run.options.Default {
		t.Fatalf("executor = %v, err = %v", got, err)
	}
	run.options.Default = nil
	if _, err := run.resolve(context.Background(), TugQLDefaultDatabase); err == nil || !strings.Contains(err.Error(), "no default executor was supplied") {
		t.Fatalf("err = %v", err)
	}
	// The pipe database exists only for a document that has pipe sources.
	empty := &tugqlPipeRun{sources: map[string]*tugqlPipeSourceRun{}}
	if _, err := empty.resolve(context.Background(), TugQLPipeDatabase); err == nil || !strings.Contains(err.Error(), "no database resolver") {
		t.Fatalf("err = %v", err)
	}
}

// A failed chain stays failed for the rest of the call: it is not re-run.
func TestTugQLPipeChainRunsOnceEvenWhenItFails(t *testing.T) {
	resolved := mustResolvePipes(t, pipeRootChain, TugQLResolveContext{})
	runner := &fakePipeRunner{override: map[string]pipeOverride{"lower": func(context.Context, TugQLPipeCall, TugQLRowIterator) (TugQLRowIterator, error) {
		return nil, errors.New("boom")
	}}}
	run := &tugqlPipeRun{options: TugQLExecuteOptions{Pipes: runner, Default: &fakeReaderExecutor{reader: threeInvoices()}, MaxPipeRows: 10}, sources: map[string]*tugqlPipeSourceRun{"result": {source: resolved.Pipes.Sources[0]}}}
	for i := 0; i < 2; i++ {
		if rows, err := run.rows(context.Background(), run.sources["result"]); err == nil || rows != nil {
			t.Fatalf("rows = %v, err = %v", rows, err)
		}
	}
	if len(runner.calls) != 1 {
		t.Fatalf("calls = %d", len(runner.calls))
	}
}

func TestTugQLPipeValueCoercion(t *testing.T) {
	for _, tc := range []struct {
		typeName string
		value    any
		want     any
		ok       bool
	}{
		{"string", nil, nil, true}, {"integer", nil, nil, true},
		{"string", "a", "a", true}, {"string", 1, nil, false},
		{"boolean", true, true, true}, {"boolean", "true", nil, false},
		{"date", "2026-12-03", "2026-12-03", true}, {"date", "2026-13-03", nil, false}, {"date", 20261203, nil, false},
		{"integer", 3, int64(3), true}, {"integer", int64(-4), int64(-4), true}, {"integer", uint8(5), int64(5), true}, {"integer", 6.0, int64(6), true},
		{"integer", jsonv1.Number("7"), int64(7), true}, {"integer", jsonv1.Number("x"), nil, false}, {"integer", 1.5, nil, false},
		{"integer", float64(1 << 60), nil, false}, {"integer", "1", nil, false}, {"integer", true, nil, false},
		{"number", 1.5, 1.5, true}, {"number", float32(2), float64(2), true}, {"number", 3, float64(3), true}, {"number", jsonv1.Number("2.25"), 2.25, true},
		{"number", math.NaN(), nil, false}, {"number", math.Inf(1), nil, false}, {"number", "1", nil, false},
		{"object", map[string]any{}, nil, false},
	} {
		got, err := coerceTugQLPipeValue(tc.typeName, tc.value)
		if (err == nil) != tc.ok || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s %#v = %#v, %v", tc.typeName, tc.value, got, err)
		}
	}
}
