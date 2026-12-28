package jira

import "testing"

func TestWikiToMarkdown(t *testing.T) {
	names := map[string]string{"a:1": "Sam Lee", "a:2": "<b>*Kim*</b>"}
	for _, tc := range []struct{ name, in, want string }{
		{"emphasis", "*bold* _it_ -gone-", "**bold** *it* ~~gone~~"},
		{"not emphasis", "a - b - c, 2*3*4, snake_case_name, -1", `a - b - c, 2\*3\*4, snake_case_name, -1`},
		{"line breaks", "one\ntwo\\\\three\n\nfour", "one  \ntwo  \nthree\n\nfour"},
		{"headings and rule", "h2. Title\n----\nbq. said", "## Title\n\n---\n\n> said"},
		{"quote", "before\n{quote}\n*a*\nb\n{quote}\nafter", "before\n\n> **a**  \n> b\n\nafter"},
		{"nested lists", "# one\n## two\n#* dot\n# three", "1. one\n   1. two\n   - dot\n1. three"},
		{"links", "[the docs|https://e.example/a_b] [https://e.example/x] see https://e.example/y.",
			"[the docs](<https://e.example/a_b>) <https://e.example/x> see <https://e.example/y>."},
		{"bracketed address", "see https://e.example/Foo_(bar) (or https://e.example/a_(b)). (https://e.example/c)",
			"see <https://e.example/Foo_(bar)> (or <https://e.example/a_(b)>). (<https://e.example/c>)"},
		{"arrows and dashes", "line -> x --- y, -gone-", "line -> x --- y, ~~gone~~"},
		{"left arrow", "a -b <- c", `a -b \<- c`},
		{"mail link", "[write|mailto:a@e.example]", "[write](<mailto:a@e.example>)"},
		{"unsafe link stays text", "[x|javascript:alert(1)]", `\[x|javascript:alert(1)\]`},
		{"raw HTML stays text", "<script>x</script> &lt;", `\<script>x\</script> \&lt;`},
		{"markdown stays text", "![i](u) `c`\n# x", "!\\[i\\](u) \\`c\\`\n\n1. x"},
		{"line starts stay text", "> q\n1. n\n+ p", "\\> q  \n1\\. n  \n\\+ p"},
		{"monospace", "run {{a_b *c* \\{x\\}}} now", "run `a_b *c* {x}` now"},
		{"code block", "x\n{code:go}\n*a* <b>\n{code}\ny", "x\n\n```go\n*a* <b>\n```\n\ny"},
		{"noformat holding a fence", "{noformat}```{noformat}", "````\n```\n````"},
		{"colour", "{color:#ff0000}red{color}", "red"},
		{"mentions", "[~accountid:a:1] [~accountid:a:9] [~jsmith] [Sam|~accountid:a:1]",
			"@Sam Lee @unknown Jira user @unknown Jira user @Sam Lee"},
		{"mention name is text", "[~accountid:a:2]", `@\<b>\*Kim\*\</b>`},
		{"mention in code", "{{[~accountid:a:9]}}\n{code}\n[~accountid:a:1]\n{code}",
			"`@unknown Jira user`\n\n```\n@Sam Lee\n```"},
	} {
		if got := wikiToMarkdown(tc.in, names); got != tc.want {
			t.Errorf("%s: wikiToMarkdown(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestExtractText_DocumentFormatShowsNoAccountID(t *testing.T) {
	body := map[string]any{"type": "doc", "content": []any{
		map[string]any{"type": "paragraph", "content": []any{
			map[string]any{"type": "text", "text": "ask <b> "},
			map[string]any{"type": "mention", "attrs": map[string]any{"id": "a:1", "text": "@Sam Lee"}},
			map[string]any{"type": "mention", "attrs": map[string]any{"id": "a:9"}},
		}},
	}}
	if got, want := extractText(body, nil), `ask \<b> @Sam Lee@unknown Jira user`; got != want {
		t.Errorf("extractText = %q, want %q", got, want)
	}
}
