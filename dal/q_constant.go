package dal

import (
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var _ Expression = Constant{}
var _ Expression = (*Constant)(nil)

// Constant is an expression that holds one literal value.
type Constant struct {
	Value any `json:"value"`
}

// Equal reports whether v and b hold the same value.
func (v Constant) Equal(b Constant) bool {
	return v.Value == b.Value
}

// String returns string representation of a Constant
func (v Constant) String() string {
	switch v.Value.(type) {
	case int:
		return strconv.Itoa(v.Value.(int))
	case string:
		return quoteString(v.Value.(string))
	default:
		s, _ := json.Marshal(v.Value, jsonv1.DefaultOptionsV1())
		return string(s)
	}
}

// quoteString renders a string literal with single quotes, doubling any
// embedded single quote so the text is a valid SQL string literal even when
// the value came from a caller or a policy variable.
func quoteString(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// NewConstant returns a Constant for v.
// A Constant argument is returned unchanged. Nil, bool, string, numeric
// values, and time.Time are stored as the value; any other type panics.
func NewConstant(v any) Constant {
	switch v := v.(type) {
	case
		nil,
		bool,
		string,
		float32, float64,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		time.Time:
		return Constant{Value: v}
	case Constant:
		return v
	default:
		panic(fmt.Errorf("unsupported type %T", v))
	}
}
