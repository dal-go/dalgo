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
		{"RFC3339 strings stay lexical: 12.5Z before 12Z", "2026-11-04T10:11:12.5Z", "2026-11-04T10:11:12Z", -1},
		{"RFC3339 strings stay lexical: 12Z after 12.5Z", "2026-11-04T10:11:12Z", "2026-11-04T10:11:12.5Z", 1},
		{"RFC3339 offset strings stay lexical", "2026-11-04T12:11:12+02:00", "2026-11-04T10:11:12Z", 1},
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

	t.Run("compare/transitive on mixed column", func(t *testing.T) {
		mixed := []any{
			nil,
			false,
			true,
			float64(1),
			float64(2),
			"2026-01-01T10:00:00+02:00",
			"2026-01-01T09:00:00Z",
			"2026-01-01T09:30",
			"2026-11-04T10:11:12Z",
			"2026-11-04T10:11:12.5Z",
			"2026-11-04T12:11:12+02:00",
			"not-a-time",
			time.Date(2026, 1, 1, 8, 30, 0, 0, time.UTC),
			base,
			base.In(plusTwo),
			halfSec,
			later,
			[]any{"a"},
			[]any{"b"},
			map[string]any{"a": 1},
			map[string]any{"b": 1},
		}
		sign := func(v int) int {
			switch {
			case v < 0:
				return -1
			case v > 0:
				return 1
			default:
				return 0
			}
		}
		for i, a := range mixed {
			if got := compareAggregationValues(a, a); got != 0 {
				t.Fatalf("reflexivity failed for mixed[%d]=%#v: got %d", i, a, got)
			}
			for _, b := range mixed {
				ab := sign(compareAggregationValues(a, b))
				ba := sign(compareAggregationValues(b, a))
				if ab != -ba {
					t.Fatalf("antisymmetry failed for (%#v, %#v): %d vs %d", a, b, ab, ba)
				}
				for _, c := range mixed {
					bc := sign(compareAggregationValues(b, c))
					ac := sign(compareAggregationValues(a, c))
					if ab < 0 && bc < 0 && ac >= 0 {
						t.Fatalf("transitivity (<) failed: %#v < %#v < %#v, but cmp(a,c)=%d", a, b, c, ac)
					}
					if ab == 0 && ac != bc {
						t.Fatalf("equivalence compatibility failed: %#v == %#v, cmp(a,c)=%d != cmp(b,c)=%d (c=%#v)", a, b, ac, bc, c)
					}
				}
			}
		}
	})

	eqTests := []struct {
		name string
		a, b any
		want bool
	}{
		{"time equals time different zone", base, base.In(plusTwo), true},
		{"time differs time", base, halfSec, false},
		{"RFC3339 Z equals time non-UTC", "2026-11-04T10:11:12Z", base.In(plusTwo), true},
		{"RFC3339 offset equals time UTC", "2026-11-04T12:11:12+02:00", base, true},
		{"time equals RFC3339 trailing zeros", base, "2026-11-04T10:11:12.000Z", true},
		{"RFC3339 offset string differs from Z string", "2026-11-04T12:11:12+02:00", "2026-11-04T10:11:12Z", false},
		{"RFC3339 trailing zeros string differs from Z string", "2026-11-04T10:11:12.000Z", "2026-11-04T10:11:12Z", false},
		{"time vs non-time string", base, "not-a-time", false},
		{"non-time string vs time", "not-a-time", base, false},
		{"time vs number", base, 123, false},
		{"number vs time", 123, base, false},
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

	predTests := []struct {
		name    string
		a, b    any
		wantCmp int
		wantOK  bool
	}{
		{"neither time keeps lexical strings", "2026-11-04T10:11:12.5Z", "2026-11-04T10:11:12Z", -1, true},
		{"both time compare by instant", base, base.In(plusTwo), 0, true},
		{"both time before", base, halfSec, -1, true},
		{"both time after", later, base, 1, true},
		{"time and RFC3339 string compare by instant", base, "2026-11-04T10:11:12.5Z", -1, true},
		{"RFC3339 string and time compare by instant", "2026-11-04T10:11:12.5Z", base, 1, true},
		{"time and RFC3339 offset equal", base, "2026-11-04T12:11:12+02:00", 0, true},
		{"time and non-time string incompatible", base, "not-a-time", 0, false},
		{"non-time string and time incompatible", "not-a-time", base, 0, false},
		{"number and time incompatible", 123, base, 0, false},
		{"time and number incompatible", base, 123, 0, false},
		{"slice and time incompatible", []any{1}, base, 0, false},
		{"map and time incompatible", map[string]any{"k": 1}, base, 0, false},
	}
	for _, tc := range predTests {
		t.Run("predicate/"+tc.name, func(t *testing.T) {
			gotCmp, gotOK := comparePredicateValues(tc.a, tc.b)
			if gotOK != tc.wantOK || gotCmp != tc.wantCmp {
				t.Fatalf("comparePredicateValues(%v, %v) = (%d, %v), want (%d, %v)", tc.a, tc.b, gotCmp, gotOK, tc.wantCmp, tc.wantOK)
			}
		})
	}

	t.Run("normalizeAggregationValue preserves RFC3339 strings verbatim", func(t *testing.T) {
		for _, s := range []string{"2026-11-04T12:11:12+02:00", "2026-11-04T10:11:12.000Z"} {
			if got := normalizeAggregationValue(s); got != s {
				t.Fatalf("normalizeAggregationValue(%q) = %#v, want %q", s, got, s)
			}
		}
	})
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
				joinTestRecord("Orders", "oWholeUTC", map[string]any{
					"id":     "oWholeUTC",
					"userId": 1,
					"at":     tWhole.Format(time.RFC3339Nano), // "2026-11-04T10:11:12Z"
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
			name:  "equal time.Time UTC matches UTC and non-UTC stored strings",
			where: NewComparison(NewFieldRef("o", "at"), Equal, NewConstant(tWhole)),
			want:  []string{"oWhole", "oWholeUTC"},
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
			want:  []string{"oWhole", "oWholeUTC"},
		},
		{
			name:  "less or equal half second excludes non-time values",
			where: NewComparison(NewFieldRef("o", "at"), LessOrEqual, NewConstant(tHalf)),
			want:  []string{"oWhole", "oWholeUTC", "oHalf"},
		},
		{
			name:  "IN with time.Time values in non-UTC zone",
			where: NewComparison(NewFieldRef("o", "at"), In, Array{Value: []time.Time{tWhole.In(plusTwo), tLater}}),
			want:  []string{"oWhole", "oWholeUTC", "oLater"},
		},
		{
			name:  "IN with string values stays exact text",
			where: NewComparison(NewFieldRef("o", "at"), In, Array{Value: []string{tWhole.Format(time.RFC3339Nano)}}),
			want:  []string{"oWholeUTC"},
		},
		{
			name:  "NOT IN with time.Time UTC excludes UTC and non-UTC stored strings",
			where: NewComparison(NewFieldRef("o", "at"), NotIn, Array{Value: []time.Time{tWhole, tLater}}),
			want:  []string{"oHalf", "oBadStr", "oNum"},
		},
		{
			name:  "NOT IN with time.Time non-UTC excludes UTC and non-UTC stored strings",
			where: NewComparison(NewFieldRef("o", "at"), NotIn, Array{Value: []time.Time{tWhole.In(plusTwo), tLater}}),
			want:  []string{"oHalf", "oBadStr", "oNum"},
		},
		{
			name:  "NOT IN with string values stays exact text",
			where: NewComparison(NewFieldRef("o", "at"), NotIn, Array{Value: []string{tWhole.Format(time.RFC3339Nano)}}),
			want:  []string{"oWhole", "oHalf", "oLater", "oBadStr", "oNum"},
		},
		{
			name:  "two stored RFC3339 string fields stay lexical",
			where: NewComparison(NewFieldRef("o", "at"), GreaterThen, NewFieldRef("u", "createdAt")),
			want:  []string{"oWhole", "oLater", "oBadStr"},
		},
		{
			name:  "two stored RFC3339 string fields require exact spelling for equality",
			where: NewComparison(NewFieldRef("o", "at"), Equal, NewFieldRef("u", "createdAt")),
			want:  []string{"oWholeUTC"},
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

	t.Run("ON joins RFC3339 strings by exact text for both hash and nested loop", func(t *testing.T) {
		for _, alg := range []JoinAlgorithm{JoinAlgorithmHash, JoinAlgorithmNestedLoop} {
			onTime := NewJoinedSource(orders, JoinInner, NewComparison(NewFieldRef("u", "createdAt"), Equal, NewFieldRef("o", "at"))).
				WithAlgorithms(alg)
			q := From(users).Join(onTime).NewQuery().
				SelectColumns(Column{Expression: NewFieldRef("o", "id"), Alias: "oid"})
			got := runIDs(t, q)
			if len(got) != 1 || got[0] != "oWholeUTC" {
				t.Fatalf("alg=%s got %v, want [oWholeUTC]", alg, got)
			}
		}
	})

	t.Run("ORDER BY string timestamps stays lexical", func(t *testing.T) {
		q := From(users).Join(inner).NewQuery().
			Where(NewComparison(NewFieldRef("o", "at"), GreaterOrEqual, NewConstant(tWhole))).
			OrderBy(Ascending(NewFieldRef("o", "at"))).
			SelectColumns(Column{Expression: NewFieldRef("o", "id"), Alias: "oid"})
		got := runIDs(t, q)
		// Lexical order: "10:11:12.5Z" < "10:11:12Z" < "10:11:13Z" < "12:11:12+02:00".
		want := []string{"oHalf", "oWholeUTC", "oLater", "oWhole"}
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("got %v, want %v", got, want)
			}
		}
	})

	t.Run("GROUP BY, COUNT(DISTINCT), MIN/MAX and string Constant keep distinct spellings", func(t *testing.T) {
		offsetStr := tWhole.In(plusTwo).Format(time.RFC3339Nano)
		q := From(users).Join(inner).NewQuery().
			Where(NewComparison(NewFieldRef("o", "at"), Equal, NewConstant(tWhole))).
			GroupBy(NewConstant(offsetStr)).
			SelectColumns(
				Column{Expression: NewConstant(offsetStr), Alias: "constAt"},
				CountDistinctAs(NewFieldRef("o", "at"), "distinctAt"),
				MinAs(NewFieldRef("o", "at"), "minAt"),
				MaxAs(NewFieldRef("o", "at"), "maxAt"),
			)
		reader, err := db.ExecuteQueryToRecordsReader(ctx, q)
		if err != nil {
			t.Fatalf("ExecuteQueryToRecordsReader: %v", err)
		}
		recs, err := ReadAllToRecords(ctx, reader)
		if err != nil {
			t.Fatalf("ReadAllToRecords: %v", err)
		}
		if len(recs) != 1 {
			t.Fatalf("got %d rows, want 1", len(recs))
		}
		row := recs[0].Data().(map[string]any)
		if row["constAt"] != offsetStr {
			t.Fatalf("constAt = %#v, want %q", row["constAt"], offsetStr)
		}
		if row["distinctAt"] != int64(2) {
			t.Fatalf("distinctAt = %#v, want 2", row["distinctAt"])
		}
		if row["minAt"] != tWhole.Format(time.RFC3339Nano) || row["maxAt"] != offsetStr {
			t.Fatalf("min/max = (%#v, %#v), want (%q, %q)", row["minAt"], row["maxAt"], tWhole.Format(time.RFC3339Nano), offsetStr)
		}
	})

	t.Run("GROUP BY and HAVING with time.Time bound", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			having Condition
			want   []string
		}{
			{
				name:   "field <= time.Time",
				having: NewComparison(NewFieldRef("o", "at"), LessOrEqual, NewConstant(tHalf)),
				want:   []string{"oWhole", "oWholeUTC", "oHalf"},
			},
			{
				name:   "time.Time >= field",
				having: NewComparison(NewConstant(tHalf), GreaterOrEqual, NewFieldRef("o", "at")),
				want:   []string{"oWhole", "oWholeUTC", "oHalf"},
			},
			{
				name:   "field == time.Time matches across zones",
				having: NewComparison(NewFieldRef("o", "at"), Equal, NewConstant(tWhole.In(plusTwo))),
				want:   []string{"oWhole", "oWholeUTC"},
			},
			{
				name:   "field == string constant stays exact",
				having: NewComparison(NewFieldRef("o", "at"), Equal, NewConstant(tWhole.Format(time.RFC3339Nano))),
				want:   []string{"oWholeUTC"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				q := From(users).Join(inner).NewQuery().
					GroupBy(NewFieldRef("o", "id"), NewFieldRef("o", "at")).
					Having(tc.having).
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
	})

	t.Run("ordered predicates with time.Time bound reject non-timestamp strings", func(t *testing.T) {
		badRow := NewComparison(NewFieldRef("o", "id"), Equal, NewConstant("oBadStr"))
		cases := []struct {
			name string
			pred Condition
		}{
			{"field < time.Time", NewComparison(NewFieldRef("o", "at"), LessThen, NewConstant(tLater))},
			{"field <= time.Time", NewComparison(NewFieldRef("o", "at"), LessOrEqual, NewConstant(tLater))},
			{"field > time.Time", NewComparison(NewFieldRef("o", "at"), GreaterThen, NewConstant(tWhole))},
			{"field >= time.Time", NewComparison(NewFieldRef("o", "at"), GreaterOrEqual, NewConstant(tWhole))},
			{"time.Time > field", NewComparison(NewConstant(tLater), GreaterThen, NewFieldRef("o", "at"))},
			{"time.Time >= field", NewComparison(NewConstant(tLater), GreaterOrEqual, NewFieldRef("o", "at"))},
			{"time.Time < field", NewComparison(NewConstant(tWhole), LessThen, NewFieldRef("o", "at"))},
			{"time.Time <= field", NewComparison(NewConstant(tWhole), LessOrEqual, NewFieldRef("o", "at"))},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				q := From(users).Join(inner).NewQuery().
					Where(NewGroupCondition(And, badRow, tc.pred)).
					SelectColumns(Column{Expression: NewFieldRef("o", "id"), Alias: "oid"})
				if got := runIDs(t, q); len(got) != 0 {
					t.Fatalf("got %v, want []", got)
				}
			})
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
		want := []string{"oWhole", "oWholeUTC", "oHalf"}
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("got %v, want %v", got, want)
			}
		}
	})

	t.Run("recursive subquery WHERE NOT IN with time.Time excludes non-UTC stored strings", func(t *testing.T) {
		sub := From(users).NewQuery().
			Where(NewComparison(NewFieldRef("u", "id"), Equal, NewFieldRef("o", "userId"))).
			SelectColumns(Column{Expression: NewFieldRef("u", "id"), Alias: "id"})
		for _, tc := range []struct {
			name   string
			values []time.Time
		}{
			{"UTC time.Time slice", []time.Time{tWhole, tLater}},
			{"non-UTC time.Time slice", []time.Time{tWhole.In(plusTwo), tLater}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				q := From(orders).NewQuery().
					Where(NewGroupCondition(And,
						NewExistsCondition(sub),
						NewComparison(NewFieldRef("o", "at"), NotIn, Array{Value: tc.values}),
					)).
					SelectColumns(Column{Expression: NewFieldRef("o", "id"), Alias: "oid"})
				got := runIDs(t, q)
				want := []string{"oHalf", "oBadStr", "oNum"}
				if len(got) != len(want) {
					t.Fatalf("got %v, want %v", got, want)
				}
				for i := range want {
					if got[i] != want[i] {
						t.Fatalf("got %v, want %v", got, want)
					}
				}
			})
		}
	})
}
