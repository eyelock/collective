package jira

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Jira sends a comment body in its wiki markup, and the task shows bodies as
// Markdown, so bodies are converted on the way in. Text that is not markup is
// escaped, so it reads as typed and can never become HTML or a link.

// unknownMention stands for a mentioned person the delivery does not name. An
// account id is never shown.
const unknownMention = "unknown Jira user"

// maxSpan bounds how far the end of an inline span is looked for, so that a
// body full of unclosed openers is still converted quickly.
const maxSpan = 1000

var (
	wikiMention = regexp.MustCompile(`\[(?:[^\[\]|\n]*\|)?~([^\[\]\n]+)\]`)
	wikiMarker  = regexp.MustCompile("\x00([0-9]+)\x00")
	wikiList    = regexp.MustCompile(`^\s*([*#]+|-)[ \t]+(.*)$`)
	wikiHeading = regexp.MustCompile(`^\s*h([1-6])\.\s*(.*)$`)
	wikiQuote   = regexp.MustCompile(`^\s*bq\.\s*(.*)$`)
	wikiFence   = regexp.MustCompile(`\{(code|noformat)(?::([^}\n]*))?\}`)
	wikiStyle   = regexp.MustCompile(`^\{(?:color|panel)(?::[^}\n]*)?\}`)
	fenceLang   = regexp.MustCompile(`^[A-Za-z0-9+#-]+$`)
	orderedLike = regexp.MustCompile(`^([0-9]+)([.)])`)
	wikiMono    = regexp.MustCompile(`^\{\{((?:\\.|[^\\])+?)\}\}`)
	entityLike  = regexp.MustCompile(`&(#?[A-Za-z0-9]+;)`)
)

// Markdown returns a wiki markup body with no mentions as a delivery of it
// reads.
func Markdown(body string) string { return wikiToMarkdown(body, nil) }

// wikiToMarkdown converts Jira wiki markup to Markdown. names maps account ids
// to display names, for mentions.
func wikiToMarkdown(body string, names map[string]string) string {
	body = strings.ReplaceAll(body, "\x00", "")
	body = strings.ReplaceAll(body, "\r\n", "\n")

	// Mentions are set aside first, so that no later step, code included, can
	// carry an account id through.
	var mentioned []string
	body = wikiMention.ReplaceAllStringFunc(body, func(m string) string {
		id := strings.TrimPrefix(wikiMention.FindStringSubmatch(m)[1], "accountid:")
		name := strings.Join(strings.Fields(names[id]), " ")
		if name == "" {
			name = unknownMention
		}
		mentioned = append(mentioned, name)
		return "\x00" + strconv.Itoa(len(mentioned)-1) + "\x00"
	})
	restore := func(s string, escape bool) string {
		return wikiMarker.ReplaceAllStringFunc(s, func(m string) string {
			i, _ := strconv.Atoi(strings.Trim(m, "\x00"))
			if escape {
				return "@" + escapeMarkdown(mentioned[i])
			}
			return "@" + mentioned[i]
		})
	}

	var blocks []string
	rest := body
	for {
		open := wikiFence.FindStringSubmatchIndex(rest)
		if open == nil {
			break
		}
		closing := "{" + rest[open[2]:open[3]] + "}"
		length := strings.Index(rest[open[1]:], closing)
		if length < 0 {
			break
		}
		lang := ""
		if open[4] >= 0 {
			if l := strings.SplitN(rest[open[4]:open[5]], "|", 2)[0]; fenceLang.MatchString(l) {
				lang = l
			}
		}
		code := strings.Trim(restore(rest[open[1]:open[1]+length], false), "\n")
		fence := strings.Repeat("`", max(3, longestRun(code, '`')+1))
		blocks = append(blocks, restore(wikiBlocks(rest[:open[0]]), true),
			fence+lang+"\n"+code+"\n"+fence)
		rest = rest[open[1]+length+len(closing):]
	}
	blocks = append(blocks, restore(wikiBlocks(rest), true))
	return joinBlocks(blocks)
}

func joinBlocks(blocks []string) string {
	kept := blocks[:0]
	for _, b := range blocks {
		if b != "" {
			kept = append(kept, b)
		}
	}
	return strings.Join(kept, "\n\n")
}

// wikiBlocks converts markup that holds no code block.
func wikiBlocks(body string) string {
	var (
		blocks, para, list, quote []string
		markers                   []int // width of each open list marker
		quoting                   bool
	)
	flush := func() {
		// Jira keeps line breaks; two trailing spaces keep them in Markdown.
		blocks = append(blocks, strings.Join(para, "  \n"), strings.Join(list, "\n"))
		para, list, markers = nil, nil, nil
	}
	endQuote := func() {
		if q := wikiBlocks(strings.Join(quote, "\n")); q != "" {
			blocks = append(blocks, "> "+strings.ReplaceAll(q, "\n", "\n> "))
		}
		quote = nil
	}
	for _, line := range strings.Split(body, "\n") {
		if before, after, found := strings.Cut(line, "{quote}"); found {
			// {quote} opens and closes, on its own line or around text.
			for {
				if quoting {
					quote = append(quote, before)
					endQuote()
				} else {
					para = append(para, inlineLine(before)...)
					flush()
				}
				quoting = !quoting
				line = after
				if before, after, found = strings.Cut(line, "{quote}"); !found {
					break
				}
			}
		}
		if quoting {
			quote = append(quote, line)
			continue
		}
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			flush()
		case trimmed == "----":
			flush()
			blocks = append(blocks, "---")
		case wikiHeading.MatchString(line):
			m := wikiHeading.FindStringSubmatch(line)
			flush()
			level, _ := strconv.Atoi(m[1])
			blocks = append(blocks, strings.Repeat("#", level)+" "+wikiInline(m[2]))
		case wikiQuote.MatchString(line):
			flush()
			blocks = append(blocks, "> "+wikiInline(wikiQuote.FindStringSubmatch(line)[1]))
		case wikiList.MatchString(line):
			m := wikiList.FindStringSubmatch(line)
			if len(para) > 0 {
				flush()
			}
			depth := min(len(m[1]), len(markers)+1)
			marker := "- "
			if strings.HasSuffix(m[1], "#") {
				marker = "1. "
			}
			markers = append(markers[:depth-1], len(marker))
			indent := 0
			for _, w := range markers[:depth-1] {
				indent += w
			}
			list = append(list, strings.Repeat(" ", indent)+marker+wikiInline(m[2]))
		default:
			if len(list) > 0 {
				flush()
			}
			para = append(para, inlineLine(line)...)
		}
	}
	if quoting {
		endQuote()
	}
	flush()
	return joinBlocks(blocks)
}

// inlineLine converts one line of a paragraph, which `\\` may break into more.
func inlineLine(line string) []string {
	var out []string
	for _, part := range strings.Split(line, `\\`) {
		if s := wikiInline(part); s != "" {
			out = append(out, escapeLineStart(s))
		}
	}
	return out
}

// escapeLineStart keeps a paragraph line from being read as a Markdown block.
func escapeLineStart(s string) string {
	if strings.ContainsRune("#>-+=|", rune(s[0])) {
		return `\` + s
	}
	return orderedLike.ReplaceAllString(s, `$1\$2`)
}

var wikiEmphasis = map[byte]string{'*': "**", '_': "*", '-': "~~"}

// wikiInline converts the markup within one line.
func wikiInline(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for i := 0; i < len(s); {
		rest := s[i:]
		span := rest[:min(len(rest), maxSpan)]
		switch {
		case rest[0] == '\\' && len(rest) > 1:
			r, n := utf8.DecodeRuneInString(rest[1:])
			b.WriteString(escapeMarkdown(string(r)))
			i += 1 + n
			continue
		case strings.HasPrefix(rest, "{{") && strings.Contains(span, "}}"):
			if m := wikiMono.FindStringSubmatch(span); m != nil {
				b.WriteString(codeSpan(m[1]))
				i += len(m[0])
				continue
			}
		case rest[0] == '{':
			if tag := wikiStyle.FindString(span); tag != "" {
				i += len(tag)
				continue
			}
		case rest[0] == '[':
			if end := strings.IndexByte(span, ']'); end > 1 {
				if link, ok := wikiLink(rest[1:end]); ok {
					b.WriteString(link)
					i += end + 1
					continue
				}
			}
		case (strings.HasPrefix(rest, "https://") || strings.HasPrefix(rest, "http://")) && !wordBefore(s, i):
			end := strings.IndexAny(rest, " \t<>[]{}|\"\x00")
			if end < 0 {
				end = len(rest)
			}
			url := trimAddress(rest[:end])
			b.WriteString("<" + url + ">")
			i += len(url)
			continue
		case wikiEmphasis[rest[0]] != "":
			if end := closingDelimiter(s, i); end > 0 {
				mark := wikiEmphasis[rest[0]]
				b.WriteString(mark + wikiInline(s[i+1:end]) + mark)
				i = end + 1
				continue
			}
		}
		r, n := utf8.DecodeRuneInString(rest)
		switch {
		case r == '_' && wordBefore(s, i) && wordAt(s, i+1):
			b.WriteRune(r) // snake_case is never emphasis in Markdown
		default:
			b.WriteString(escapeMarkdown(string(r)))
		}
		i += n
	}
	return b.String()
}

// closingDelimiter returns where the emphasis opened at s[open] ends, or 0 when
// s[open] opens none: Jira wants no word around the pair and no space inside it.
func closingDelimiter(s string, open int) int {
	d := s[open]
	if wordBefore(s, open) || open+1 >= len(s) || s[open+1] == ' ' || s[open+1] == d || partOfDashes(s, open) {
		return 0
	}
	for i := open + 2; i < min(len(s), open+maxSpan); i++ {
		if s[i] == d && s[i-1] != ' ' && s[i-1] != '\\' && !wordAt(s, i+1) && !partOfDashes(s, i) {
			return i
		}
	}
	return 0
}

// partOfDashes reports whether the '-' at s[i] belongs to a longer dash or an
// arrow, so that it never strikes text through.
func partOfDashes(s string, i int) bool {
	if s[i] != '-' {
		return false
	}
	return i > 0 && (s[i-1] == '-' || s[i-1] == '<') ||
		i+1 < len(s) && (s[i+1] == '-' || s[i+1] == '>')
}

// trimAddress drops the punctuation that follows a bare address. A closing
// bracket stays when the address opened it.
func trimAddress(url string) string {
	unopened := strings.Count(url, ")") - strings.Count(url, "(")
	for url != "" {
		switch last := url[len(url)-1]; {
		case last == ')' && unopened > 0:
			unopened--
		case !strings.ContainsRune(".,;:!?*_-", rune(last)):
			return url
		}
		url = url[:len(url)-1]
	}
	return url
}

func wordBefore(s string, i int) bool {
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func wordAt(s string, i int) bool {
	r, _ := utf8.DecodeRuneInString(s[i:])
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// wikiLink converts the inside of [url] or [text|url|hint]. Only web and mail
// addresses become links.
func wikiLink(inner string) (string, bool) {
	parts := strings.Split(inner, "|")
	label, url := parts[0], parts[0]
	if len(parts) > 1 {
		url = parts[1]
	}
	url = strings.TrimSpace(url)
	lower := strings.ToLower(url)
	if !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "mailto:") {
		return "", false
	}
	url = strings.NewReplacer(" ", "%20", "<", "%3C", ">", "%3E", `\`, "%5C", "\x00", "").Replace(url)
	url = entityLike.ReplaceAllString(url, "&amp;$1")
	if len(parts) == 1 || strings.TrimSpace(label) == strings.TrimSpace(parts[1]) {
		return "<" + url + ">", true
	}
	return "[" + wikiInline(label) + "](<" + url + ">)", true
}

// escapeMarkdown makes plain text read as itself in Markdown.
func escapeMarkdown(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune("\\`*_[]<&~", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func codeSpan(code string) string {
	code = wikiEscapes.ReplaceAllString(code, "$1")
	ticks := strings.Repeat("`", longestRun(code, '`')+1)
	if strings.HasPrefix(code, "`") || strings.HasSuffix(code, "`") {
		code = " " + code + " "
	}
	return ticks + code + ticks
}

var wikiEscapes = regexp.MustCompile(`\\([{}\[\]*_\-+^~?|!])`)

func longestRun(s string, c rune) int {
	longest, run := 0, 0
	for _, r := range s {
		if r != c {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	return longest
}
