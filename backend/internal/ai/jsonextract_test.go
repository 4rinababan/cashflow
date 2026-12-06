package ai

import (
	"encoding/json"
	"testing"
)

func TestExtractJSON(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain", `{"a":1}`, `{"a":1}`},
		{"fenced", "```json\n{\"a\":1}\n```", `{"a":1}`},
		{"prose around", `Here: {"a":{"b":2}} done`, `{"a":{"b":2}}`},
		{"no object trimmed", "  hello  ", "hello"},
		{"only open brace", "{ oops", "{ oops"},
		// The production failure: "invalid character '*'".
		{"markdown bold keys", `{**"merchant"**: "Toko A", "total_idr": 35000}`, `{"merchant": "Toko A", "total_idr": 35000}`},
		{"markdown inside strings kept", `{"note": "**bold** a_b ` + "`x`" + `"}`, `{"note": "**bold** a_b ` + "`x`" + `"}`},
		{"escaped quote in string", `{"a": "say \"hi\" *x*"}`, `{"a": "say \"hi\" *x*"}`},
		{"brace in string", `{"a": "}{"} tail }`, `{"a": "}{"}`},
		{"two objects keeps first", `{"a":1} {"b":2}`, `{"a":1}`},
		{"trailing prose with brace", `{"a":1} see {note}`, `{"a":1}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ExtractJSON(c.in); got != c.want {
				t.Fatalf("got %q want %q", got, c.want)
			}
		})
	}
}

func TestExtractJSON_MarkdownWrappedReplyParses(t *testing.T) {
	in := "Berikut hasilnya:\n```json\n{\n  **\"merchant\"**: \"Indomaret\",\n  \"total_idr\": 35000,\n  \"line_items\": []\n}\n```\nSemoga membantu {:}"
	var v struct {
		Merchant string `json:"merchant"`
		Total    int64  `json:"total_idr"`
	}
	if err := json.Unmarshal([]byte(ExtractJSON(in)), &v); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if v.Merchant != "Indomaret" || v.Total != 35000 {
		t.Fatalf("got %+v", v)
	}
}

func TestExtractJSON_TruncatedStillFails(t *testing.T) {
	var v map[string]any
	if err := json.Unmarshal([]byte(ExtractJSON(`{"a": 1, "b": "cut`)), &v); err == nil {
		t.Fatal("truncated object must not parse")
	}
}
