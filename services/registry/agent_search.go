// agent_search.go — tokenised AND-across-tokens matching for /v1/agents?q=.
//
// A single-ILIKE-on-the-whole-phrase search only ever matched a literal
// substring, so multi-word queries like "uplifting music" returned nothing
// (no agent's name/description contains that exact phrase) even though a
// plain-English reading clearly wants the music agent. A prior attempt fixed
// this by OR-ing tokens together, but that was dropped (commit c16db79): OR
// makes a query match on ANY single word, which floods discover results and
// starves the unmet-demand signal (T21/T23) that depends on genuinely
// unserved queries coming back empty. AND-across-tokens keeps the fix without
// the flooding: every remaining token (after a small stopword strip) must hit
// name-or-description on the SAME agent row, so "quantum basket weaving"
// still matches nothing while "uplifting music" matches an agent whose
// name/description contains both words somewhere.
package main

import "strings"

// searchStopwords are filler words that carry no matching signal on their own
// and would otherwise force a spurious AND-term (or, worse, accidentally
// substring-match almost everything — "me" is inside "someone", "message",
// etc.). Deliberately small: this is plain-SQL tokenisation, not NLP.
var searchStopwords = map[string]struct{}{
	"a": {}, "an": {}, "the": {}, "to": {}, "of": {}, "in": {}, "on": {},
	"for": {}, "with": {}, "and": {}, "or": {}, "me": {}, "my": {}, "i": {},
	"is": {}, "are": {}, "do": {}, "does": {}, "please": {}, "some": {},
	"that": {}, "this": {}, "it": {}, "be": {}, "you": {}, "your": {},
}

// searchTokens lowercases q, splits on whitespace, and drops stopwords +
// blanks. A single-word query survives unchanged (its one token is never a
// stopword-only phrase in practice, and even if it were, one token is
// harmless: today's single-word behaviour is unaffected either way).
func searchTokens(q string) []string {
	fields := strings.Fields(strings.ToLower(q))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if _, stop := searchStopwords[f]; stop {
			continue
		}
		out = append(out, f)
	}
	return out
}

// agentSearchClause builds the "(a.name ILIKE $n OR a.description ILIKE $n)
// AND (...)" fragment for every token in q, appending each token's "%tok%"
// pattern to args (whose current length determines the next placeholder
// number — SQL is parameterised, so this is safe against injection: only the
// VALUES are user-controlled, never the query text).
//
// Callers already special-case a genuinely blank q before ever reaching this
// function, so an empty token set here means the caller passed a non-blank
// query that was entirely stopwords (e.g. "the a of"). That's a query with no
// matching signal at all, not a wildcard: returning "TRUE" would match every
// agent in the collective, both flooding the /v1/agents?q= admin-console
// listing and wrongly reporting the discover query as "served" to the
// demand-signal pipeline (T21/T23 depend on a genuinely unmatched query
// coming back empty). Returning the unsatisfiable "FALSE" clause instead
// correctly reports "no agents match" with zero bound args.
func agentSearchClause(q string, args []any) (string, []any) {
	tokens := searchTokens(q)
	if len(tokens) == 0 {
		return "FALSE", args
	}
	clauses := make([]string, 0, len(tokens))
	for _, t := range tokens {
		args = append(args, "%"+t+"%")
		n := len(args)
		clauses = append(clauses, sqlPlaceholderPair(n))
	}
	return strings.Join(clauses, " AND "), args
}

// sqlPlaceholderPair renders "(a.name ILIKE $n OR a.description ILIKE $n)"
// for a single token's placeholder position n.
func sqlPlaceholderPair(n int) string {
	ph := "$" + itoa(n)
	return "(a.name ILIKE " + ph + " OR a.description ILIKE " + ph + ")"
}
