package dal

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/record"
)

func TestCompareAggregationValuesAndValuesEqual_TimeAndUncomparable(t *testing.T) {
	plusTwo := time.FixedZone("UTC+2", 2*3600)
	base := time.Date(2026, 11, 4, 10, 11, 12, 0, time.UTC)
	halfSec := time.Date(2026, 11, 4, 10, 11, 12, 500_000_000, time.UTC)
	later := base.Add(time.Second)

	cmpTests := []struct {
		name string
		a, b any
		want int
	}{
		{"time equals time different zone", base, base.In(plusTwo), 0},
		{"time before time", base, halfSec, -1},
		{"time after time", later, base, 1},
		{"RFC3339 string equals time different zone", "2026-11-04T10:11:12Z", base.In(plusTwo), 0},
		{"time equals RFC3339 non-UTC string", base, "2026-11-04T12:11:12+02:00", 0},
		{"RFC3339 trailing zeros equals time", "2026-11-04T10:11:12.000000Z", base, 0},
		{"RFC3339 whole second before fractional second", "2026-11-04T10:11:12Z", "2026-11-04T10:11:12.5Z", -1},
		{"RFC3339 fractional second after whole second", "2026-11-04T10:11:12.5Z", "2026-11-04T10:11:12Z", 1},
		{"RFC3339 offset strings same instant", "2026-11-04T12:11:12+02:00", "2026-11-04T10:11:12Z", 0},
		{"RFC3339 offset string earlier than Z string", "2026-11-04T12:11:12+02:00", "2026-11-04T10:11:13Z", -1},
		{"uncomparable slices same", []any{"a", 1}, []any{"a", 1}, 0},
		{"uncomparable slices ordered", []any{"a"}, []any{"b"}, -1},
		{"uncomparable maps same", map[string]any{"k": 1}, map[string]any{"k": 1}, 0},
		{"uncomparable maps ordered", map[string]any{"a": 1}, map[string]any{"b": 1}, -1},
	}
	for _, tc := range cmpTests {
		t.Run("compare/"+tc.name, func(t *testing.T) {
			if got := compareAggregationValues(tc.a, tc.b); got != tc.want {
				t.Fatalf("compareAggregationValues(%v, %v) = %d, want %d", tc.a, tc.b, got, tc.want)
			}
		})
	}

	eqTests := []struct {
		name string
		a, b any
		want bool
	}{
		{"time equals time different zone", base, base.In(plusTwo), true},
		{"time differs time", base, halfSec, false},
		{"RFC3339 Z equals time non-UTC", "2026-11-04T10:11:12Z", base.In(plusTwo), true},
		{"RFC3339 offset equals time UTC", "2026-11-04T12:11:12+02:00", base, true},
		{"RFC3339 offset equals RFC3339 Z", "2026-11-04T12:11:12+02:00", "2026-11-04T10:11:12Z", true},
		{"RFC3339 trailing zeros equals Z", "2026-11-04T10:11:12.000Z", "2026-11-04T10:11:12Z", true},
		{"time vs non-time string", base, "not-a-time", false},
		{"time vs number", base, 123, false},
		{"uncomparable slices do not panic", []any{1, 2}, []any{1, 2}, false},
		{"uncomparable maps do not panic", map[string]any{"k": "v"}, map[string]any{"k": "v"}, false},
	}
	for _, tc := range eqTests {
		t.Run("equal/"+tc.name, func(t *testing.T) {
			if got := valuesEqual(tc.a, tc.b); got != tc.want {
				t.Fatalf("valuesEqual(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}

	incompatTests := []struct {
		name string
		a, b any
		want bool
	}{
		{"neither time", "a", "b", false},
		{"time and RFC3339", base, "2026-11-04T10:11:12Z", false},
		{"RFC3339 and time", "2026-11-04T10:11:12Z", base, false},
		{"time and non-time string", base, "not-a-time", true},
		{"number and time", 123, base, true},
		{"slice and time", []any{1}, base, true},
		{"map and time", map[string]any{"k": 1}, base, true},
	}
	for _, tc := range incompatTests {
		t.Run("incompatible/"+tc.name, func(t *testing.T) {
			if got := incompatibleTimeComparison(tc.a, tc.b); got != tc.want {
				t.Fatalf("incompatibleTimeComparison(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

func TestGenericJoin_TimeAndUncomparableComparisons(t *testing.T) {
	ctx := context.Background()
	plusTwo := time.FixedZone("UTC+2", 2*3600)
	tWhole := time.Date(2026, 11, 4, 10, 11, 12, 0, time.UTC)
	tHalf := time.Date(2026, 11, 4, 10, 11, 12, 500_000_000, time.UTC)
	tLater := time.Date(2026, 11, 4, 10, 11, 13, 0, time.UTC)

	backend := &ignoringJoinBackend{
		data: map[string][]record.Record{
			"Users": {
				joinTestRecord("Users", "u1", map[string]any{
					"id":        1,
					"createdAt": tWhole.Format(time.RFC3339Nano), // "2026-11-04T10:11:12Z"
					"tags":      []any{"a", "b"},
					"meta":      map[string]any{"k": "v"},
				}),
			},
			"Orders": {
				joinTestRecord("Orders", "oWhole", map[string]any{
					"id":     "oWhole",
					"userId": 1,
					"at":     tWhole.In(plusTwo).Format(time.RFC3339Nano), // "2026-11-04T12:11:12+02:00"
					"tags":   []any{"a", "b"},
					"meta":   map[string]any{"k": "v"},
				}),
				joinTestRecord("Orders", "oHalf", map[string]any{
					"id":     "oHalf",
					"userId": 1,
					"at":     tHalf.Format(time.RFC3339Nano), // "2026-11-04T10:11:12.5Z"
				}),
				joinTestRecord("Orders", "oLater", map[string]any{
					"id":     "oLater",
					"userId": 1,
					"at":     tLater.Format(time.RFC3339Nano),
				}),
				joinTestRecord("Orders", "oBadStr", map[string]any{
					"id":     "oBadStr",
					"userId": 1,
					"at":     "not-a-time",
				}),
				joinTestRecord("Orders", "oNum", map[string]any{
					"id":     "oNum",
					"userId": 1,
					"at":     123,
				}),
			},
		},
		reads: map[string]int{},
	}

	db := NewDB(backend)
	users := NewRootCollectionRef("Users", "u")
	orders := NewRootCollectionRef("Orders", "o")
	inner := NewJoinedSource(orders, JoinInner, NewComparison(NewFieldRef("u", "id"), Equal, NewFieldRef("o", "userId")))

	runIDs := func(t *testing.T, q StructuredQuery) []string {
		t.Helper()
		reader, err := db.ExecuteQueryToRecordsReader(ctx, q)
		if err != nil {
			t.Fatalf("ExecuteQueryToRecordsReader: %v", err)
		}
		recs, err := ReadAllToRecords(ctx, reader)
		if err != nil {
			t.Fatalf("ReadAllToRecords: %v", err)
		}
		ids := make([]string, 0, len(recs))
		for _, rec := range recs {
			data := rec.Data().(map[string]any)
			ids = append(ids, data["oid"].(string))
		}
		return ids
	}

	whereTests := []struct {
		name  string
		where Condition
		want  []string
	}{
		{
			name:  "equal time.Time UTC matches non-UTC stored string",
			where: NewComparison(NewFieldRef("o", "at"), Equal, NewConstant(tWhole)),
			want:  []string{"oWhole"},
		},
		{
			name:  "equal time.Time non-UTC matches UTC stored string",
			where: NewComparison(NewFieldRef("o", "at"), Equal, NewConstant(tHalf.In(plusTwo))),
			want:  []string{"oHalf"},
		},
		{
			name:  "constant on left equals field",
			where: NewComparison(NewConstant(tHalf.In(plusTwo)), Equal, NewFieldRef("o", "at")),
			want:  []string{"oHalf"},
		},
		{
			name:  "greater than whole second excludes non-time values",
			where: NewComparison(NewFieldRef("o", "at"), GreaterThen, NewConstant(tWhole)),
			want:  []string{"oHalf", "oLater"},
		},
		{
			name:  "greater or equal half second",
			where: NewComparison(NewFieldRef("o", "at"), GreaterOrEqual, NewConstant(tHalf.In(plusTwo))),
			want:  []string{"oHalf", "oLater"},
		},
		{
			name:  "less than half second excludes non-time values",
			where: NewComparison(NewFieldRef("o", "at"), LessThen, NewConstant(tHalf)),
			want:  []string{"oWhole"},
		},
		{
			name:  "less or equal half second excludes non-time values",
			where: NewComparison(NewFieldRef("o", "at"), LessOrEqual, NewConstant(tHalf)),
			want:  []string{"oWhole", "oHalf"},
		},
		{
			name:  "IN with time.Time values in non-UTC zone",
			where: NewComparison(NewFieldRef("o", "at"), In, Array{Value: []time.Time{tWhole.In(plusTwo), tLater}}),
			want:  []string{"oWhole", "oLater"},
		},
		{
			name:  "two stored RFC3339 fields: 12.5Z > 12Z",
			where: NewComparison(NewFieldRef("o", "at"), GreaterThen, NewFieldRef("u", "createdAt")),
			want:  []string{"oHalf", "oLater", "oBadStr"},
		},
		{
			name:  "two stored RFC3339 fields equal across zones",
			where: NewComparison(NewFieldRef("o", "at"), Equal, NewFieldRef("u", "createdAt")),
			want:  []string{"oWhole"},
		},
		{
			name:  "uncomparable slice equality does not panic",
			where: NewComparison(NewFieldRef("u", "tags"), Equal, NewFieldRef("o", "tags")),
			want:  []string{},
		},
		{
			name:  "uncomparable map equality does not panic",
			where: NewComparison(NewFieldRef("u", "meta"), Equal, NewFieldRef("o", "meta")),
			want:  []string{},
		},
	}

	for _, tc := range whereTests {
		t.Run("where/"+tc.name, func(t *testing.T) {
			q := From(users).Join(inner).NewQuery().
				Where(tc.where).
				SelectColumns(Column{Expression: NewFieldRef("o", "id"), Alias: "oid"})
			got := runIDs(t, q)
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("got %v, want %v", got, tc.want)
				}
			}
		})
	}

	t.Run("ON joins RFC3339 strings across time zones for both hash and nested loop", func(t *testing.T) {
		for _, alg := range []JoinAlgorithm{JoinAlgorithmHash, JoinAlgorithmNestedLoop} {
			onTime := NewJoinedSource(orders, JoinInner, NewComparison(NewFieldRef("u", "createdAt"), Equal, NewFieldRef("o", "at"))).
				WithAlgorithms(alg)
			q := From(users).Join(onTime).NewQuery().
				SelectColumns(Column{Expression: NewFieldRef("o", "id"), Alias: "oid"})
			got := runIDs(t, q)
			if len(got) != 1 || got[0] != "oWhole" {
				t.Fatalf("alg=%s got %v, want [oWhole]", alg, got)
			}
		}
	})

	t.Run("ORDER BY timestamps sorts 12Z before 12.5Z", func(t *testing.T) {
		q := From(users).Join(inner).NewQuery().
			Where(NewComparison(NewFieldRef("o", "at"), GreaterOrEqual, NewConstant(tWhole))).
			OrderBy(Ascending(NewFieldRef("o", "at"))).
			SelectColumns(Column{Expression: NewFieldRef("o", "id"), Alias: "oid"})
		got := runIDs(t, q)
		want := []string{"oWhole", "oHalf", "oLater"}
		if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("GROUP BY and HAVING with time.Time bound", func(t *testing.T) {
		for _, having := range []Condition{
			NewComparison(NewFieldRef("o", "at"), LessOrEqual, NewConstant(tHalf)),
			NewComparison(NewConstant(tHalf), GreaterOrEqual, NewFieldRef("o", "at")),
		} {
			q := From(users).Join(inner).NewQuery().
				GroupBy(NewFieldRef("o", "id"), NewFieldRef("o", "at")).
				Having(having).
				SelectColumns(Column{Expression: NewFieldRef("o", "id"), Alias: "oid"})
			got := runIDs(t, q)
			if len(got) != 2 || got[0] != "oWhole" || got[1] != "oHalf" {
				t.Fatalf("got %v, want [oWhole oHalf]", got)
			}
		}
	})

	t.Run("recursive subquery WHERE with time.Time bound excludes non-time values", func(t *testing.T) {
		sub := From(users).NewQuery().
			Where(NewComparison(NewFieldRef("u", "id"), Equal, NewFieldRef("o", "userId"))).
			SelectColumns(Column{Expression: NewFieldRef("u", "id"), Alias: "id"})
		q := From(orders).NewQuery().
			Where(NewGroupCondition(And,
				NewExistsCondition(sub),
				NewComparison(NewFieldRef("o", "at"), LessOrEqual, NewConstant(tHalf.In(plusTwo))),
			)).
			SelectColumns(Column{Expression: NewFieldRef("o", "id"), Alias: "oid"})
		got := runIDs(t, q)
		if len(got) != 2 || got[0] != "oWhole" || got[1] != "oHalf" {
			t.Fatalf("got %v, want [oWhole oHalf]", got)
		}
	})
}
