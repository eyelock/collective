// diffview.go — word-level diff highlighting for the Concierge diff card
// (#575 follow-up to ADR-0171). Reusable beyond the concierge: diffTokens is
// a plain string-token diff; the two render functions turn a token stream
// into safe, highlighted HTML for either a markdown field (bio) or a plain
// list field (skills). Nothing here is Concierge-specific — buildDiffCardField
// is the one seam that ties it to conciergeDiffCardField's shape.
//
// No word-diff library is vendored anywhere in this monorepo (sergi/go-diff
// and pmezard/go-difflib only appear as testify's transitive deps, unused
// directly) — hand-rolled here rather than adding a new dependency: bios are
// short, so the O(n*m) LCS table is trivially fast.
package main

import (
	"fmt"
	"html/template"
	"regexp"
	"strings"
)

type diffOp int

const (
	opEqual diffOp = iota
	opDelete
	opInsert
)

type diffToken struct {
	Op   diffOp
	Text string
}

// diffTokens computes a classic LCS-based diff over two token slices. Runs
// of unmatched leading `from` tokens are emitted as deletes, unmatched
// trailing `to` tokens as inserts, matched tokens as equal — standard diff
// shape, not a novel algorithm.
func diffTokens(from, to []string) []diffToken {
	n, m := len(from), len(to)
	// lcs[i][j] = length of the LCS of from[i:] and to[j:].
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if from[i] == to[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}

	tokens := make([]diffToken, 0, n+m)
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case from[i] == to[j]:
			tokens = append(tokens, diffToken{Op: opEqual, Text: from[i]})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			tokens = append(tokens, diffToken{Op: opDelete, Text: from[i]})
			i++
		default:
			tokens = append(tokens, diffToken{Op: opInsert, Text: to[j]})
			j++
		}
	}
	for ; i < n; i++ {
		tokens = append(tokens, diffToken{Op: opDelete, Text: from[i]})
	}
	for ; j < m; j++ {
		tokens = append(tokens, diffToken{Op: opInsert, Text: to[j]})
	}
	return tokens
}

// wordOrSpace splits on runs of non-whitespace vs whitespace, keeping both as
// tokens — so an unchanged string reconstructs byte-for-byte and a markdown
// paragraph/list structure (which depends on exact newline runs) survives the
// tokenize→diff→rejoin round trip.
var wordOrSpace = regexp.MustCompile(`\S+|\s+`)

// tokenizeWords tokenizes prose/markdown text for word-level diffing.
func tokenizeWords(s string) []string {
	return wordOrSpace.FindAllString(s, -1)
}

// tokenizeListItems tokenizes a list-valued field (e.g. skills) one item per
// token — diffed at the item level, not the word level, since splitting a
// tag like "postgres" into words makes no sense.
func tokenizeListItems(items []string) []string {
	out := make([]string, len(items))
	copy(out, items)
	return out
}

// filterTokens returns only the tokens whose Op matches keep, e.g. building
// the side-by-side "From" column (opEqual + opDelete, opInsert dropped) or
// "To" column (opEqual + opInsert, opDelete dropped) from one shared diff.
func filterTokens(tokens []diffToken, keep ...diffOp) []diffToken {
	keepSet := make(map[diffOp]bool, len(keep))
	for _, op := range keep {
		keepSet[op] = true
	}
	out := make([]diffToken, 0, len(tokens))
	for _, t := range tokens {
		if keepSet[t.Op] {
			out = append(out, t)
		}
	}
	return out
}

// Sentinel markers used to protect diff-highlight boundaries through a
// markdown render. These are Unicode Private-Use-Area code points — never
// real HTML, so goldmark's default (safe, non-unsafe) renderer passes them
// through as ordinary text, exactly like any other character, instead of
// stripping them the way it would strip a literal <mark> tag in the source.
const (
	sentinelDelStart = ""
	sentinelDelEnd   = ""
	sentinelAddStart = ""
	sentinelAddEnd   = ""
)

// sentinelReplacer swaps the sentinel markers for the real highlight tags
// AFTER markdown rendering — a literal substitution of our own static tag
// strings, never anything user-controlled, so this step introduces no
// injection risk regardless of what the diffed text itself contains.
//
// Known limitation: if a diff run straddles a markdown block boundary (e.g.
// an entire deleted paragraph), the resulting <mark> open/close can end up
// split across the two rendered blocks. Browsers tolerate this (they
// auto-close inline elements at a block boundary) — it degrades to a
// slightly-off highlight, never broken or unsafe markup.
var sentinelReplacer = strings.NewReplacer(
	sentinelDelStart, `<mark class="diff-del">`,
	sentinelDelEnd, `</mark>`,
	sentinelAddStart, `<mark class="diff-add">`,
	sentinelAddEnd, `</mark>`,
)

// annotate rebuilds text from tokens, wrapping consecutive delete/insert runs
// in the sentinel pair for their op. Equal tokens are emitted plain.
func annotate(tokens []diffToken) string {
	var b strings.Builder
	open := opEqual // which run (if any) is currently open
	closeRun := func() {
		switch open {
		case opDelete:
			b.WriteString(sentinelDelEnd)
		case opInsert:
			b.WriteString(sentinelAddEnd)
		}
	}
	for _, t := range tokens {
		if t.Op != open {
			closeRun()
			switch t.Op {
			case opDelete:
				b.WriteString(sentinelDelStart)
			case opInsert:
				b.WriteString(sentinelAddStart)
			}
			open = t.Op
		}
		b.WriteString(t.Text)
	}
	closeRun()
	return b.String()
}

// renderMarkdownDiff renders a token stream as markdown, with delete/insert
// runs highlighted, via the sentinel-protect-then-restore technique
// documented above. Uses the same safe goldmark instance as the ordinary
// "markdown" template func (renderMarkdownSafe) — no looser escaping here.
func renderMarkdownDiff(tokens []diffToken) template.HTML {
	rendered := renderMarkdownSafe(annotate(tokens))
	return template.HTML(sentinelReplacer.Replace(rendered)) //nolint:gosec // sentinelReplacer only ever inserts our own static tag strings
}

// renderPlainDiff renders a token stream as escaped plain text, with
// delete/insert runs highlighted directly (no markdown parse to survive, so
// no sentinel round trip is needed).
func renderPlainDiff(tokens []diffToken) template.HTML {
	var b strings.Builder
	open := opEqual
	closeRun := func() {
		if open != opEqual {
			b.WriteString(`</mark>`)
		}
	}
	for _, t := range tokens {
		if t.Op != open {
			closeRun()
			switch t.Op {
			case opDelete:
				b.WriteString(`<mark class="diff-del">`)
			case opInsert:
				b.WriteString(`<mark class="diff-add">`)
			}
			open = t.Op
		}
		b.WriteString(template.HTMLEscapeString(t.Text))
	}
	closeRun()
	return template.HTML(b.String()) //nolint:gosec // every byte is either our own static tag or template.HTMLEscapeString output
}

// buildDiffCardField turns one raw {name, from, to} field (as parsed off the
// concierge's diff_card envelope) into the precomputed-HTML shape the
// diff_view partial renders. Dispatches on the runtime type of from/to:
// strings get word-level markdown diffing (bio); string lists get item-level
// plain diffing (skills); anything else falls back to a safe, unhighlighted
// plain rendering so an unforeseen field type degrades gracefully instead of
// panicking.
func buildDiffCardField(name string, from, to any) conciergeDiffCardField {
	fromStr, fromIsStr := from.(string)
	toStr, toIsStr := to.(string)
	if fromIsStr || toIsStr {
		tokens := diffTokens(tokenizeWords(fromStr), tokenizeWords(toStr))
		return conciergeDiffCardField{
			Name:       name,
			InlineHTML: renderMarkdownDiff(tokens),
			FromHTML:   renderMarkdownDiff(filterTokens(tokens, opEqual, opDelete)),
			ToHTML:     renderMarkdownDiff(filterTokens(tokens, opEqual, opInsert)),
		}
	}

	fromList, fromIsList := asStringList(from)
	toList, toIsList := asStringList(to)
	if fromIsList || toIsList {
		tokens := diffTokens(tokenizeListItems(fromList), tokenizeListItems(toList))
		return conciergeDiffCardField{
			Name:       name,
			InlineHTML: renderPlainDiff(tokens),
			FromHTML:   renderPlainDiff(filterTokens(tokens, opEqual, opDelete)),
			ToHTML:     renderPlainDiff(filterTokens(tokens, opEqual, opInsert)),
		}
	}

	// Unforeseen field shape — no highlighting, just a safe plain rendering
	// of whatever was there, so the card never panics or silently drops data.
	plainFrom := template.HTML(template.HTMLEscapeString(fmt.Sprint(from))) //nolint:gosec // HTMLEscapeString output only
	plainTo := template.HTML(template.HTMLEscapeString(fmt.Sprint(to)))     //nolint:gosec // HTMLEscapeString output only
	return conciergeDiffCardField{
		Name:       name,
		InlineHTML: plainTo,
		FromHTML:   plainFrom,
		ToHTML:     plainTo,
	}
}

// asStringList normalizes a []string or a JSON-decoded []any of strings (the
// shape `any` values arrive in after json.Unmarshal) into a []string, or
// reports false for anything else (including nil, which is a valid "field
// absent" case, not a list).
func asStringList(v any) ([]string, bool) {
	switch vv := v.(type) {
	case []string:
		return vv, true
	case []any:
		out := make([]string, 0, len(vv))
		for _, item := range vv {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	default:
		return nil, false
	}
}
