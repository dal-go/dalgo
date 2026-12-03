package tugql

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/adapters/dalgo2memory"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
)

// This file holds pure-Go fake pipes: what a host such as DataTug supplies
// through TugQLPipeCatalog and TugQLPipeRunner. No OpenFlange code is used.

func fakePipeColumns(pairs ...string) []TugQLPipeColumn {
	columns := make([]TugQLPipeColumn, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		columns = append(columns, TugQLPipeColumn{Name: pairs[i], Type: pairs[i+1]})
	}
	return columns
}

func fakePipeContract(reference string, output []TugQLPipeColumn, parameters ...TugQLPipeParameter) TugQLPipeContract {
	return TugQLPipeContract{
		Reference:  reference,
		Inputs:     []TugQLPipePort{{Name: "in", Required: true}},
		Outputs:    []TugQLPipePort{{Name: "out", Required: true, Columns: output}},
		Parameters: parameters,
	}
}

// fakePipeCatalog maps a declared alias to its contract and records the
// targets it was asked for.
type fakePipeCatalog struct {
	contracts map[string]TugQLPipeContract
	lookups   []string
}

func (c *fakePipeCatalog) LookupPipe(alias, target string) (TugQLPipeContract, bool) {
	c.lookups = append(c.lookups, alias+"="+target)
	contract, ok := c.contracts[alias]
	return contract, ok
}

var fakeInvoiceColumns = fakePipeColumns("Id", "integer", "Total", "integer", "Country", "string")

// newFakePipeCatalog declares the pipes the end-to-end tests use.
func newFakePipeCatalog() *fakePipeCatalog {
	return &fakePipeCatalog{contracts: map[string]TugQLPipeContract{
		// lower and upper change the case of the Country column.
		"lower": fakePipeContract("fake/lower@1.0.0", fakeInvoiceColumns),
		"upper": fakePipeContract("fake/upper@1.0.0", fakeInvoiceColumns),
		// stats aggregates the Total column into one row.
		"stats": fakePipeContract("fake/stats@1.0.0", fakePipeColumns("count", "integer", "mean", "number"),
			TugQLPipeParameter{Name: "digits", Type: "integer"}),
		// mask hides the local part of the Email column.
		"mask": fakePipeContract("fake/mask-email@1.0.0", fakePipeColumns("Id", "integer", "Email", "string"),
			TugQLPipeParameter{Name: "character", Type: "string"}, TugQLPipeParameter{Name: "keep", Type: "integer"}),
	}}
}

// fakeRows is a row stream over a slice. It records that it was closed.
type fakeRows struct {
	rows     []map[string]any
	next     int
	closed   int
	nextErr  error
	closeErr error
}

func (r *fakeRows) Next(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.next >= len(r.rows) {
		if r.nextErr != nil {
			return nil, r.nextErr
		}
		return nil, io.EOF
	}
	r.next++
	return r.rows[r.next-1], nil
}

func (r *fakeRows) Close() error {
	r.closed++
	return r.closeErr
}

// fakeMapRows applies a function to each input row as it is read: a streaming
// pipe. Closing it closes the input it owns.
type fakeMapRows struct {
	input TugQLRowIterator
	apply func(map[string]any) map[string]any
}

func (r *fakeMapRows) Next(ctx context.Context) (map[string]any, error) {
	row, err := r.input.Next(ctx)
	if err != nil {
		return nil, err
	}
	return r.apply(row), nil
}

func (r *fakeMapRows) Close() error { return r.input.Close() }

// fakePipeRunner runs the fake pipes in process.
type fakePipeRunner struct {
	calls []TugQLPipeCall
	// override replaces a pipe's behaviour by alias.
	override map[string]func(ctx context.Context, call TugQLPipeCall, input TugQLRowIterator) (TugQLRowIterator, error)
}

func (r *fakePipeRunner) RunPipe(ctx context.Context, call TugQLPipeCall, input TugQLRowIterator) (TugQLRowIterator, error) {
	r.calls = append(r.calls, call)
	if run := r.override[call.Alias]; run != nil {
		return run(ctx, call, input)
	}
	switch call.Reference {
	case "fake/lower@1.0.0", "fake/upper@1.0.0":
		change := strings.ToLower
		if call.Reference == "fake/upper@1.0.0" {
			change = strings.ToUpper
		}
		return &fakeMapRows{input: input, apply: func(row map[string]any) map[string]any {
			out := map[string]any{"Id": row["Id"], "Total": row["Total"]}
			if country, ok := row["Country"].(string); ok {
				out["Country"] = change(country)
			}
			return out
		}}, nil
	case "fake/mask-email@1.0.0":
		character, keep := "*", int64(1)
		if value, ok := call.Parameters["character"].(string); ok {
			character = value
		}
		if value, ok := call.Parameters["keep"].(int64); ok {
			keep = value
		}
		return &fakeMapRows{input: input, apply: func(row map[string]any) map[string]any {
			email, _ := row["Email"].(string)
			at := strings.IndexByte(email, '@')
			if at > int(keep) {
				email = email[:keep] + strings.Repeat(character, at-int(keep)) + email[at:]
			}
			return map[string]any{"Id": row["Id"], "Email": email}
		}}, nil
	case "fake/stats@1.0.0":
		// An aggregating pipe reads its whole input before it answers.
		defer func() { _ = input.Close() }()
		count, sum := 0, 0.0
		for {
			row, err := input.Next(ctx)
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			total, _ := tugqlPipeNumber(row["Total"])
			count++
			sum += total
		}
		mean := 0.0
		if count != 0 {
			mean = sum / float64(count)
		}
		if digits, ok := call.Parameters["digits"].(int64); ok {
			scale := math.Pow(10, float64(digits))
			mean = math.Round(mean*scale) / scale
		}
		return &fakeRows{rows: []map[string]any{{"count": count, "mean": mean}}}, nil
	}
	return nil, fmt.Errorf("fake runner has no pipe %s", call.Reference)
}

// fakePipeSchemas authorizes the tables as the sales database when source
// declares databases, and as the default database otherwise.
func fakePipeSchemas(source string) []TugQLAuthorizedSchema {
	tables := []TugQLTable{
		{Name: "Invoice", Fields: []TugQLField{
			{Name: "InvoiceId", Type: "integer", Authorized: true},
			{Name: "BillingCountry", Type: "string", Authorized: true},
			{Name: "Total", Type: "integer", Authorized: true},
			{Name: "Secret", Type: "string"},
		}},
		{Name: "Customer", Fields: []TugQLField{
			{Name: "CustomerId", Type: "integer", Authorized: true},
			{Name: "Email", Type: "string", Authorized: true},
			{Name: "Country", Type: "string", Authorized: true},
		}},
	}
	if strings.Contains(source, "databases (") {
		return []TugQLAuthorizedSchema{{Database: "sales", Version: "sales-v1", Tables: tables}}
	}
	return []TugQLAuthorizedSchema{{Version: "default-v1", Tables: tables}}
}

// countingExecutor counts the queries one database receives.
type countingExecutor struct {
	dal.QueryExecutor
	queries int
}

func (e *countingExecutor) ExecuteQueryToRecordsReader(ctx context.Context, query dal.Query) (dal.RecordsReader, error) {
	e.queries++
	return e.QueryExecutor.ExecuteQueryToRecordsReader(ctx, query)
}

type fakeInvoice struct {
	InvoiceId      int    `json:"InvoiceId"`
	BillingCountry string `json:"BillingCountry"`
	Total          int    `json:"Total"`
	Secret         string `json:"Secret"`
}

type fakeCustomer struct {
	CustomerId int    `json:"CustomerId"`
	Email      string `json:"Email"`
	Country    string `json:"Country"`
}

// newFakeSalesDatabase is an in-memory database with invoices and customers.
func newFakeSalesDatabase(t *testing.T) *countingExecutor {
	t.Helper()
	db := dalgo2memory.New(dalgo2memory.FirestoreProfile(), dalgo2memory.WithSchema(false,
		dalgo2memory.WithCollection[fakeInvoice]("Invoice", nil),
		dalgo2memory.WithCollection[fakeCustomer]("Customer", nil),
	))
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		for i, row := range []fakeInvoice{{1, "USA", 600, "s1"}, {2, "USA", 501, "s2"}, {3, "Canada", 5, "s3"}} {
			if err := tx.Set(ctx, record.NewRecordWithData(record.NewKeyWithID("Invoice", i+1), &row)); err != nil {
				return err
			}
		}
		for i, row := range []fakeCustomer{{1, "alice@example.com", "usa"}, {2, "bob@example.org", "canada"}} {
			if err := tx.Set(ctx, record.NewRecordWithData(record.NewKeyWithID("Customer", i+1), &row)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return &countingExecutor{QueryExecutor: db}
}

// fakeDatabases resolves only the sales database.
func fakeDatabases(sales dal.QueryExecutor) dal.DatabaseResolver {
	return func(_ context.Context, database string) (dal.QueryExecutor, error) {
		if database != "sales" {
			return nil, errors.New("unknown database " + database)
		}
		return sales, nil
	}
}

// resolvePipes parses and resolves source with the fake catalog.
func resolvePipes(t *testing.T, source string, context TugQLResolveContext) (TugQLResolved, []TugQLDiagnostic) {
	t.Helper()
	doc, diagnostics := ParseTugQL(source)
	if len(diagnostics) != 0 {
		t.Fatalf("parse: %#v", diagnostics)
	}
	if context.AuthorizedSchemas == nil {
		context.AuthorizedSchemas = fakePipeSchemas(source)
	}
	return ResolveTugQL(doc, context)
}

func mustResolvePipes(t *testing.T, source string, context TugQLResolveContext) TugQLResolved {
	t.Helper()
	if context.Pipes == nil {
		context.Pipes = newFakePipeCatalog()
	}
	resolved, diagnostics := resolvePipes(t, source, context)
	if len(diagnostics) != 0 {
		t.Fatalf("resolve: %#v", diagnostics)
	}
	return resolved
}

// readPipeRows reads every row of reader as a map.
func readPipeRows(t *testing.T, reader dal.RecordsReader, err error) []map[string]any {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	records, err := dal.ReadAllToRecords(context.Background(), reader)
	if err != nil {
		t.Fatal(err)
	}
	rows := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		row, rowErr := tugqlRowData(rec.Data())
		if rowErr != nil {
			t.Fatal(rowErr)
		}
		rows = append(rows, row)
	}
	return rows
}
