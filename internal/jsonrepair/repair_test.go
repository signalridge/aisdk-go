package jsonrepair_test

import (
	"encoding/json"
	"testing"

	"github.com/signalridge/aisdk-go/internal/jsonrepair"
)

func TestRepairCases(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "already valid",
			input: `{"a":1,"b":"ok"}`,
			want:  `{"a":1,"b":"ok"}`,
		},
		{
			name:  "markdown json fence with prose",
			input: "Here is the result:\n```json\n{\"title\": \"Go\", \"stars\": 42}\n```\nHope this helps!",
			want:  `{"title": "Go", "stars": 42}`,
		},
		{
			name:  "trailing commas in object and array",
			input: `{"items": [1, 2, 3,], "ok": true,}`,
			want:  `{"items":[1,2,3],"ok":true}`,
		},
		{
			name:  "single quotes and unquoted keys",
			input: `{name: 'Alice', active: True, meta: None, flag: False}`,
			want:  `{"name":"Alice","active":true,"meta":null,"flag":false}`,
		},
		{
			name:  "line and block comments",
			input: "{\n// comment\n\"a\": 1, /* block */ \"b\": 2\n}",
			want:  `{"a":1,"b":2}`,
		},
		{
			name:  "unescaped newline and inner quotes in string",
			input: "{\"text\": \"line1\nline2\", \"quote\": \"say \"hi\" now\"}",
			want:  `{"text":"line1\nline2","quote":"say \"hi\" now"}`,
		},
		{
			name:  "leading zeros normalized",
			input: `{"n": 007}`,
			want:  `{"n":7}`,
		},
		{
			name:  "unicode escape valid",
			input: `{"s":"\u0041"}`,
			want:  `{"s":"\u0041"}`,
		},
		{
			name:  "escaped single quote",
			input: `{'s':'it\'s ok'}`,
			want:  `{"s":"it's ok"}`,
		},
		{
			name:  "invalid escape sequence",
			input: `{"s":"a\xb"}`,
			want:  `{"s":"a\\xb"}`,
		},
		{
			name:  "control chars escaped",
			input: "{\"s\":\"a\tb\rc\x01\"}",
			want:  `{"s":"a\tb\rc\u0001"}`,
		},
		{
			name:  "unquoted identifier value",
			input: `{k: hello}`,
			want:  `{"k":"hello"}`,
		},
		{
			name:  "array extraction after prose",
			input: `Result: [1, 2,]`,
			want:  `[1,2]`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := jsonrepair.Repair(tc.input)
			if err != nil {
				t.Fatalf("Repair(%q) error: %v", tc.input, err)
			}
			if !json.Valid([]byte(got)) {
				t.Fatalf("Repair(%q) returned invalid JSON: %q", tc.input, got)
			}
			if got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}

func TestRepairRejectsTruncatedJSON(t *testing.T) {
	truncated := []struct {
		name  string
		input string
	}{
		{"unclosed object", `{"a":1`},
		{"unclosed string in object", `{"title":"Hello`},
		{"unclosed fence and string", "```json\n{\"title\": \"Hello"},
		{"truncated trailing key", `{"a": 1, "b"`},
		{"truncated trailing colon", `{"a": 1, "b": `},
		{"truncated decimal", `{"x": 12.}`},
		{"truncated exponent", `{"y": 1e+}`},
		{"truncated backslash in string", `{"s": "abc\`},
		{"truncated unicode escape", `{"s": "hi\u00`},
		{"truncated keyword", `{"ok": tr`},
		{"unclosed nested array of objects", `{"authors":[{"name":"Ada"},{"name":"Alan`},
		{"unterminated block comment", `{"a":1 /* unclosed`},
		{"key without value before comma", `{a, b: 2}`},
		{"fence only lang", "```json"},
		{"standalone minus in array", `[-007, 1.5e-2, -]`},
	}
	for _, tc := range truncated {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := jsonrepair.Repair(tc.input); err == nil {
				t.Fatalf("Repair(%q) unexpectedly succeeded with %q; truncated JSON must be rejected", tc.input, got)
			}
		})
	}
}

func TestParsePartialCompletesTruncatedJSON(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "unclosed markdown fence for streaming",
			input: "```json\n{\"title\": \"Hello",
			want:  `{"title":"Hello"}`,
		},
		{
			name:  "truncated trailing key dropped",
			input: `{"a": 1, "b"`,
			want:  `{"a":1}`,
		},
		{
			name:  "truncated trailing colon dropped",
			input: `{"a": 1, "b": `,
			want:  `{"a":1}`,
		},
		{
			name:  "truncated trailing number decimal and exponent",
			input: `{"x": 12., "y": 1e+`,
			want:  `{"x":12,"y":1}`,
		},
		{
			name:  "truncated trailing backslash in string",
			input: `{"s": "abc\`,
			want:  `{"s":"abc"}`,
		},
		{
			name:  "truncated keyword dropped cleanly",
			input: `{"ok": tr`,
			want:  `{}`,
		},
		{
			name:  "nested truncated array of objects",
			input: `{"authors":[{"name":"Ada"},{"name":"Alan`,
			want:  `{"authors":[{"name":"Ada"},{"name":"Alan"}]}`,
		},
		{
			name:  "unicode escape truncated",
			input: `{"s":"hi\u00`,
			want:  `{"s":"hi"}`,
		},
		{
			name:  "unterminated block comment",
			input: `{"a":1 /* unclosed`,
			want:  `{"a":1}`,
		},
		{
			name:  "negative number and trailing minus",
			input: `[-007, 1.5e-2, -]`,
			want:  `[-7,1.5e-2]`,
		},
		{
			name:  "key without value before comma",
			input: `{a, b: 2}`,
			want:  `{"b":2}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := jsonrepair.ParsePartial(tc.input)
			if !ok {
				t.Fatalf("ParsePartial(%q) failed", tc.input)
			}
			if !json.Valid([]byte(got)) {
				t.Fatalf("ParsePartial(%q) returned invalid JSON: %q", tc.input, got)
			}
			if got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}

func TestRepairNoJSON(t *testing.T) {
	if _, err := jsonrepair.Repair("   "); err == nil {
		t.Fatal("expected error for empty input")
	}
}

func TestUnmarshalPartialStreaming(t *testing.T) {
	type Recipe struct {
		Name        string   `json:"name"`
		Ingredients []string `json:"ingredients"`
	}

	chunks := []string{
		`{"na`,
		`{"name": "Pan`,
		`{"name": "Pancakes", "ingredients": ["flou`,
		`{"name": "Pancakes", "ingredients": ["flour", "eggs"]}`,
	}

	var last *Recipe
	for _, c := range chunks {
		p, ok := jsonrepair.UnmarshalPartial[Recipe](c)
		if !ok {
			t.Fatalf("expected partial parse for %q", c)
		}
		last = p
	}
	if last.Name != "Pancakes" || len(last.Ingredients) != 2 || last.Ingredients[1] != "eggs" {
		t.Fatalf("unexpected final partial: %+v", last)
	}
	if _, ok := jsonrepair.UnmarshalPartial[Recipe]("   "); ok {
		t.Error("expected false for blank input")
	}
}

func TestRepairKeepsFencesInsideStrings(t *testing.T) {
	cases := []struct {
		name, input, want string
	}{
		{
			name:  "valid json with fence in string",
			input: "{\"answer\":\"Use:\\n```go\\nfmt.Println(1)\\n```\\ndone\",\"title\":\"x\"}",
			want:  "{\"answer\":\"Use:\\n```go\\nfmt.Println(1)\\n```\\ndone\",\"title\":\"x\"}",
		},
		{
			name:  "broken json with fence in string",
			input: "{\"answer\":\"a ```b``` c\",\"t\":1,}",
			want:  "{\"answer\":\"a ```b``` c\",\"t\":1}",
		},
		{
			name:  "fenced payload whose string contains a fence",
			input: "Result:\n```json\n{\"a\":\"x ``` y\"}\n```\nbye",
			want:  "{\"a\":\"x ``` y\"}",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := jsonrepair.Repair(tc.input)
			if err != nil {
				t.Fatalf("Repair error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestParsePartialEveryPrefixWithFenceInString(t *testing.T) {
	full := "{\"answer\":\"Use:\\n```go\\nfmt.Println(1)\\n```\\ndone\",\"title\":\"x\"}"
	for i := len(`{"answer":"Use:\n`) + 3; i <= len(full); i++ {
		out, ok := jsonrepair.ParsePartial(full[:i])
		if !ok {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(out), &m); err != nil {
			t.Fatalf("prefix %d: %q is not an object: %v", i, out, err)
		}
		if _, has := m["answer"]; !has {
			t.Fatalf("prefix %d: lost answer: %q", i, out)
		}
	}
}

func FuzzRepair(f *testing.F) {
	seeds := []string{
		`{"a":1}`,
		"```json\n{\"a\":1}\n```",
		"{\"a\":\"```go\\nx\\n```\"}",
		"Here:\n```\n[1,2,]\n```",
		`{'a': 'b', c: 1}`,
		`{"a":`,
		"```",
		"",
		`[NaN, Infinity]`,
		"{\"a\":\"x ``` y\",}",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out, err := jsonrepair.Repair(in)
		if err == nil && !json.Valid([]byte(out)) {
			t.Fatalf("Repair(%q) returned invalid JSON %q", in, out)
		}
		if p, ok := jsonrepair.ParsePartial(in); ok && !json.Valid([]byte(p)) {
			t.Fatalf("ParsePartial(%q) returned invalid JSON %q", in, p)
		}
		// Valid input must pass through semantically unchanged.
		if json.Valid([]byte(in)) {
			if err != nil {
				t.Fatalf("valid input %q rejected: %v", in, err)
			}
		}
	})
}
