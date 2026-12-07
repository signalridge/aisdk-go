package jsonrepair

import "encoding/json"

// ParsePartial repairs an incomplete/streaming JSON fragment into valid JSON.
// Returns ("", false) if the input does not yet contain a parseable JSON value.
func ParsePartial(input string) (string, bool) {
	repaired, err := repair(input, true)
	if err != nil {
		return "", false
	}
	return repaired, true
}

// UnmarshalPartial repairs an incomplete/streaming JSON fragment and unmarshals
// it into a newly allocated *T. Returns (nil, false) if not yet decodable.
func UnmarshalPartial[T any](input string) (*T, bool) {
	repaired, ok := ParsePartial(input)
	if !ok {
		return nil, false
	}
	var out T
	if err := json.Unmarshal([]byte(repaired), &out); err != nil {
		return nil, false
	}
	return &out, true
}
