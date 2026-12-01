package dalgo2memory

import (
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
)

// serializedEngine is the default storage engine: it stores each record as
// JSON bytes keyed by id, and owns the marshal/unmarshal, duplicate-on-insert,
// not-found, and unknown-field validation that the adapter performed before the
// storage-engine seam. Its formal behavioral contract is owned by the
// serialized-storage Feature; here it is the unselected default.
//
// collection and factory carry the schema context needed for unknown-field
// rejection: factory is nil when the collection has no registered record type
// (schemaless), in which case no field validation is performed.
type serializedEngine struct {
	collection    string
	factory       func() any
	records       map[string][]byte
	keys          map[string]*record.Key // full key (with parent chain) per stored id
	timePrecision time.Duration          // see database.timePrecision
}

func (e *serializedEngine) setTimePrecision(precision time.Duration) { e.timePrecision = precision }

var _ storageEngine = (*serializedEngine)(nil)

// newSerializedEngine builds a Serialized engine for a collection with the
// given record-type factory (nil when schemaless).
func newSerializedEngine(collection string, factory func() any) *serializedEngine {
	return &serializedEngine{
		collection: collection,
		factory:    factory,
		records:    make(map[string][]byte),
		keys:       make(map[string]*record.Key),
	}
}

func (e *serializedEngine) exists(id string) bool {
	_, ok := e.records[id]
	return ok
}

func (e *serializedEngine) store(id string, rec record.Record, overwrite bool) error {
	if !overwrite {
		if _, ok := e.records[id]; ok {
			return fmt.Errorf("%w: %s", record.ErrRecordExists, rec.Key())
		}
	}
	b, err := json.Marshal(truncateTimes(rec.Data(), e.timePrecision), jsonv1.DefaultOptionsV1(), json.Deterministic(true))
	if err != nil {
		return err
	}
	if e.factory != nil {
		if err := checkUnknownFields(e.collection, e.factory, b); err != nil {
			return err
		}
	}
	e.records[id] = b
	e.keys[id] = rec.Key()
	return nil
}

func (e *serializedEngine) load(id string, record record.Record) error {
	b, ok := e.records[id]
	if !ok {
		return dal.NewErrNotFoundByKey(record.Key(), nil)
	}
	if gd, ok := record.Data().(*internalGenericData); ok {
		var m map[string]any
		if err := unmarshalGeneric(b, &m); err != nil {
			return err
		}
		*gd = m
		return nil
	}
	return json.Unmarshal(b, record.Data(), jsonv1.DefaultOptionsV1())
}

func (e *serializedEngine) delete(id string) {
	delete(e.records, id)
	delete(e.keys, id)
}

func (e *serializedEngine) update(id string, updates []update.Update) error {
	b, ok := e.records[id]
	if !ok {
		return dal.NewErrNotFoundByKey(record.NewKeyWithID(e.collection, id), nil)
	}
	var data map[string]any
	if err := unmarshalGeneric(b, &data); err != nil {
		return err
	}
	if err := applyUpdatesToMap(data, updates, e.timePrecision); err != nil {
		return err
	}
	next, err := json.Marshal(data, jsonv1.DefaultOptionsV1(), json.Deterministic(true))
	if err != nil {
		return err
	}
	if e.factory != nil {
		if err := checkUnknownFields(e.collection, e.factory, next); err != nil {
			return err
		}
	}
	e.records[id] = next
	return nil
}

func (e *serializedEngine) rows() ([]engineRow, error) {
	rows := make([]engineRow, 0, len(e.records))
	for id, b := range e.records {
		var data map[string]any
		if err := unmarshalGeneric(b, &data); err != nil {
			return nil, err
		}
		raw := b
		rows = append(rows, engineRow{
			id:   id,
			data: data,
			materialize: func(target any) error {
				return json.Unmarshal(raw, target, jsonv1.DefaultOptionsV1())
			},
			key: e.keys[id],
		})
	}
	return rows, nil
}
