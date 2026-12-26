package fs

import (
	"sort"
	"strings"
	"unicode/utf8"
)

type editMatchRule uint8

const (
	exactText editMatchRule = iota
	quoteText
	fuzzyText
)

type editMatch struct {
	rule         editMatchRule
	text, needle string
	shifts       []editShift
}

// Normalization only shortens text. One entry per change keeps byte offsets
// exact without allocating an integer for every byte in a large source file.
type editShift struct {
	after, skipped int
}

func findEditMatches(content, old string) (editMatch, int) {
	if i := strings.Index(content, old); i >= 0 {
		return editMatch{text: content, needle: old}, i
	}
	for _, rule := range []editMatchRule{quoteText, fuzzyText} {
		if rule == quoteText && !strings.ContainsAny(old, "\"'“”‘’") {
			continue
		}
		needle := rule.normalize(old, nil)
		if needle == "" {
			continue
		}
		m := editMatch{rule: rule, needle: needle}
		m.text = rule.normalize(content, &m.shifts)
		if i := strings.Index(m.text, needle); i >= 0 {
			return m, i
		}
	}
	return editMatch{}, -1
}

func (m editMatch) offset(i int) int {
	k := sort.Search(len(m.shifts), func(k int) bool { return m.shifts[k].after > i })
	if k == 0 {
		return i
	}
	return i + m.shifts[k-1].skipped
}

func (m editMatch) originalSpan(content string, start int) (int, int) {
	end := start + len(m.needle)
	last := m.offset(end)
	if m.rule == fuzzyText && (end == len(m.text) || m.text[end] == '\n') {
		for last < len(content) && (content[last] == ' ' || content[last] == '\t') {
			last++
		}
	}
	return m.offset(start), last
}

func normalizeForFuzzyMatch(text string) string {
	return fuzzyText.normalize(text, nil)
}

func (rule editMatchRule) normalize(text string, shifts *[]editShift) string {
	if rule == fuzzyText {
		text = strings.TrimRight(text, " \t")
	}
	var b strings.Builder
	copied := 0
	for i, r := range text {
		start, end := i, i+1
		var replacement byte
		switch {
		case r == '\n' && rule == fuzzyText:
			for start > copied && (text[start-1] == ' ' || text[start-1] == '\t') {
				start--
			}
			if start == i {
				continue
			}
			replacement = '\n'
		case r < utf8.RuneSelf:
			continue
		default:
			replacement = rule.ascii(r)
			if replacement == 0 {
				continue
			}
			end = i + utf8.RuneLen(r)
		}
		if copied == 0 {
			b.Grow(len(text))
		}
		b.WriteString(text[copied:start])
		b.WriteByte(replacement)
		copied = end
		if shifts != nil {
			*shifts = append(*shifts, editShift{after: b.Len(), skipped: end - b.Len()})
		}
	}
	if copied == 0 {
		return text
	}
	b.WriteString(text[copied:])
	return b.String()
}

func (rule editMatchRule) ascii(r rune) byte {
	switch r {
	case '‘', '’':
		return '\''
	case '“', '”':
		return '"'
	}
	if rule == fuzzyText {
		switch r {
		case '\u201A', '\u201B':
			return '\''
		case '\u201E', '\u201F':
			return '"'
		case '\u2010', '\u2011', '\u2012', '\u2013', '\u2014', '\u2015', '\u2212':
			return '-'
		case '\u00A0', '\u2002', '\u2003', '\u2004', '\u2005', '\u2006', '\u2007', '\u2008',
			'\u2009', '\u200A', '\u202F', '\u205F', '\u3000':
			return ' '
		}
	}
	return 0
}
