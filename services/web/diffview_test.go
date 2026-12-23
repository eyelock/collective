package main

import (
	"strings"
	"testing"
)

func tokenText(tokens []diffToken) string {
	var b strings.Builder
	for _, t := range tokens {
		b.WriteString(t.Text)
	}
	return b.String()
}

func TestDiffTokens(t *testing.T) {
	t.Run("no change", func(t *testing.T) {
		tokens := diffTokens([]string{"a", "b", "c"}, []string{"a", "b", "c"})
		for _, tok := range tokens {
			if tok.Op != opEqual {
				t.Fatalf("want all opEqual, got %+v", tokens)
			}
		}
		if got := tokenText(tokens); got != "abc" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("pure insert", func(t *testing.T) {
		tokens := diffTokens([]string{}, []string{"a", "b"})
		if len(tokens) != 2 || tokens[0].Op != opInsert || tokens[1].Op != opInsert {
			t.Fatalf("want two inserts, got %+v", tokens)
		}
	})

	t.Run("pure delete", func(t *testing.T) {
		tokens := diffTokens([]string{"a", "b"}, []string{})
		if len(tokens) != 2 || tokens[0].Op != opDelete || tokens[1].Op != opDelete {
			t.Fatalf("want two deletes, got %+v", tokens)
		}
	})

	t.Run("replace in the middle", func(t *testing.T) {
		tokens := diffTokens([]string{"the", "cat", "sat"}, []string{"the", "dog", "sat"})
		var ops []diffOp
		for _, tok := range tokens {
			ops = append(ops, tok.Op)
		}
		want := []diffOp{opEqual, opDelete, opInsert, opEqual}
		if len(ops) != len(want) {
			t.Fatalf("want %d tokens, got %d: %+v", len(want), len(ops), tokens)
		}
		for i := range want {
			if ops[i] != want[i] {
				t.Errorf("op[%d]: want %v got %v (%+v)", i, want[i], ops[i], tokens)
			}
		}
	})

	t.Run("empty both", func(t *testing.T) {
		if tokens := diffTokens(nil, nil); len(tokens) != 0 {
			t.Errorf("want no tokens, got %+v", tokens)
		}
	})
}

func TestTokenizeWords(t *testing.T) {
	s := "He likes dolphins"
	tokens := tokenizeWords(s)
	if strings.Join(tokens, "") != s {
		t.Errorf("round trip must be byte-for-byte: got %q from %+v", strings.Join(tokens, ""), tokens)
	}
	if len(tokens) != 5 { // "He" " " "likes" " " "dolphins"
		t.Errorf("want 5 tokens (words+whitespace), got %d: %+v", len(tokens), tokens)
	}
}

func TestRenderMarkdownDiff(t *testing.T) {
	t.Run("highlights the changed word only", func(t *testing.T) {
		tokens := diffTokens(tokenizeWords("He likes dolphins"), tokenizeWords("He likes elephants"))
		out := string(renderMarkdownDiff(tokens))
		if !strings.Contains(out, `<mark class="diff-del">dolphins</mark>`) {
			t.Errorf("expected dolphins marked as deleted, got: %s", out)
		}
		if !strings.Contains(out, `<mark class="diff-add">elephants</mark>`) {
			t.Errorf("expected elephants marked as added, got: %s", out)
		}
		if strings.Contains(out, "He likes") && strings.Contains(out, `<mark`) {
			// sanity: unchanged words shouldn't be wrapped
			if strings.Contains(out, `<mark class="diff-del">He`) || strings.Contains(out, `<mark class="diff-add">He`) {
				t.Errorf("unchanged word 'He' should not be highlighted, got: %s", out)
			}
		}
	})

	t.Run("sentinels never leak into output", func(t *testing.T) {
		tokens := diffTokens(tokenizeWords("**bold** old"), tokenizeWords("**bold** new"))
		out := string(renderMarkdownDiff(tokens))
		for _, sentinel := range []string{sentinelDelStart, sentinelDelEnd, sentinelAddStart, sentinelAddEnd} {
			if strings.Contains(out, sentinel) {
				t.Errorf("sentinel %q leaked into rendered output: %s", sentinel, out)
			}
		}
	})

	t.Run("from-view drops inserts, to-view drops deletes", func(t *testing.T) {
		tokens := diffTokens(tokenizeWords("old text"), tokenizeWords("new text"))
		fromOut := string(renderMarkdownDiff(filterTokens(tokens, opEqual, opDelete)))
		toOut := string(renderMarkdownDiff(filterTokens(tokens, opEqual, opInsert)))
		if !strings.Contains(fromOut, "old") || strings.Contains(fromOut, "new") {
			t.Errorf("from-view should contain only 'old', got: %s", fromOut)
		}
		if !strings.Contains(toOut, "new") || strings.Contains(toOut, "old") {
			t.Errorf("to-view should contain only 'new', got: %s", toOut)
		}
	})
}

func TestRenderPlainDiff(t *testing.T) {
	tokens := diffTokens(
		tokenizeListItems([]string{"go", "postgres"}),
		tokenizeListItems([]string{"go", "kubernetes"}),
	)
	out := string(renderPlainDiff(tokens))
	if !strings.Contains(out, `<mark class="diff-del">postgres</mark>`) {
		t.Errorf("expected postgres marked as deleted, got: %s", out)
	}
	if !strings.Contains(out, `<mark class="diff-add">kubernetes</mark>`) {
		t.Errorf("expected kubernetes marked as added, got: %s", out)
	}
}

func TestBuildDiffCardField(t *testing.T) {
	t.Run("string fields get markdown word diffing", func(t *testing.T) {
		f := buildDiffCardField("bio", "He likes dolphins", "He likes elephants")
		if !strings.Contains(string(f.InlineHTML), `diff-del">dolphins`) {
			t.Errorf("InlineHTML missing del highlight: %s", f.InlineHTML)
		}
		if !strings.Contains(string(f.InlineHTML), `diff-add">elephants`) {
			t.Errorf("InlineHTML missing add highlight: %s", f.InlineHTML)
		}
	})

	t.Run("list fields get item-level plain diffing", func(t *testing.T) {
		f := buildDiffCardField("skills", []any{"go", "postgres"}, []any{"go", "kubernetes"})
		if !strings.Contains(string(f.FromHTML), "postgres") || strings.Contains(string(f.FromHTML), "kubernetes") {
			t.Errorf("FromHTML wrong: %s", f.FromHTML)
		}
		if !strings.Contains(string(f.ToHTML), "kubernetes") || strings.Contains(string(f.ToHTML), "postgres") {
			t.Errorf("ToHTML wrong: %s", f.ToHTML)
		}
	})

	t.Run("unforeseen field type degrades to plain, never panics", func(t *testing.T) {
		f := buildDiffCardField("weird", 42, 43)
		if string(f.ToHTML) != "43" {
			t.Errorf("want plain fallback rendering, got: %s", f.ToHTML)
		}
	})
}
