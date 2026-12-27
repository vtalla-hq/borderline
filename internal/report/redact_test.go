package report

import (
	"strings"
	"testing"

	"github.com/vtalla-hq/borderline/internal/model"
)

func TestRedact(t *testing.T) {
	finding := func(field, value string, joined ...string) model.Finding {
		return model.Finding{Field: field, Marker: model.Marker{Value: value}, Evidence: model.Evidence{JoinedWith: joined}}
	}
	postal, phone := finding("postal_code", "H3H 1H6"), finding("phone", "+1-514-555-0142")
	tests := []struct {
		name, excerpt string
		f             model.Finding
		want          string // the match is in [[ ]]
	}{
		{"plain words stay", "the branch near H3H 1H6 is closed", postal, "the branch near [[H3H 1H6]] is closed"},
		{"other spelling", "zip=H3H1H6;", postal, "zip=[[H3H1H6]];"},
		{"phone in brackets", "call (514) 555-0142 now", phone, "call [[(514) 555-0142]] now"},
		{"API key", `"api_key":"sk-abc123def","p":"H3H 1H6"`, postal, `"api_key":"[masked]","p":"[[H3H 1H6]]"`},
		{"password that is a word", `password=hunter&zip=H3H 1H6`, postal, `password=[masked]&zip=[[H3H 1H6]]`},
		{"bearer token", `Authorization: Bearer abcdef H3H 1H6`, postal, `Authorization: Bearer [masked] [[H3H 1H6]]`},
		{"another person's email", `H3H 1H6, bob@real.example`, postal, `[[H3H 1H6]], [masked]`},
		{"card number", `4111 1111 1111 1111 H3H 1H6`, postal, `[masked] [[H3H 1H6]]`},
		{"key cut by the window", `9z H3H 1H6 a7`, postal, `[masked] [[H3H 1H6]] [masked]`},
		{"split value", `{"tail":"3H 1H6"}`, finding("postal_code", "H3H 1H6", "other"), `{"tail":"[[3H 1H6]]"}`},
		{"no value at all", `secret stuff`, postal, "The value does not appear in one piece here, so the text is not shown."},
		{"reordering characters", "a\u202eb H3H 1H6", postal, "a<U+202E>b [[H3H 1H6]]"},
		{"line break", "a\nH3H 1H6", postal, "a<U+000A>[[H3H 1H6]]"},
		{"empty value", "some text", finding("postal_code", ""), "The value does not appear in one piece here, so the text is not shown."},
	}
	for _, tt := range tests {
		var b strings.Builder
		for _, p := range redact(tt.excerpt, tt.f) {
			if p.Match {
				b.WriteString("[[" + p.Text + "]]")
			} else {
				b.WriteString(p.Text)
			}
		}
		if b.String() != tt.want {
			t.Errorf("%s:\ngot  %s\nwant %s", tt.name, b.String(), tt.want)
		}
	}
}

func TestMaskPath(t *testing.T) {
	f := model.Finding{Field: "postal_code", Marker: model.Marker{Value: "H3H 1H6"}}
	for in, want := range map[string]string{
		"/v1/chat/completions":                "/v1/chat/completions",
		"/services/T024BE7LD/B01/8kXqPz4Vabc": "/services/[masked]/B01/[masked]",
		"/zip/H3H1H6/shops":                   "/zip/H3H1H6/shops",
		"/users/bob@real.example":             "/users/[masked]",
		"/" + strings.Repeat("a", 500):        "/" + strings.Repeat("a", 199) + "...",
	} {
		if got := maskPath(in, f); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}
