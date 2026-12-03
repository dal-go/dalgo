package tugql

import (
	"bytes"
	"context"
	jsonv1 "encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"sync"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/recordset"
	"github.com/dal-go/record"
)

// DefaultTugQLMaxPipeRows bounds the rows one pipe chain may produce when
// TugQLExecuteOptions.MaxPipeRows is zero.
const DefaultTugQLMaxPipeRows = 100000

// TugQLRowIterator is a forward-only stream of rows. A row is one record: a
// JSON-object-shaped map keyed by column name. Next returns io.EOF after the
// last row. Close releases the stream and may be called more than once. An
// iterator is read by one goroutine at a time.
type TugQLRowIterator interface {
	Next(ctx context.Context) (map[string]any, error)
	Close() error
}

// TugQLPipeRunner runs one stage of a pipe chain. The host implements it;
// DALgo knows nothing about how a pipe executes.
//
// RunPipe feeds input to the port call.Input of the pipe call.Reference with
// call.Parameters, and returns the rows of the port call.Output. Each input
// row holds exactly call.InputColumns, with values as the engine produced
// them. Each output row may hold only call.OutputColumns: a missing column is
// null, and an unknown column or a value of the wrong type fails the query.
// The runner owns input from the moment it is called: it closes input when it
// is done with it, and closing the returned iterator must stop the pipe.
// It must honour ctx, and must not run a pipe that is not pinned and granted.
type TugQLPipeRunner interface {
	RunPipe(ctx context.Context, call TugQLPipeCall, input TugQLRowIterator) (TugQLRowIterator, error)
}

// TugQLExecuteOptions supplies what ExecuteTugQL needs to run a resolved
// document. Databases resolves database-qualified sources and Default runs a
// query whose sources are all unqualified; either may be nil when the
// document does not need it. Pipes runs pipe stages. MaxPipeRows bounds the
// rows one pipe chain may produce (DefaultTugQLMaxPipeRows when zero).
//
// A document without pipes runs through Databases when it is set and through
// Default otherwise, exactly as a caller of dal.ExecuteFederatedQuery or of
// the executor would run it.
type TugQLExecuteOptions struct {
	Databases   dal.DatabaseResolver
	Default     dal.QueryExecutor
	Pipes       TugQLPipeRunner
	MaxPipeRows int
}

// ExecuteTugQL runs a resolved document. It is not a query executor of its
// own: every query, including the input query of each pipe chain, runs through
// the existing executors (dal.ExecuteFederatedQuery, or options.Default for a
// query with no database-qualified source). What it adds is a row source: the
// output of a pipe chain is served to dal.ExecuteFederatedQuery as a
// collection of the TugQLPipeDatabase database, the way a table of another
// database is, so everything composed on it is evaluated by the
// engine-independent executor and nothing is pushed down past a pipe.
//
// A chain runs at most once per call, the first time its output is read; its
// output is held in memory, bounded by MaxPipeRows, and exceeding the bound
// fails the query. A document that uses pipes fails before any engine is
// contacted when options.Pipes is nil.
func ExecuteTugQL(ctx context.Context, resolved TugQLResolved, options TugQLExecuteOptions) (dal.RecordsReader, error) {
	if resolved.Query == nil {
		return nil, errors.New("tugql: resolved document has no query")
	}
	run := &tugqlPipeRun{options: options, sources: map[string]*tugqlPipeSourceRun{}}
	federated := options.Databases != nil
	if resolved.Pipes != nil {
		if options.Pipes == nil {
			return nil, errors.New("tugql: this document uses pipes, and pipe extensions are not available in this host: no pipe runner was supplied")
		}
		for i := range resolved.Pipes.Sources {
			run.sources[resolved.Pipes.Sources[i].Name] = &tugqlPipeSourceRun{source: resolved.Pipes.Sources[i]}
		}
		federated = resolved.Pipes.Federated
	}
	if run.options.MaxPipeRows <= 0 {
		run.options.MaxPipeRows = DefaultTugQLMaxPipeRows
	}
	return run.execute(ctx, resolved.Query, federated)
}

// tugqlPipeRun is the state of one ExecuteTugQL call.
type tugqlPipeRun struct {
	options TugQLExecuteOptions
	sources map[string]*tugqlPipeSourceRun
}

// tugqlPipeSourceRun holds one chain's output once it has run.
type tugqlPipeSourceRun struct {
	source TugQLPipeSource
	once   sync.Once
	rows   []map[string]any
	err    error
}

func (run *tugqlPipeRun) execute(ctx context.Context, query dal.StructuredQuery, federated bool) (dal.RecordsReader, error) {
	if federated {
		return dal.ExecuteFederatedQuery(ctx, query, run.resolve)
	}
	if run.options.Default == nil {
		return nil, errors.New("tugql: the query reads the default database and no default executor was supplied")
	}
	return run.options.Default.ExecuteQueryToRecordsReader(ctx, query)
}

// resolve is the dal.DatabaseResolver of the run: the pipe database is served
// here and every other database by the caller's resolver.
func (run *tugqlPipeRun) resolve(ctx context.Context, database string) (dal.QueryExecutor, error) {
	if database == TugQLPipeDatabase && len(run.sources) != 0 {
		return tugqlPipeExecutor{run: run}, nil
	}
	if database == TugQLDefaultDatabase && len(run.sources) != 0 {
		if run.options.Default == nil {
			return nil, errors.New("tugql: the query reads the default database and no default executor was supplied")
		}
		return run.options.Default, nil
	}
	if run.options.Databases == nil {
		return nil, fmt.Errorf("tugql: the query reads database %q and no database resolver was supplied", database)
	}
	return run.options.Databases(ctx, database)
}

// tugqlPipeExecutor serves the outputs of pipe chains as collections. It
// accepts only a plain scan, optionally projected and limited: resolution
// never asks it for more, and anything else fails closed rather than being
// answered approximately.
type tugqlPipeExecutor struct{ run *tugqlPipeRun }

func (e tugqlPipeExecutor) ExecuteQueryToRecordsReader(ctx context.Context, query dal.Query) (dal.RecordsReader, error) {
	q, ok := query.(dal.StructuredQuery)
	if !ok || q.From() == nil || len(q.From().Joins()) != 0 {
		return nil, errors.New("tugql: a pipe source accepts only a single-source structured query")
	}
	name := q.From().Base().Name()
	source := e.run.sources[name]
	if source == nil {
		return nil, fmt.Errorf("tugql: unknown pipe source %q", name)
	}
	if q.Where() != nil || len(q.GroupBy()) != 0 || q.Having() != nil || len(q.OrderBy()) != 0 || q.Offset() != 0 {
		return nil, fmt.Errorf("tugql: pipe source %q accepts only a plain scan; nothing is pushed down past a pipe", name)
	}
	declared := map[string]bool{}
	names := make([]string, 0, len(source.source.Columns))
	for _, column := range source.source.Columns {
		declared[column.Name] = true
		names = append(names, column.Name)
	}
	var selected []string
	for _, column := range q.Columns() {
		field, isField := column.Expression.(dal.FieldRef)
		if !isField || !declared[field.Name()] || column.Alias != "" && column.Alias != field.Name() {
			return nil, fmt.Errorf("tugql: pipe source %q accepts only a plain scan of its declared columns", name)
		}
		selected = append(selected, field.Name())
	}
	rows, err := e.run.rows(ctx, source)
	if err != nil {
		return nil, err
	}
	if limit := q.Limit(); limit > 0 && limit < len(rows) {
		rows = rows[:limit]
	}
	records := make([]record.Record, 0, len(rows))
	for i, row := range rows {
		// Each reader gets its own copy, so one cannot change what another reads.
		keys := selected
		if keys == nil {
			keys = names
		}
		data := make(map[string]any, len(keys))
		for _, key := range keys {
			data[key] = row[key]
		}
		records = append(records, record.NewRecordWithData(record.NewKeyWithID("tugql_pipe", i+1), data))
	}
	return dal.NewRecordsReader(records), nil
}

func (tugqlPipeExecutor) ExecuteQueryToRecordsetReader(context.Context, dal.Query, ...recordset.Option) (dal.RecordsetReader, error) {
	return nil, errors.New("tugql: a pipe source does not serve recordsets")
}

// rows runs the chain of source on first use and returns its output.
func (run *tugqlPipeRun) rows(ctx context.Context, source *tugqlPipeSourceRun) ([]map[string]any, error) {
	source.once.Do(func() {
		source.rows, source.err = run.runChain(ctx, source.source)
		if source.err != nil {
			source.rows, source.err = nil, fmt.Errorf("tugql: pipe source %q: %w", source.source.Name, source.err)
		}
	})
	return source.rows, source.err
}

// runChain executes the input query, sends its rows through every stage and
// collects the last stage's output. Every iterator it opened is closed before
// it returns, in reverse order, whether or not the chain succeeded.
func (run *tugqlPipeRun) runChain(ctx context.Context, source TugQLPipeSource) (rows []map[string]any, err error) {
	reader, err := run.execute(ctx, source.Query, source.Federated)
	if err != nil {
		return nil, fmt.Errorf("input query: %w", err)
	}
	columns := make([]string, 0, len(source.Input))
	for _, column := range source.Input {
		columns = append(columns, column.Name)
	}
	var stream TugQLRowIterator = &tugqlReaderRows{reader: reader, columns: columns}
	open := []TugQLRowIterator{stream}
	defer func() {
		for i := len(open) - 1; i >= 0; i-- {
			if closeErr := open[i].Close(); closeErr != nil && err == nil {
				rows, err = nil, closeErr
			}
		}
	}()
	for _, call := range source.Calls {
		output, runErr := run.options.Pipes.RunPipe(ctx, call, stream)
		if runErr == nil && output == nil {
			runErr = errors.New("the pipe runner returned no output stream")
		}
		if runErr != nil {
			return nil, fmt.Errorf("pipe %s: %w", call.Alias, runErr)
		}
		stream = &tugqlPipeRows{call: call, output: output}
		open = append(open, stream)
	}
	rows = []map[string]any{}
	for {
		row, nextErr := stream.Next(ctx)
		if nextErr == io.EOF {
			return rows, nil
		}
		if nextErr != nil {
			return nil, nextErr
		}
		if len(rows) >= run.options.MaxPipeRows {
			return nil, fmt.Errorf("the chain produced more than %d rows; a pipe chain's output is held in memory and is never truncated silently", run.options.MaxPipeRows)
		}
		rows = append(rows, row)
	}
}

// tugqlReaderRows adapts the input query's reader to the rows a pipe is fed:
// exactly the query's projected columns, so no field the query did not select
// (and was authorized for) can reach a pipe.
type tugqlReaderRows struct {
	reader  dal.RecordsReader
	columns []string
	close   sync.Once
	err     error
}

func (r *tugqlReaderRows) Next(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rec, err := r.reader.Next()
	if errors.Is(err, dal.ErrNoMoreRecords) {
		return nil, io.EOF
	}
	if err != nil {
		return nil, fmt.Errorf("input query: %w", err)
	}
	if err := rec.Error(); err != nil {
		return nil, fmt.Errorf("input query: %w", err)
	}
	data, err := tugqlRowData(rec.Data())
	if err != nil {
		return nil, fmt.Errorf("input query: %w", err)
	}
	row := make(map[string]any, len(r.columns))
	for _, column := range r.columns {
		row[column] = data[column]
	}
	return row, nil
}

func (r *tugqlReaderRows) Close() error {
	r.close.Do(func() { r.err = r.reader.Close() })
	return r.err
}

// tugqlRowData returns a record's data as a map. A record that is not already
// a map is read through its JSON form, with numbers kept as json.Number so no
// value is rounded on the way to a pipe.
func tugqlRowData(data any) (map[string]any, error) {
	if row, ok := data.(map[string]any); ok {
		return row, nil
	}
	encoded, err := jsonv1.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("record is not JSON serializable: %w", err)
	}
	decoder := jsonv1.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	var row map[string]any
	if err := decoder.Decode(&row); err != nil {
		return nil, fmt.Errorf("record data is not an object: %w", err)
	}
	return row, nil
}

// tugqlPipeRows checks the rows a stage produces against its declared output
// columns before the next stage or the query sees them.
type tugqlPipeRows struct {
	call   TugQLPipeCall
	output TugQLRowIterator
	close  sync.Once
	err    error
}

func (r *tugqlPipeRows) Next(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	produced, err := r.output.Next(ctx)
	if err == io.EOF {
		return nil, io.EOF
	}
	if err != nil {
		return nil, fmt.Errorf("pipe %s: %w", r.call.Alias, err)
	}
	row := make(map[string]any, len(r.call.OutputColumns))
	for _, column := range r.call.OutputColumns {
		value, err := coerceTugQLPipeValue(column.Type, produced[column.Name])
		if err != nil {
			return nil, fmt.Errorf("pipe %s: output %s: column %s: %w", r.call.Alias, r.call.Output, column.Name, err)
		}
		row[column.Name] = value
	}
	for key := range produced {
		if _, declared := row[key]; !declared {
			return nil, fmt.Errorf("pipe %s: output %s: undeclared column %q", r.call.Alias, r.call.Output, key)
		}
	}
	return row, nil
}

func (r *tugqlPipeRows) Close() error {
	r.close.Do(func() { r.err = r.output.Close() })
	return r.err
}

// coerceTugQLPipeValue checks one produced value against its declared column
// type. Null is valid for every type. An integer becomes int64 and a number
// float64, so the executor compares pipe output like any other source.
func coerceTugQLPipeValue(typeName string, value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	switch typeName {
	case "string":
		if text, ok := value.(string); ok {
			return text, nil
		}
	case "boolean":
		if flag, ok := value.(bool); ok {
			return flag, nil
		}
	case "date":
		if text, ok := value.(string); ok {
			if _, err := time.Parse("2006-01-02", text); err == nil {
				return text, nil
			}
		}
	case "integer":
		if number, ok := tugqlPipeNumber(value); ok && number == math.Trunc(number) && math.Abs(number) <= (1<<53)-1 {
			return int64(number), nil
		}
	case "number":
		if number, ok := tugqlPipeNumber(value); ok && !math.IsNaN(number) && !math.IsInf(number, 0) {
			return number, nil
		}
	}
	return nil, fmt.Errorf("value %v (%T) is not a %s", value, value, typeName)
}

// tugqlPipeNumber reads a Go number or a json.Number.
func tugqlPipeNumber(value any) (float64, bool) {
	if number, ok := value.(jsonv1.Number); ok {
		parsed, err := number.Float64()
		return parsed, err == nil
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(reflected.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(reflected.Uint()), true
	case reflect.Float32, reflect.Float64:
		return reflected.Float(), true
	}
	return 0, false
}
