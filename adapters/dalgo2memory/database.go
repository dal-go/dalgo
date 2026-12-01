package dalgo2memory

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/recordset"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
)

// Profile names the real backend this in-memory database stands in for, and
// selects that backend's transaction-semantics bundle wholesale. It is a
// distinct type rather than an Option so the compiler enforces that every
// call to New names its backend: dalgo is platform-independent — it has
// adapters for Firestore, Datastore, MySQL, Postgres, SQLite and more — so no
// single vendor's transaction semantics is a neutral default for the test
// double, and a database configured into a combination no real backend has
// emulates nothing. Construct one with FirestoreProfile or
// SingleWriterProfile; a SQL profile family (per-transaction isolation
// levels, read-your-writes) will join them once the interleaved mode's query
// support exists — profile names are never published before their semantics.
//
// Options passed to New apply AFTER the profile, in order, last-wins — so the
// intent-named options remain available as narrow, explicit modifiers on top
// of a named backend's bundle.
type Profile func(*database)

// FirestoreProfile emulates Google Cloud Firestore's transaction semantics:
// serializable isolation with snapshot reads (a fractured view aborts at the
// read), genuine contention between concurrent read-write transactions,
// atomic buffered commits, strict read-before-write ordering (a rejected read
// also poisons the commit), transactional queries with phantom protection,
// nested transactions rejected, and bounded auto-retry of conflicts with
// final-attempt lock escalation — matching the Firestore Go client's own
// silent retry of aborted transactions.
//
// It also stores times as Firestore does, to the microsecond
// (firestoreTimePrecision): a time kept elsewhere at full precision (in a
// JSON payload, in memory) and compared with its stored copy fails here as it
// fails in production.
func FirestoreProfile() Profile {
	return func(db *database) {
		db.noReadsAfterWritesInTransaction = true
		db.optimisticConcurrency = true
		db.timePrecision = firestoreTimePrecision
	}
}

// firestoreTimePrecision is the precision Firestore keeps a timestamp to.
const firestoreTimePrecision = time.Microsecond

// SingleWriterProfile emulates a backend that serializes writers behind a
// database-level write lock, the way SQLite behaves: RunReadwriteTransaction
// holds a whole-database lock for the callback's entire duration, so
// read-write transactions can never contend and never abort. Atomicity and
// strict read-before-write ordering are retained; transaction options such as
// dal.TxWithAttempts are silently ignored, since a conflict cannot occur.
// Choose it for backends that genuinely serialize writers, or for tests that
// deliberately choreograph step-by-step transaction ordering — never to
// silence contention failures in code that also runs against Firestore.
func SingleWriterProfile() Profile {
	return func(db *database) {
		db.noReadsAfterWritesInTransaction = true
		db.optimisticConcurrency = false
	}
}

// New creates an in-memory DALgo database emulating the named backend.
//
// The profile is required and nil panics: an in-memory test double is always
// standing in for something, and which something changes what the tests
// prove — see Profile's doc comment for why there is deliberately no default.
//
// The backend is wrapped by dal.NewDB, so writes through the returned DB run
// the framework write pipeline — record validation and before-save hooks —
// before reaching the in-memory store.
func New(profile Profile, options ...Option) dal.DB {
	if profile == nil {
		panic("dalgo2memory.New: profile must not be nil — name the backend this database emulates (e.g. FirestoreProfile())")
	}
	return dal.NewDB(newDatabase(append([]Option{Option(profile)}, options...)...))
}

// NewDB creates an in-memory DALgo database emulating Firestore.
//
// Deprecated: use New with an explicit Profile instead. NewDB keeps the
// FirestoreProfile default for compatibility with existing callers, but a
// platform-independent library should not imply any vendor's transaction
// semantics without the call site naming it; NewDB will be removed once
// known consumers have migrated.
func NewDB(options ...Option) dal.DB {
	return New(FirestoreProfile(), options...)
}

// newDatabase builds the raw backend. Tests that need the concrete type (to
// inspect engines or the schema) use it directly; everything else goes through
// NewDB.
func newDatabase(options ...Option) *database {
	db := &database{
		collections: make(map[string]storageEngine),
		// noReadsAfterWritesInTransaction defaults to true: a plain NewDB()
		// rejects a read after a write in a read-write transaction, matching
		// Firestore's real ordering rule. See
		// WithInterleavedReadsAndWritesInTransaction for the opt-out.
		noReadsAfterWritesInTransaction: true,
		// optimisticConcurrency defaults to true: a plain NewDB() runs
		// read-write transactions on the optimistic machinery — genuine
		// contention, snapshot reads, and bounded auto-retry of conflicts —
		// completing the Firestore-faithful default profile. Real Firestore
		// transactions really do contend, so a concurrency test passing
		// against a serialized double proves nothing about production; that
		// gap is why this defaults on. See WithSingleWriterTransactions for
		// the intent-named opt-out that restores the whole-database-lock
		// single-writer mode.
		optimisticConcurrency: true,
		schemaRefBreaking:     true,
		versions:              make(map[string]uint64),
		collectionSeq:         make(map[string]uint64),
	}
	for _, option := range options {
		if option != nil {
			option(db)
		}
	}
	return db
}

type database struct {
	dal.ConcurrencyAvailable

	mu sync.RWMutex
	// collections maps a collection name to its storage engine. Stored records
	// live solely inside these engine instances; the engine is created lazily
	// on first access (see database.engine).
	collections map[string]storageEngine
	// timePrecision is the precision stored times are truncated to, set by a
	// profile that names a backend (FirestoreProfile: microseconds). Zero, the
	// default, keeps every time exactly as given: dalgo is backend-neutral.
	timePrecision time.Duration
	// enginesMu serializes lazy engine initialization. Read-only transactions
	// hold mu.RLock and therefore cannot safely initialize collections through
	// mu without attempting an RWMutex lock upgrade.
	enginesMu sync.Mutex
	schema    *memorySchema
	// noReadsAfterWritesInTransaction emulates Firestore's transaction ordering
	// rule: a read-write transaction fails a read that follows a write. NewDB
	// initializes it to true (see newDatabase); pass
	// WithInterleavedReadsAndWritesInTransaction to turn it off for a backend
	// that legitimately interleaves reads and writes, or
	// WithNoReadsAfterWritesInTransaction to re-assert it explicitly
	// (deprecated — redundant against the default on its own).
	noReadsAfterWritesInTransaction bool
	// schemaRefBreaking is the schema-wide columnar fidelity default (faithful
	// unless WithoutSchemaRefBreaking was used). NewDB initializes it to true.
	schemaRefBreaking bool

	// optimisticConcurrency selects the optimistic-concurrency read-write
	// transaction mode — genuine contention, snapshot reads, auto-retry.
	// Default TRUE (see newDatabase): a plain NewDB() is the Firestore
	// profile. WithSingleWriterTransactions sets it false, restoring the
	// whole-database lock RunReadwriteTransaction otherwise holds for a
	// transaction's entire duration.
	optimisticConcurrency bool
	// versions is the commit-version table optimistic-mode transactions
	// validate their reads against at commit (see optimisticState.commit): it
	// maps a conflictKey to the value commitSeq held when the key was last
	// touched by a committed write. A key absent from the map has an implicit
	// version of 0 — older than every possible snapshot — which doubles as
	// "does not exist yet", so a transaction that observed a key as absent
	// still conflicts correctly if another transaction inserts it first. It is
	// guarded by mu exactly like the storage engines are — see
	// optimisticState's doc comment for why one short-lived critical section
	// covers both.
	versions map[string]uint64
	// commitSeq is the database's global commit sequence: it advances once per
	// committed write batch — an optimistic transaction's successful commit, or
	// a single top-level write — and the keys that batch touched are stamped
	// with the new value in versions. Together they let a transaction ask the
	// one question snapshot reads need: "was this key committed after the
	// moment my snapshot was pinned?" (see optimisticState.observeAtSnapshot).
	// Guarded by mu; only meaningful when optimisticConcurrency is set, since
	// the default whole-database-lock mode leaves versions empty.
	commitSeq uint64
	// collectionSeq maps a leaf collection name to the value commitSeq held
	// when ANY record in that collection was last touched by a committed
	// write. It is versions' coarse, collection-grained sibling, and exists
	// for queries: a query's result depends on every record in the collection
	// — including ones that do not exist yet, which per-key versions cannot
	// name — so a transaction that queried a collection registers this value
	// instead (see optimisticState.observeCollectionAtSnapshot). Any later
	// committed write to the collection then conflicts the querying
	// transaction. That is deliberately coarser than Firestore's own
	// index-range locking (an unrelated write to the same collection
	// conflicts too), but it can only err toward a spurious, retryable abort
	// — never toward silently missing a phantom insert. Guarded by mu;
	// populated only when optimisticConcurrency is set, like versions.
	collectionSeq map[string]uint64
}

// QueryCapabilities advertises source ordering only. Its comparator deliberately
// treats some DALgo-typed values as equal (for example false and "false"), so it
// cannot guarantee contiguous DALgo grouping-key runs. Aggregation therefore
// uses DALgo's hash fallback rather than the ordered-stream engine. That trades
// streaming memory for correct typed grouping until a comparator change is
// explicitly made for the adapter's general ORDER BY behavior.
func (db *database) QueryCapabilities() dal.QueryCapabilities {
	return dal.QueryCapabilities{OrderBy: true, StableRowOrder: true}
}

// ID returns the backend name "dalgo2memory".
func (db *database) ID() string {
	return "dalgo2memory"
}

// Adapter returns a dal.Adapter named "memory" at version "0.0.1".
func (db *database) Adapter() dal.Adapter {
	return dal.NewAdapter("memory", "0.0.1")
}

// Schema returns nil.
func (db *database) Schema() dal.Schema {
	return nil
}

// transactionInProgressKey is the context key dalgo2memory stamps onto the
// context it hands a transaction callback, so a nested attempt to start
// another transaction from inside that callback can be detected. It is an
// unexported struct type used only as a context key (never as a value), the
// same idiom the real Firestore Go client uses for the identical purpose (see
// ErrNestedTransaction's doc comment) — and, like that key, it has no
// exported accessor: RunReadonlyTransaction and RunReadwriteTransaction below
// are the only places that set or check it.
type transactionInProgressKey struct{}

// ErrNestedTransaction is returned by RunReadonlyTransaction and
// RunReadwriteTransaction when either is called with a context that is
// already running inside another transaction's callback, in any combination
// of read-only and read-write.
//
// This is Firestore parity, not an invented restriction. The real client
// (cloud.google.com/go/firestore, transaction.go) keeps one
// transactionInProgressKey and one RunTransaction method underneath both
// Client.RunTransaction (read-write) and the ReadOnly() option (read-only):
//
//	if ctx.Value(transactionInProgressKey{}) != nil {
//		return errNestedTransaction
//	}
//
// That check runs before RunTransaction even looks at whether either side is
// read-only, so all four nestings — read-write-in-read-write,
// read-only-in-read-write, read-write-in-read-only, read-only-in-read-only —
// are rejected identically. dalgo2memory mirrors that scope exactly, rather
// than only guarding the read-write-in-read-write case, so code that runs
// against this adapter cannot rely on a nesting shape that would fail against
// real Firestore.
//
// Independently of parity, dalgo2memory has its own reason to refuse
// read-write-in-read-write specifically: the default whole-database-lock
// RunReadwriteTransaction (runLockedReadwriteTransaction) holds db.mu for its
// callback's entire duration, so a nested RunReadwriteTransaction call would
// deadlock trying to re-acquire it (sync.RWMutex is not reentrant). The
// opt-in WithOptimisticConcurrency path (runOptimisticReadwriteTransaction)
// holds no such lock, so the same nested call would instead silently succeed
// as an independent, concurrently-committing transaction — legalizing
// exactly the pattern real Firestore rejects outright. This guard closes
// both wrong outcomes — a hang and a silent behavior change — before either
// can happen, for every mode combination.
//
// A rejected nested attempt does not poison the outer transaction: this
// error is returned directly by the nested RunReadonlyTransaction /
// RunReadwriteTransaction call, before any transaction state for the nested
// attempt is created, exactly like errNestedTransaction is returned by the
// real client's RunTransaction with no effect on the outer *Transaction's
// fields. A callback that treats the error as fatal and returns it aborts
// the outer transaction (its writes are discarded, same as any other
// callback error); a callback that swallows it and returns nil lets the
// outer transaction commit its own work normally.
//
// To intentionally start a genuinely independent transaction from inside a
// callback — rather than nesting one inside it — begin it with
// dal.GetNonTransactionalContext(ctx) in place of ctx: dal core's sanctioned
// escape for exactly this. It works here because it returns a context from
// before dalgo2memory (or whatever wraps it) ever set this key, so the guard
// sees no marker. It is only available when something upstream wrapped the
// context with dal.NewContextWithTransaction before handing it to this
// backend (e.g. an access.NewDB-style decorator) — dalgo2memory itself
// performs no such wrapping, so with nothing upstream doing it,
// GetNonTransactionalContext has nothing to return. Note that the escape
// only sidesteps THIS guard: started against the default whole-database-lock
// mode while the outer callback's db.mu is still held, an "independent"
// transaction on the same *database still deadlocks on that pre-existing,
// unrelated lock — the escape is only deadlock-free run against a
// WithOptimisticConcurrency database, or once the outer transaction has
// returned.
var ErrNestedTransaction = errors.New("dalgo2memory: nested transactions are not supported: Firestore rejects a transaction started inside another transaction's callback")

// RunReadonlyTransaction runs f under a read lock, passing a session on this database.
// A context already inside a transaction returns ErrNestedTransaction. Options are ignored.
func (db *database) RunReadonlyTransaction(ctx context.Context, f dal.ROTxWorker, _ ...dal.TransactionOption) error {
	if ctx.Value(transactionInProgressKey{}) != nil {
		return ErrNestedTransaction
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	return f(context.WithValue(ctx, transactionInProgressKey{}, true), session{db: db})
}

// RunReadwriteTransaction runs f as an optimistic transaction, or under the database write lock when optimistic concurrency is off.
// A context already inside a transaction returns ErrNestedTransaction.
// Attempt options are passed to the optimistic path and ignored by the locked path.
func (db *database) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	if ctx.Value(transactionInProgressKey{}) != nil {
		return ErrNestedTransaction
	}
	if db.optimisticConcurrency {
		// Attempts() is the only option this backend honors here: bounded
		// auto-retry of ErrTransactionConflict, matching real Firestore's
		// RunTransaction (see runOptimisticReadwriteTransaction's doc
		// comment). It is meaningless for the locked mode below, which never
		// produces that error in the first place.
		attempts := dal.NewTransactionOptions(options...).Attempts()
		return db.runOptimisticReadwriteTransaction(ctx, f, attempts)
	}
	return db.runLockedReadwriteTransaction(ctx, f)
}

// Exists holds a read lock and delegates to a session on this database.
func (db *database) Exists(ctx context.Context, key *record.Key) (bool, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return session{db: db}.Exists(ctx, key)
}

// Get holds a read lock and delegates to a session on this database.
func (db *database) Get(ctx context.Context, record record.Record) error {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return session{db: db}.Get(ctx, record)
}

// GetMulti holds a read lock and delegates to a session on this database.
func (db *database) GetMulti(ctx context.Context, records []record.Record) error {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return session{db: db}.GetMulti(ctx, records)
}

// ExecuteQueryToRecordsReader holds a read lock and delegates to a session on this database.
func (db *database) ExecuteQueryToRecordsReader(ctx context.Context, query dal.Query) (dal.RecordsReader, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return session{db: db}.ExecuteQueryToRecordsReader(ctx, query)
}

// ExecuteQueryToRecordsetReader holds a read lock and delegates to a session on this database.
func (db *database) ExecuteQueryToRecordsetReader(ctx context.Context, query dal.Query, options ...recordset.Option) (dal.RecordsetReader, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return session{db: db}.ExecuteQueryToRecordsetReader(ctx, query, options...)
}

// Set holds the write lock and delegates to a session on this database.
func (db *database) Set(ctx context.Context, record record.Record) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	return session{db: db}.Set(ctx, record)
}

// SetMulti holds the write lock and delegates to a session on this database.
func (db *database) SetMulti(ctx context.Context, records []record.Record) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	return session{db: db}.SetMulti(ctx, records)
}

// Insert holds the write lock and delegates to a session on this database.
func (db *database) Insert(ctx context.Context, record record.Record, opts ...dal.InsertOption) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	return session{db: db}.Insert(ctx, record, opts...)
}

// InsertMulti holds the write lock and delegates to a session on this database.
func (db *database) InsertMulti(ctx context.Context, records []record.Record, opts ...dal.InsertOption) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	return session{db: db}.InsertMulti(ctx, records, opts...)
}

// Delete holds the write lock and delegates to a session on this database.
func (db *database) Delete(ctx context.Context, key *record.Key) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	return session{db: db}.Delete(ctx, key)
}

// DeleteMulti holds the write lock and delegates to a session on this database.
func (db *database) DeleteMulti(ctx context.Context, keys []*record.Key) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	return session{db: db}.DeleteMulti(ctx, keys)
}

// Update holds the write lock and delegates to a session on this database.
func (db *database) Update(ctx context.Context, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	return session{db: db}.Update(ctx, key, updates, preconditions...)
}

// UpdateRecord holds the write lock and delegates to a session on this database.
func (db *database) UpdateRecord(ctx context.Context, record record.Record, updates []update.Update, preconditions ...dal.Precondition) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	return session{db: db}.UpdateRecord(ctx, record, updates, preconditions...)
}

// UpdateMulti holds the write lock and delegates to a session on this database.
func (db *database) UpdateMulti(ctx context.Context, keys []*record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	return session{db: db}.UpdateMulti(ctx, keys, updates, preconditions...)
}

var _ dal.Backend = (*database)(nil)

type session struct {
	db      *database
	txState *transactionState
}

type transactionState struct {
	noReadsAfterWrites bool
	hasWritten         bool
	// readAfterWriteRejected is set by allowRead the first time it rejects a
	// read for following a write in this transaction. It exists so the
	// ordering violation still poisons the transaction's eventual commit even
	// when the callback swallows the returned error and returns nil: the real
	// Firestore Go client (cloud.google.com/go/firestore, transaction.go's
	// readAfterWrite field) records the same fact and fails the commit
	// regardless of what the callback returns — it does not rely on the
	// callback propagating the read's own error. Both
	// runLockedReadwriteTransaction and runOptimisticReadwriteTransaction check
	// this flag after a nil callback return and refuse to commit if it is set.
	readAfterWriteRejected bool
	// optimistic is non-nil exactly when this transaction belongs to a
	// database created with WithOptimisticConcurrency. Every session
	// read/write method checks it first (via session.optimistic()) to route
	// through the buffered, commit-validated path in optimistic.go instead of
	// the immediate engine access below, which only ever runs for a top-level
	// (non-transactional) call or a default-mode transaction.
	optimistic *optimisticState
}

// ErrReadAfterWriteInTransaction matches the ordering error returned by
// Firestore transactions when a read follows a queued write.
var ErrReadAfterWriteInTransaction = errors.New("firestore: read after write in transaction")

func (s session) allowRead() error {
	if s.txState != nil && s.txState.noReadsAfterWrites && s.txState.hasWritten {
		// Record the violation on the transaction itself, not just in this call's
		// return value: see readAfterWriteRejected's doc comment for why a
		// swallowed error must still fail the eventual commit.
		s.txState.readAfterWriteRejected = true
		return ErrReadAfterWriteInTransaction
	}
	return nil
}

func (s session) markWrite() {
	if s.txState != nil {
		s.txState.hasWritten = true
	}
}

// optimistic returns this session's optimisticState, or nil for a top-level
// (non-transactional) call, a readonly transaction, or a read-write
// transaction on a database created without WithOptimisticConcurrency. It is
// the single branch point every read/write method below uses to choose
// between the buffered path (optimistic.go) and the immediate engine access
// that was this package's only behavior before that mode existed.
func (s session) optimistic() *optimisticState {
	if s.txState == nil {
		return nil
	}
	return s.txState.optimistic
}

// ID returns an empty transaction id.
func (s session) ID() string {
	return ""
}

// Options returns nil.
func (s session) Options() dal.TransactionOptions {
	return nil
}

// Exists reports whether key is stored.
// A read after a write returns ErrReadAfterWriteInTransaction when that rule is enabled.
// An optimistic session uses its optimistic state; otherwise the collection engine is checked.
func (s session) Exists(_ context.Context, key *record.Key) (bool, error) {
	if err := s.allowRead(); err != nil {
		return false, err
	}
	if opt := s.optimistic(); opt != nil {
		return opt.exists(key)
	}
	return s.db.engine(key.Collection()).exists(keyID(key)), nil
}

// Get loads the record from the optimistic state or the collection engine.
// Read failures, including not-found and read-after-write, are stored with SetError.
func (s session) Get(_ context.Context, rec record.Record) error {
	if err := s.allowRead(); err != nil {
		rec.SetError(err)
		return err
	}
	if opt := s.optimistic(); opt != nil {
		return opt.get(rec)
	}
	if err := s.db.guardCollection(rec.Key().Collection()); err != nil {
		rec.SetError(err)
		return err
	}
	rec.SetError(nil)
	if err := s.db.engine(rec.Key().Collection()).load(keyID(rec.Key()), rec); err != nil {
		rec.SetError(err)
		return err
	}
	return nil
}

// GetMulti loads each record with Get and stops on the first error other than not-found.
func (s session) GetMulti(ctx context.Context, records []record.Record) error {
	if err := s.allowRead(); err != nil {
		return err
	}
	for _, rec := range records {
		if err := s.Get(ctx, rec); err != nil && !record.IsNotFound(err) {
			return err
		}
	}
	return nil
}

// Set writes the record over any existing value and marks the session as having written.
// An optimistic session stages the write; otherwise the record is saved with overwrite.
func (s session) Set(_ context.Context, rec record.Record) error {
	if opt := s.optimistic(); opt != nil {
		if err := opt.stage(rec); err != nil {
			return err
		}
		s.markWrite()
		return nil
	}
	if err := s.save(rec, true); err != nil {
		return err
	}
	s.markWrite()
	return nil
}

// SetMulti calls Set for each record and returns the first error.
func (s session) SetMulti(ctx context.Context, records []record.Record) error {
	for _, record := range records {
		if err := s.Set(ctx, record); err != nil {
			return err
		}
	}
	return nil
}

// insertWithGeneratorMaxAttempts bounds the id-generation collision-retry loop
// when honoring an InsertOption generator. The deferred InsertOption family does
// not expose its own max-attempts through the InsertOptions interface, so the
// storage layer picks the bound; random-string collisions are astronomically
// rare, so a generous bound is effectively only hit by deterministic generators.
const insertWithGeneratorMaxAttempts = 100

// Insert stores a record that must not already exist, generating an id when the insert options ask for one.
// An optimistic session buffers the insert; otherwise the record is saved without overwrite.
// A successful insert marks the session as having written.
func (s session) Insert(ctx context.Context, rec record.Record, opts ...dal.InsertOption) error {
	options := dal.NewInsertOptions(opts...)
	gen := options.IDGenerator()
	if gen == nil && options.PreferAdapterGeneratedID() {
		// The in-memory backend has no native ID generation mechanism, so per the
		// dal.WithAdapterGeneratedID contract fall back to the default random-string generator.
		gen = dal.NewInsertOptions(dal.WithRandomStringKey(dal.DefaultRandomStringIDLength, 5)).IDGenerator()
	}

	if opt := s.optimistic(); opt != nil {
		if gen != nil {
			err := dal.InsertWithIdGenerator(ctx, rec, gen, insertWithGeneratorMaxAttempts,
				func(key *record.Key) error {
					present, err := opt.exists(key)
					if err != nil {
						return err
					}
					if present {
						return nil // id is taken: signal "exists" so generation retries
					}
					return record.ErrRecordNotFound // id is free: signal "not found" so it is inserted
				},
				opt.insert,
			)
			if err == nil {
				s.markWrite()
			}
			return err
		}
		if err := opt.insert(rec); err != nil {
			return err
		}
		s.markWrite()
		return nil
	}

	if gen != nil {
		err := dal.InsertWithIdGenerator(ctx, rec, gen, insertWithGeneratorMaxAttempts,
			func(key *record.Key) error {
				if s.db.engine(key.Collection()).exists(keyID(key)) {
					return nil // id is taken: signal "exists" so generation retries
				}
				return record.ErrRecordNotFound // id is free: signal "not found" so it is inserted
			},
			func(r record.Record) error {
				return s.save(r, false)
			},
		)
		if err == nil {
			s.markWrite()
		}
		return err
	}
	if err := s.save(rec, false); err != nil {
		return err
	}
	s.markWrite()
	return nil
}

// InsertMulti calls Insert for each record with the same options and returns the first error.
func (s session) InsertMulti(ctx context.Context, records []record.Record, opts ...dal.InsertOption) error {
	for _, record := range records {
		if err := s.Insert(ctx, record, opts...); err != nil {
			return err
		}
	}
	return nil
}

// Delete removes key and marks the session as having written.
// An optimistic session buffers the delete; otherwise the engine deletes the id and the conflict version is bumped.
func (s session) Delete(_ context.Context, key *record.Key) error {
	if opt := s.optimistic(); opt != nil {
		opt.delete(key)
		s.markWrite()
		return nil
	}
	id := keyID(key)
	s.db.engine(key.Collection()).delete(id)
	s.db.bumpConflictVersion(key.Collection(), id)
	s.markWrite()
	return nil
}

// DeleteMulti calls Delete for every key, discards each error, and returns nil.
func (s session) DeleteMulti(ctx context.Context, keys []*record.Key) error {
	for _, key := range keys {
		_ = s.Delete(ctx, key)
	}
	return nil
}

// Update builds a map record for key and calls UpdateRecord with the same updates and preconditions.
func (s session) Update(ctx context.Context, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	record := record.NewRecordWithData(key, map[string]any{})
	return s.UpdateRecord(ctx, record, updates, preconditions...)
}

// UpdateRecord applies updates to the record and marks a write when they succeed.
// Preconditions are ignored. An optimistic session buffers the update; otherwise the collection engine applies it and the conflict version is bumped.
func (s session) UpdateRecord(_ context.Context, record record.Record, updates []update.Update, _ ...dal.Precondition) error {
	if opt := s.optimistic(); opt != nil {
		if err := opt.updateRecord(record, updates); err != nil {
			return err
		}
		s.markWrite()
		return nil
	}
	collectionName := record.Key().Collection()
	if err := s.db.guardCollection(collectionName); err != nil {
		return err
	}
	id := keyID(record.Key())
	if err := s.db.engine(collectionName).update(id, updates); err != nil {
		return err
	}
	s.db.bumpConflictVersion(collectionName, id)
	s.markWrite()
	return nil
}

// UpdateMulti calls Update for each key with the same updates and preconditions, and returns the first error.
func (s session) UpdateMulti(ctx context.Context, keys []*record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	for _, key := range keys {
		if err := s.Update(ctx, key, updates, preconditions...); err != nil {
			return err
		}
	}
	return nil
}

// ExecuteQueryToRecordsReader evaluates a structured query against in-memory collection rows and returns a records reader.
// It rejects reads after writes, non-structured queries, queries that cannot see this transaction's uncommitted writes, and joins inside an optimistic read-write transaction.
// A join is executed separately; a grouped query is aggregated; other rows are ordered, cursored, limited, and projected or materialized.
func (s session) ExecuteQueryToRecordsReader(_ context.Context, query dal.Query) (dal.RecordsReader, error) {
	if err := s.allowRead(); err != nil {
		return nil, err
	}
	if opt := s.optimistic(); opt != nil {
		// A query scans committed storage directly (see loadCandidateRows)
		// rather than resolving keys through the transaction's pending view, so
		// it cannot see writes this transaction has buffered but not committed.
		// Answering it anyway would silently return a stale result — a
		// correctness trap, not a convenience.
		//
		// In the default locked mode this is normally unreachable: the default
		// noReadsAfterWritesInTransaction rule already rejects any read after a
		// write, so a query can only run while the buffer is empty, and reading
		// committed storage is then exactly correct. It becomes reachable only
		// under WithInterleavedReadsAndWritesInTransaction, where a query may
		// legitimately follow a write.
		if opt.hasBufferedWrites() {
			return nil, fmt.Errorf("%w: a query inside a read-write transaction cannot see that transaction's own uncommitted writes; issue the query before the first write, or read by key", dal.ErrNotSupported)
		}
	}
	q, ok := query.(dal.StructuredQuery)
	if !ok {
		return nil, dal.ErrNotSupported
	}
	if opt := s.optimistic(); opt != nil && s.db.optimisticConcurrency {
		// A query inside an optimistic-mode transaction participates in the
		// transaction's snapshot and conflict detection at COLLECTION
		// granularity: its result depends on every record in the collection,
		// including ones that do not exist yet, which the per-key read set
		// cannot name — so registering the collection is what makes phantom
		// inserts conflict instead of slipping past commit validation. The
		// registration (and the abort when the collection was already written
		// after this transaction's snapshot) happens in
		// observeCollectionAtSnapshot; db.mu is then held for the remainder of
		// this call so the scan below reads exactly the registered state.
		if len(q.From().Joins()) > 0 {
			// Firestore — the backend a transactional query must stay
			// faithful to — has no joins at all, and a join here would scan
			// several collections in one result. Refuse rather than invent
			// multi-collection transactional semantics no real backend has.
			return nil, fmt.Errorf("%w: joins are not supported inside a read-write transaction; run the join outside the transaction", dal.ErrNotSupported)
		}
		opt.lock()
		defer opt.unlock()
		if err := opt.observeCollectionAtSnapshot(q.From().Base().Name()); err != nil {
			return nil, err
		}
	}
	if len(q.From().Joins()) > 0 {
		return s.executeJoinQuery(q)
	}
	base := q.From().Base()
	collectionName := base.Name()
	factory, err := s.db.recordFactory(collectionName)
	if err != nil {
		return nil, err
	}
	where := truncateConditionTimes(q.Where(), s.db.timePrecision) // bounds at storage precision, once
	allRows, err := s.loadCandidateRows(collectionName, where)
	if err != nil {
		return nil, err
	}
	if len(allRows) == 0 {
		return dal.NewRecordsReader([]record.Record{}), nil
	}
	known := map[string]bool{"": true, base.Name(): true}
	if a := base.Alias(); a != "" {
		known[a] = true
	}
	if err := validateOrderSources(q.OrderBy(), known); err != nil {
		return nil, err
	}
	grouped := len(q.GroupBy()) > 0
	if !grouped {
		if err := validateColumns(q.Columns(), known); err != nil {
			return nil, err
		}
	}
	var parent *record.Key
	if cr, ok := base.(dal.CollectionRef); ok {
		parent = cr.Parent()
	}
	rows := make([]memoryRow, 0, len(allRows))
	for _, row := range allRows {
		if where != nil {
			matched, err := matchesWhere(where, baseSources(base, row.data), known)
			if err != nil {
				return nil, err
			}
			if !matched {
				continue
			}
		}
		// Parent-scoped query: keep only rows whose stored key is a direct child
		// of the requested parent. A nil parent (root collection ref) is the
		// collection-group case and keeps every row across all parents.
		if parent != nil && !isChildOf(row.key, parent) {
			continue
		}
		rows = append(rows, row)
	}
	if grouped {
		srcs := make([]rowSources, len(rows))
		for i, row := range rows {
			srcs[i] = baseSources(base, row.data)
		}
		return executeGroupedReader(q, srcs, collectionName, known)
	}
	orderedValues, err := orderedTimestampSources(rows, q, factory)
	if err != nil {
		return nil, err
	}
	orderBySources(rows, q.OrderBy(),
		func(r memoryRow) map[string]map[string]any {
			if values := orderedValues[r.id]; values != nil {
				return baseSources(base, values)
			}
			return baseSources(base, r.data)
		},
		func(r memoryRow) string {
			if collectionGroupSource(base) && r.key != nil {
				return keyPath(r.key)
			}
			return r.id
		})
	rows, err = applySingleSourceCursor(rows, q)
	if err != nil {
		return nil, err
	}
	if offset := q.Offset(); offset > 0 {
		if offset >= len(rows) {
			rows = rows[:0]
		} else {
			rows = rows[offset:]
		}
	}
	if limit := q.Limit(); limit > 0 && limit < len(rows) {
		rows = rows[:limit]
	}
	columns := q.Columns()
	records := make([]record.Record, len(rows))
	for i, row := range rows {
		key := resultKey(row, collectionName)
		if len(columns) > 0 {
			projected := projectRow(columns, baseSources(base, row.data))
			if source, ok := q.(interface {
				OrderedAggregateSourceFields() []dal.FieldRef
				OrderedAggregateSourceValues(any) map[string]any
			}); ok && len(source.OrderedAggregateSourceFields()) > 0 {
				if err := promoteOrderedSourceTimestamps(projected, row, factory, source.OrderedAggregateSourceValues); err != nil {
					return nil, err
				}
			}
			records[i] = record.NewRecordWithData(key, projected).SetError(nil)
			continue
		}
		template := q.IntoRecord()
		if template == nil && factory != nil {
			data := factory()
			if err := row.materialize(data); err != nil {
				return nil, err
			}
			records[i] = record.NewRecordWithData(key, data).SetError(nil)
			continue
		}
		if template == nil {
			records[i] = record.NewRecord(key).SetError(nil)
			continue
		}
		data := template.Data()
		if err := row.materialize(data); err != nil {
			return nil, err
		}
		records[i] = record.NewRecordWithData(key, data).SetError(nil)
	}
	return dal.NewRecordsReader(records), nil
}

// Collection-group DocumentID is the full physical record path, including its
// parent chain. Collection-scoped identities keep their existing local-ID shape.
func collectionGroupSource(source dal.RecordsetSource) bool {
	switch source.(type) {
	case dal.CollectionGroupRef, *dal.CollectionGroupRef:
		return true
	default:
		return false
	}
}

// applySingleSourceCursor implements the cursor shape that DALgo can prove
// without an adapter-specific encoded tuple: one typed DocumentID order. A
// deleted cursor document still advances lexically, matching a Firestore
// DocumentID value cursor instead of requiring the row to remain present.
func applySingleSourceCursor(rows []memoryRow, q dal.StructuredQuery) ([]memoryRow, error) {
	startFrom, startAfter := q.StartFrom(), q.StartAfter()
	if startFrom == "" && startAfter == "" {
		return rows, nil
	}
	if startFrom != "" && startAfter != "" {
		return nil, fmt.Errorf("%w: StartFrom and StartAfter are mutually exclusive", dal.ErrNotSupported)
	}
	orderBy := q.OrderBy()
	if len(orderBy) != 1 {
		return nil, fmt.Errorf("%w: cursors require exactly one typed DocumentID order", dal.ErrNotSupported)
	}
	field, ok := orderBy[0].Expression().(dal.FieldRef)
	if !ok || !field.IsID() || field.Source() != "" {
		return nil, fmt.Errorf("%w: cursors require a typed DocumentID order", dal.ErrNotSupported)
	}
	cursor, exclusive := string(startFrom), false
	if startAfter != "" {
		cursor, exclusive = string(startAfter), true
	}
	descending := orderBy[0].Descending()
	first := len(rows)
	for i, row := range rows {
		id := row.id
		if row.key != nil {
			if collectionGroupSource(q.From().Base()) {
				id = keyPath(row.key)
			} else {
				id = fmt.Sprint(row.key.ID)
			}
		}
		include := id >= cursor
		if descending {
			include = id <= cursor
		}
		if exclusive && id == cursor {
			include = false
		}
		if include {
			first = i
			break
		}
	}
	return rows[first:], nil
}

var _ dal.ReadwriteTransaction = (*session)(nil)

type memoryRow struct {
	id          string
	data        map[string]any
	materialize func(target any) error
	key         *record.Key
}

func (s session) save(record record.Record, overwrite bool) error {
	collectionName := record.Key().Collection()
	if err := s.db.guardCollection(collectionName); err != nil {
		record.SetError(err)
		return err
	}
	record.SetError(nil)
	id := keyID(record.Key())
	if err := s.db.engine(collectionName).store(id, record, overwrite); err != nil {
		record.SetError(err)
		return err
	}
	s.db.bumpConflictVersion(collectionName, id)
	record.SetError(nil)
	return nil
}

// keyID is a record's storage identity within its per-leaf-collection engine.
// Records are grouped by leaf collection name, so a nested record's leaf id is
// not unique on its own: spaces/A/items/i1 and spaces/B/items/i1 share the leaf
// id "i1" yet are distinct records (as in Firestore). Root-level records keep
// the bare leaf id (backward compatible, and what the white-box engine tests
// address records by); nested records are keyed by their full parent-chain path
// so the same leaf id under different parents no longer collides.
func keyID(key *record.Key) string {
	if key.Parent() == nil {
		return fmt.Sprint(key.ID)
	}
	return keyPath(key)
}

// keyPath builds a record's full "collection/id/collection/id/…" path from the
// root down. Unlike record.Key.String it performs no validation and so never
// panics on an incomplete key — keyID can run on the insert-generator path
// before a generated id is finalized.
func keyPath(key *record.Key) string {
	var parts []string
	for k := key; k != nil; k = k.Parent() {
		parts = append([]string{k.Collection() + "/" + fmt.Sprint(k.ID)}, parts...)
	}
	return strings.Join(parts, "/")
}

// resultKey returns the stored full key (with its parent chain) for a query
// result row, falling back to a leaf-only key when a row carries none.
func resultKey(row memoryRow, collectionName string) *record.Key {
	if row.key != nil {
		return row.key
	}
	return record.NewKeyWithID(collectionName, row.id)
}

// isChildOf reports whether key's immediate parent is the given parent (by full
// path) — used to scope a parent-anchored collection query. Both keys come from
// stored records / collection refs and so are valid.
func isChildOf(key, parent *record.Key) bool {
	if key == nil || parent == nil {
		return false
	}
	p := key.Parent()
	if p == nil {
		return false
	}
	return p.String() == parent.String()
}

func matchesComparison(data map[string]any, comparison dal.Comparison) bool {
	switch left := comparison.Left.(type) {
	case dal.FieldRef:
		switch right := comparison.Right.(type) {
		case dal.Constant:
			if bound, ok := right.Value.(time.Time); ok {
				// JSON rows lose the Go timestamp type. Only a typed query
				// bound opts into time comparison; string queries stay lexical.
				value, _ := fieldValue(data, left.Name())
				text, ok := value.(string)
				if !ok {
					return false
				}
				at, err := time.Parse(time.RFC3339Nano, text)
				return err == nil && compareOp(comparison.Operator, at.Compare(bound), 0)
			}
			norm := normalizeConstant(right.Value)
			switch comparison.Operator {
			case dal.Equal:
				value, _ := fieldValue(data, left.Name())
				return valuesEqual(value, norm)
			case dal.GreaterThen, dal.GreaterOrEqual, dal.LessThen, dal.LessOrEqual:
				value, ok := fieldValue(data, left.Name())
				if !ok {
					return false
				}
				return compareOp(comparison.Operator, value, norm)
			default:
				return false
			}
		case dal.Array:
			// dalgo2firestore maps FieldRef vs dal.Array to "array-contains-any"
			// regardless of the operator; mirror that.
			value, _ := fieldValue(data, left.Name())
			return fieldContainsAny(value, right.Value)
		default:
			return false
		}
	case dal.Constant:
		// dalgo2firestore maps Constant In FieldRef to "array-contains".
		right, ok := comparison.Right.(dal.FieldRef)
		if !ok || comparison.Operator != dal.In {
			return false
		}
		value, _ := fieldValue(data, right.Name())
		return fieldContains(value, normalizeConstant(left.Value))
	default:
		return false
	}
}

// fieldContains reports whether the record field's value is a slice or array
// containing v. Serialized rows decode JSON arrays as []any, so elements are
// matched per elementEquals.
func fieldContains(fieldValue, v any) bool {
	rv := reflect.ValueOf(fieldValue)
	if !rv.IsValid() || (rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array) {
		return false
	}
	for i := 0; i < rv.Len(); i++ {
		if elementEquals(rv.Index(i).Interface(), v) {
			return true
		}
	}
	return false
}

// fieldContainsAny reports whether the record field's value is a slice or
// array containing at least one element of values ("array-contains-any").
func fieldContainsAny(fieldValue, values any) bool {
	rv := reflect.ValueOf(values)
	if !rv.IsValid() || (rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array) {
		return false
	}
	for i := 0; i < rv.Len(); i++ {
		if fieldContains(fieldValue, rv.Index(i).Interface()) {
			return true
		}
	}
	return false
}

// elementEquals matches an array element against a constant. Numbers are
// compared by value because serialized rows decode all JSON numbers as
// float64; everything else uses Go equality (uncomparable values never match).
func elementEquals(a, b any) bool {
	if eq, ok := numbersEqual(a, b); ok {
		return eq
	}
	if t := reflect.TypeOf(a); t != nil && !t.Comparable() {
		return false
	}
	if t := reflect.TypeOf(b); t != nil && !t.Comparable() {
		return false
	}
	return a == b
}

// normalizeConstant normalizes ordinary query constants like serialized rows
// (JSON marshal then unmarshal into any). Typed timestamp WHERE bounds are
// handled before this function to avoid lexical RFC3339 comparison.
func normalizeConstant(v any) any {
	b, err := json.Marshal(v, jsonv1.DefaultOptionsV1())
	if err != nil {
		return v
	}
	// b is valid JSON produced by Marshal above, so unmarshalling into any never
	// fails.
	var out any
	_ = unmarshalGeneric(b, &out)
	return out
}

func compare(a, b any) int {
	if left, ok := a.(time.Time); ok {
		if right, ok := b.(time.Time); ok {
			return left.Compare(right)
		}
	}
	na, aOK := parseNumber(a)
	nb, bOK := parseNumber(b)
	if aOK && bOK {
		return compareParsed(na, nb)
	}
	as, bs := fmt.Sprint(a), fmt.Sprint(b)
	switch {
	case as < bs:
		return -1
	case as > bs:
		return 1
	default:
		return 0
	}
}

func number(v any) (float64, bool) {
	if pn, ok := parseNumber(v); ok {
		return pn.toFloat(), true
	}
	return 0, false
}
