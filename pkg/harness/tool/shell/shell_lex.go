package shell

import "strings"

// Read one argument while descending into executable fragments. Quotes
// stay in the word for splitShellWords, which is shared by both policies.
func (p *shellParser) word(cmd *shellCommand, stop byte, depth int) {
	start := p.pos
	ps := p.dialect == dialectPowerShell
	for p.pos < len(p.source) {
		c := p.source[p.pos]
		if c == stop && stop != 0 || strings.IndexByte(" \t\n;|&)", c) >= 0 || ps && c == '}' {
			return
		}
		if ps && p.pos > start && strings.IndexByte("\"')}", p.source[p.pos-1]) >= 0 {
			if c == '>' || c == '<' || strings.IndexByte("123456*", c) >= 0 && p.pos+1 < len(p.source) && p.source[p.pos+1] == '>' {
				return
			}
			if c != '.' {
				p.syntax.uncertain = true
			}
		}
		if ps && p.pos > start && (c == '\'' || c == '"' || c == '{' || p.at("<#")) {
			// These glued tokens can change PowerShell's argument boundaries.
			p.syntax.uncertain = true
		}
		if p.fragment(cmd, depth) {
			continue
		}
		if (c == '<' || c == '>') && (!ps || p.pos == start) {
			return
		}
		if c == '(' || ps && c == '{' {
			if !ps {
				return
			}
			end := byte(')')
			if c == '{' {
				end = '}'
			} else if p.pos > start {
				p.syntax.hasSubstitution = true
			}
			p.pos++
			cmd.children = append(cmd.children, p.list(end, depth+1)...)
			continue
		}
		p.pos++
	}
}

func (p *shellParser) fragment(cmd *shellCommand, depth int) bool {
	c := p.source[p.pos]
	ps := p.dialect == dialectPowerShell
	switch {
	case c == '\'' || c == '"':
		p.pos++
		p.enclosed(cmd, string(c), depth+1)
	case c == '\\' && !ps, c == '`' && ps:
		p.escape()
	case !ps && (p.at("<(") || p.at(">(")):
		p.pos += 2
		p.syntax.hasSubstitution = true
		cmd.children = append(cmd.children, p.list(')', depth+1)...)
	case ps && (p.at("@'") || p.at("@\"")):
		// Here-strings have different terminators and escaping rules.
		p.syntax.uncertain = true
		p.pos++
	default:
		return p.expansion(cmd, depth)
	}
	return true
}

func (p *shellParser) escape() {
	p.pos++
	if p.pos == len(p.source) {
		p.syntax.uncertain = true
		return
	}
	if p.dialect == dialectPowerShell && p.source[p.pos] != '\n' {
		p.syntax.uncertain = true
	}
	p.pos++
}

// Double quotes and unquoted heredoc bodies still expand '$' and backticks.
func (p *shellParser) expansion(cmd *shellCommand, depth int) bool {
	bash := p.dialect == dialectBash
	switch {
	case bash && p.at("$(("):
		p.pos += 3
		p.enclosed(cmd, "))", depth+1)
	case p.at("$("):
		p.pos += 2
		p.syntax.hasSubstitution = true
		cmd.children = append(cmd.children, p.list(')', depth+1)...)
	case bash && p.at("`"):
		p.pos++
		p.syntax.hasSubstitution = true
		cmd.children = append(cmd.children, p.list('`', depth+1)...)
	case p.at("${"):
		p.pos += 2
		if bash && p.pos < len(p.source) && strings.IndexByte(" \t\n|", p.source[p.pos]) >= 0 {
			p.syntax.uncertain = true
		}
		p.enclosed(cmd, "}", depth+1)
	case bash && p.at("$["):
		p.pos += 2
		p.enclosed(cmd, "]", depth+1)
	default:
		return false
	}
	return true
}

func (p *shellParser) enclosed(cmd *shellCommand, end string, depth int) {
	if p.tooDeep(depth) {
		return
	}
	ps := p.dialect == dialectPowerShell
	for p.pos < len(p.source) {
		if p.at(end) {
			p.pos += len(end)
			if ps && end == "'" && p.at("'") {
				p.pos++
				continue
			}
			return
		}
		c := p.source[p.pos]
		switch end {
		case "'":
			p.pos++
		case "\"":
			if !ps && c == '\\' || ps && c == '`' {
				p.escape()
			} else if !p.expansion(cmd, depth) {
				p.pos++
			}
		default:
			if c == '(' && (end == "))" || end == ")") {
				p.pos++
				p.enclosed(cmd, ")", depth+1)
			} else if !p.fragment(cmd, depth) {
				p.pos++
			}
		}
	}
	p.syntax.uncertain = true
}

// A Bash redirection can occur anywhere between words. In PowerShell
// a>b is a literal argument but >b, 2>b and *>b redirect streams.
func (p *shellParser) redirect() string {
	ps := p.dialect == dialectPowerShell
	i := p.pos
	if ps {
		if i+1 < len(p.source) && p.source[i+1] == '>' && strings.IndexByte("123456*", p.source[i]) >= 0 {
			i++
		}
	} else {
		for i < len(p.source) && p.source[i] >= '0' && p.source[i] <= '9' {
			i++
		}
	}
	if i == len(p.source) {
		return ""
	}
	tail := p.source[i:]
	if !ps && (strings.HasPrefix(tail, "<(") || strings.HasPrefix(tail, ">(")) {
		return ""
	}
	if !ps && (tail[0] == '<' || tail[0] == '>' || strings.HasPrefix(tail, "&>")) {
		for _, op := range []string{"<<<", "<<-", "&>>", "&>", "<<", ">>", ">&", "<&", "<>", ">|"} {
			if strings.HasPrefix(tail, op) {
				p.pos = i + len(op)
				return op
			}
		}
	}
	if tail[0] == '<' || tail[0] == '>' {
		p.pos = i + 1
		if ps && tail[0] == '>' && p.at(">") {
			p.pos++
			return ">>"
		}
		return tail[:1]
	}
	return ""
}

func (p *shellParser) redirectTarget(cmd *shellCommand, op string, stop byte, depth int, docs *[]hereDocument) {
	p.spaces()
	if p.pos == len(p.source) || p.at("#") {
		p.syntax.uncertain = true
		return
	}
	start := p.pos
	if p.dialect == dialectPowerShell && p.at("&") {
		// Only stream duplication, e.g. 2>&1, can consume an ampersand.
		if !p.at("&1") {
			p.syntax.uncertain = true
			return
		}
		p.pos++
	}
	p.word(cmd, stop, depth)
	target := p.source[start:p.pos]
	if target == "" {
		p.syntax.uncertain = true
		return
	}
	cmd.redirects = append(cmd.redirects, shellRedirect{op, target})
	if op == "<<" || op == "<<-" {
		*docs = append(*docs, hereDocument{cmd, op == "<<-", target})
	}
}

type hereDocument struct {
	owner     *shellCommand
	stripTabs bool
	delimiter string
}

// A quoted delimiter disables all expansion, including in mixed forms
// such as E"O"F. Otherwise only the expansions are executable. Keep the
// original offsets and newlines for the classifier's source-level checks.
func (p *shellParser) heredoc(doc hereDocument, depth int) {
	words, ok := splitShellWords(doc.delimiter)
	if !ok || len(words) != 1 {
		p.syntax.uncertain = true
		return
	}
	quoted := strings.ContainsAny(doc.delimiter, "'\"\\")
	start := p.pos
	end := start
	found := false
	for p.pos < len(p.source) {
		end = p.pos
		for p.pos < len(p.source) && p.source[p.pos] != '\n' {
			p.pos++
		}
		line := p.source[end:p.pos]
		if p.pos < len(p.source) {
			p.pos++
		}
		if doc.stripTabs {
			line = strings.TrimLeft(line, "\t")
		}
		if line == words[0] {
			found = true
			break
		}
		if !quoted && strings.HasSuffix(line, "\\") {
			// Continuations can assemble a delimiter from multiple lines.
			p.syntax.uncertain = true
		}
	}
	if !found {
		p.syntax.uncertain = true
		return
	}
	if p.executable == nil {
		p.executable = []byte(p.source)
	}
	source, next := p.source, p.pos
	p.source, p.pos = source[:end], start
	for p.pos < end {
		c := p.source[p.pos]
		if !quoted && p.expansion(doc.owner, depth) {
			continue
		}
		if c != '\n' {
			p.executable[p.pos] = ' '
		}
		p.pos++
		if !quoted && c == '\\' && p.pos < end && strings.IndexByte("$`\\", p.source[p.pos]) >= 0 {
			p.executable[p.pos] = ' '
			p.pos++
		}
	}
	p.source, p.pos = source, next
}
