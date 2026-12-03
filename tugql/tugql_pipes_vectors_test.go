package tugql

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

type pipeVectors struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
	Cases   []struct {
		Name     string `json:"name"`
		Text     string `json:"text"`
		Expected struct {
			Pipes       *[]TugQLPipe      `json:"pipes"`
			Pipeline    *[]TugQLPipeStage `json:"pipeline"`
			Definitions *[]struct {
				Name     string           `json:"name"`
				Pipeline []TugQLPipeStage `json:"pipeline"`
			} `json:"definitions"`
			Comments []string `json:"comments"`
			Print    *string  `json:"print"`
			Error    *struct {
				Code   string `json:"code"`
				Line   int    `json:"line"`
				Column int    `json:"column"`
			} `json:"error"`
		} `json:"expected"`
	} `json:"cases"`
}

// pipeVectorJSON compares trees through their JSON form, the shape another
// implementation would produce.
func pipeVectorJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTugQLPipeVectors(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "pipes", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors pipeVectors
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if vectors.Format != "tugql-pipes-suite" || vectors.Version != 1 || len(vectors.Cases) == 0 {
		t.Fatalf("invalid pipe vectors header: %s %d", vectors.Format, vectors.Version)
	}
	for _, tc := range vectors.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			doc, diags := ParseTugQL(tc.Text)
			if want := tc.Expected.Error; want != nil {
				if len(diags) == 0 || diags[0].Code != want.Code || diags[0].Span.Start != (TugQLPosition{Line: want.Line, Column: want.Column}) {
					t.Fatalf("want first diagnostic %s at %d:%d, got %#v", want.Code, want.Line, want.Column, diags)
				}
				return
			}
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %#v", diags)
			}
			tree := *doc.Tree
			if want := tc.Expected.Pipes; want != nil && pipeVectorJSON(t, append([]TugQLPipe{}, tree.Pipes...)) != pipeVectorJSON(t, *want) {
				t.Fatalf("pipes = %s, want %s", pipeVectorJSON(t, tree.Pipes), pipeVectorJSON(t, *want))
			}
			if want := tc.Expected.Pipeline; want != nil && pipeVectorJSON(t, append([]TugQLPipeStage{}, tree.Pipeline...)) != pipeVectorJSON(t, *want) {
				t.Fatalf("pipeline = %s, want %s", pipeVectorJSON(t, tree.Pipeline), pipeVectorJSON(t, *want))
			}
			if want := tc.Expected.Definitions; want != nil {
				type piped struct {
					Name     string           `json:"name"`
					Pipeline []TugQLPipeStage `json:"pipeline"`
				}
				got := []piped{}
				for _, definition := range tree.Definitions {
					if len(definition.Pipeline) != 0 {
						got = append(got, piped{definition.Name, definition.Pipeline})
					}
				}
				if pipeVectorJSON(t, got) != pipeVectorJSON(t, *want) {
					t.Fatalf("definitions = %s, want %s", pipeVectorJSON(t, got), pipeVectorJSON(t, *want))
				}
			}
			if tc.Expected.Comments != nil {
				var comments []string
				if tree.Comments != nil {
					keys := make([]string, 0, len(tree.Comments.Anchors))
					for key := range tree.Comments.Anchors {
						keys = append(keys, key)
					}
					sort.Strings(keys)
					for _, key := range keys {
						unit := tree.Comments.Anchors[key]
						for _, c := range unit.Leading {
							comments = append(comments, c.Text)
						}
						if unit.Trailing != nil {
							comments = append(comments, unit.Trailing.Text)
						}
					}
					for _, c := range tree.Comments.End {
						comments = append(comments, c.Text)
					}
				}
				if !reflect.DeepEqual(comments, tc.Expected.Comments) {
					t.Fatalf("comments = %#v, want %#v", comments, tc.Expected.Comments)
				}
			}
			if tc.Expected.Print == nil {
				t.Fatal("expected.print is required for a successful case")
			}
			printed, printDiags := PrintTugQL(tree)
			if len(printDiags) != 0 || printed != *tc.Expected.Print {
				t.Fatalf("print = %q %#v, want %q", printed, printDiags, *tc.Expected.Print)
			}
			reparsed, reparseDiags := ParseTugQL(printed)
			if len(reparseDiags) != 0 {
				t.Fatalf("printed text does not re-parse: %#v", reparseDiags)
			}
			reparsed.Tree.Comments, tree.Comments = nil, nil
			if !reflect.DeepEqual(*reparsed.Tree, tree) {
				t.Fatalf("printed text re-parses to a different tree:\n%#v\n%#v", *reparsed.Tree, tree)
			}
			// The canonical text is a fixed point of the formatter.
			formatted, formatDiags := FormatTugQL(reparsed, TugQLFormatOptions{})
			if len(formatDiags) != 0 || formatted != printed && formatted != printed+"\n" {
				t.Fatalf("format = %q %#v, want %q", formatted, formatDiags, printed)
			}
		})
	}
}
