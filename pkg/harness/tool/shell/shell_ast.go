package shell

import (
	"runtime"
	"strings"
)

type shellDialect uint8

const (
	dialectBash shellDialect = iota
	dialectPowerShell
)

func platformShellDialect() shellDialect {
	if runtime.GOOS == "windows" {
		return dialectPowerShell
	}
	return dialectBash
}

type shellSyntax struct {
	executableSource string
	statements       []string
	hasSubstitution  bool
	hasRedirection   bool
	definesFunction  bool
	protectedWrite   bool
	credentialRead   bool
	downloadToShell  bool
	uncertain        bool
}

// This tree only describes what the approval checks need. A node is a
// command, with child commands for groups, script blocks and substitutions.
// A pipeline connects consecutive siblings, never unrelated statements.
type shellCommand struct {
	words     []string
	children  []*shellCommand
	redirects []shellRedirect
	piped     bool
}

type shellRedirect struct {
	op, target string
}

type shellParser struct {
	source     string
	pos        int
	dialect    shellDialect
	syntax     shellSyntax
	executable []byte // allocated only when blanking heredoc data
}

func parseShellSyntax(source string, dialect shellDialect) shellSyntax {
	p := shellParser{source: source, dialect: dialect}
	commands := p.list(0, 0)
	p.syntax.executableSource = source
	if p.executable != nil {
		p.syntax.executableSource = string(p.executable)
	}
	p.collect(commands, make(map[string]bool), false)
	return p.syntax
}

// collect returns whether this subtree produces downloaded content. Walk
// parents before children so the classifier also sees each enclosing call.
func (p *shellParser) collect(commands []*shellCommand, seen map[string]bool, inPipe bool) (downloads bool) {
	for i, cmd := range commands {
		if i > 0 && !cmd.piped {
			inPipe = false
		}
		for _, r := range cmd.redirects {
			p.syntax.hasRedirection = true
			if strings.Contains(r.op, ">") && isProtectedRedirectTarget(r.target) {
				p.syntax.protectedWrite = true
			}
			if strings.HasPrefix(r.op, "<") && !strings.HasPrefix(r.op, "<<") {
				target := r.target
				if words, ok := splitShellWords(target); ok && len(words) == 1 {
					target = words[0]
				}
				if isSensitiveCredentialPath(target) || isSensitiveCredentialPath(r.target) ||
					isSensitiveEnvironmentPath(target) || isSensitiveEnvironmentPath(r.target) {
					p.syntax.credentialRead = true
				}
			}
		}
		text := strings.Join(cmd.words, " ")
		if text != "" && !seen[text] {
			seen[text] = true
			p.syntax.statements = append(p.syntax.statements, text)
		}
		// A subshell or command group inherits stdin from its pipeline.
		childDownload := p.collect(cmd.children, seen, inPipe && len(cmd.words) == 0)
		if childDownload && len(cmd.words) > 0 {
			switch commandBase(cmd.words[0]) {
			case "source", ".", "eval":
				p.syntax.downloadToShell = true
			}
		}
		if inPipe || childDownload {
			if isShellInterpreter(text) {
				p.syntax.downloadToShell = true
			}
			if p.dialect == dialectPowerShell && len(cmd.words) != 0 {
				switch commandBase(cmd.words[0]) {
				case "iex", "invoke-expression", "pwsh", "powershell":
					p.syntax.downloadToShell = true
				}
			}
		}
		if p.dialect == dialectPowerShell {
			inPipe = inPipe || childDownload || isPowerShellDownloadCommand(text)
		} else {
			inPipe = inPipe || childDownload || isDownloadCommand(text)
		}
		downloads = downloads || inPipe
	}
	return downloads
}

func (p *shellParser) at(s string) bool {
	return strings.HasPrefix(p.source[p.pos:], s)
}

func (p *shellParser) spaces() {
	for p.pos < len(p.source) {
		switch {
		case p.source[p.pos] == ' ' || p.source[p.pos] == '\t':
			p.pos++
		case p.dialect == dialectBash && p.at("\\\n"):
			p.pos += 2
		default:
			return
		}
	}
}

// Give unsupported or deeply nested input to the existing review path.
// In particular, recursion must be bounded even on malformed input.
func (p *shellParser) tooDeep(depth int) bool {
	if depth <= 32 {
		return false
	}
	p.syntax.uncertain = true
	p.pos = len(p.source)
	return true
}

func (p *shellParser) list(stop byte, depth int) []*shellCommand {
	if p.tooDeep(depth) {
		return nil
	}
	ps := p.dialect == dialectPowerShell
	var list []*shellCommand
	var docs []hereDocument
	var piped, needCommand bool
	for {
		p.spaces()
		if p.pos >= len(p.source) {
			if stop != 0 || needCommand || len(docs) > 0 {
				p.syntax.uncertain = true
			}
			break
		}
		c := p.source[p.pos]
		if c == stop && stop != 0 {
			if needCommand || len(docs) > 0 {
				p.syntax.uncertain = true
			}
			p.pos++
			break
		}
		if c == '\n' {
			p.pos++
			for _, doc := range docs {
				p.heredoc(doc, depth)
			}
			docs = nil
			continue
		}
		if p.comment() {
			continue
		}
		if strings.IndexByte(";|)", c) >= 0 || (c == '&' && !ps && !p.at("&>")) || c == '}' && ps {
			p.syntax.uncertain = true
			p.pos++
			continue
		}
		cmd := &shellCommand{piped: piped}
		start := p.pos
		p.command(cmd, stop, depth, &docs)
		if p.pos == start {
			// An unexpected delimiter must not truncate the rest of a script.
			p.syntax.uncertain = true
			p.pos++
			continue
		}
		list = append(list, cmd)
		piped, needCommand = false, false
		switch {
		case p.at("&&"), p.at("||"):
			needCommand = true
			p.pos += 2
		case p.at("|"):
			piped, needCommand = true, true
			p.pos++
			if !ps && p.at("&") {
				p.pos++
			}
		case p.at(";"), p.at("&"):
			p.pos++
		}
	}
	return list
}

// A # inside an argument is literal. Only call at token boundaries.
func (p *shellParser) comment() bool {
	if p.at("#") {
		for p.pos < len(p.source) && p.source[p.pos] != '\n' {
			p.pos++
		}
		return true
	}
	if p.dialect == dialectPowerShell && p.at("<#") {
		end := strings.Index(p.source[p.pos+2:], "#>")
		if end < 0 {
			p.syntax.uncertain = true
			p.pos = len(p.source)
		} else {
			p.pos += end + 4
		}
		return true
	}
	return false
}

func (p *shellParser) command(cmd *shellCommand, stop byte, depth int, docs *[]hereDocument) {
	ps := p.dialect == dialectPowerShell
	var grouped bool
	invoke := ps && p.at("&")
	if invoke {
		p.pos++
	}
	for {
		p.spaces()
		if p.pos == len(p.source) {
			break
		}
		if p.comment() {
			continue
		}
		c := p.source[p.pos]
		if c == stop && stop != 0 || strings.IndexByte("\n;|)", c) >= 0 || ps && c == '}' {
			break
		}
		if op := p.redirect(); op != "" {
			p.redirectTarget(cmd, op, stop, depth, docs)
			continue
		}
		if c == '&' {
			break
		}
		if grouped {
			// Only redirects or a separator may follow a Bash group.
			p.syntax.uncertain = true
		}
		start := p.pos
		if !ps && c == '(' && !p.at("((") {
			// A subshell, or the empty parameter list in name() { ... }.
			if len(cmd.words) == 1 && p.at("()") {
				p.syntax.definesFunction = true
				p.pos += 2
				cmd.words = nil
				continue
			}
			if len(cmd.words) > 0 {
				p.syntax.uncertain = true
			}
			p.pos++
			grouped = true
			cmd.children = append(cmd.children, p.list(')', depth+1)...)
			continue
		}
		if !ps && len(cmd.words) == 0 && c == '{' && p.delimited(1) {
			p.pos++
			grouped = true
			cmd.children = append(cmd.children, p.list('}', depth+1)...)
			continue
		}
		if !ps && len(cmd.words) == 0 && p.at("[[") && p.delimited(2) {
			p.pos += 2
			p.enclosed(cmd, "]]", depth+1)
		} else if !ps && p.at("((") {
			p.pos += 2
			p.enclosed(cmd, "))", depth+1)
		} else {
			p.word(cmd, stop, depth)
		}
		if p.pos == start {
			p.syntax.uncertain = true
			p.pos++
			continue
		}
		word := p.source[start:p.pos]
		if p.executable != nil && strings.Contains(word, "\n") {
			// A substitution inside this word may contain a heredoc.
			word = string(p.executable[start:p.pos])
		}
		if !ps && len(cmd.words) == 0 {
			switch {
			case shellKeywords[word], word == "!":
				continue
			case word == "function":
				p.syntax.definesFunction = true
				continue
			case word == "case", word == "coproc":
				p.syntax.uncertain = true
			}
		}
		if ps && (strings.HasPrefix(word, "-") && !plainParameter(word) || strings.HasPrefix(word, "@") && !strings.HasPrefix(word, "@(")) {
			// Never take an opaque parameter or stop-parsing token for a literal flag.
			p.syntax.uncertain = true
		}
		cmd.words = append(cmd.words, word)
	}
	if ps {
		p.powerShellCommand(cmd, invoke)
	}
}

func (p *shellParser) delimited(n int) bool {
	return p.pos+n >= len(p.source) || strings.IndexByte(" \t\n;|&()", p.source[p.pos+n]) >= 0
}

// Keep ordinary native flags (-j8, --pretty=oneline, -p:Version=1.2.3)
// and literal parameter values. A dynamic flag can change the command.
func plainParameter(word string) bool {
	if strings.Contains(word, "--%") {
		return false
	}
	name, value, colon := strings.Cut(word, ":")
	if colon && (strings.EqualFold(value, "$false") || strings.EqualFold(value, "$true")) {
		word = name
	}
	for _, c := range []byte(word) {
		if !isASCIILetter(c) && (c < '0' || c > '9') && strings.IndexByte("-_=:.%+/~", c) < 0 && !(colon && c == '\\') {
			return false
		}
	}
	return true
}

// Distinguish an expression from a command in PowerShell. A script block
// or parenthesized expression has already contributed its own children.
func (p *shellParser) powerShellCommand(cmd *shellCommand, invoke bool) {
	if len(cmd.words) == 0 {
		if invoke {
			p.syntax.uncertain = true
		}
		return
	}
	head := cmd.words[0]
	if strings.Contains(head, ",") || strings.HasPrefix(head, "-") {
		p.syntax.uncertain = true
	}
	if !invoke && len(cmd.words) > 1 && (head[0] == '\'' || head[0] == '"' || head[0] >= '0' && head[0] <= '9' && !strings.HasPrefix(cmd.words[1], "-")) {
		p.syntax.uncertain = true
	}
	if invoke {
		if strings.ContainsAny(head, "($") {
			p.syntax.uncertain = true
		}
		return
	}
	switch strings.ToLower(head) {
	case "function", "filter":
		p.syntax.definesFunction = true
	case "if", "elseif", "else", "foreach", "while", "switch", "for", "try", "catch", "finally":
		if len(cmd.children) == 0 {
			p.syntax.uncertain = true
		}
		p.syntax.hasSubstitution = true
		cmd.words = nil
	case ".":
		cmd.words = cmd.words[1:]
		p.syntax.uncertain = true
	case "return", "throw", "exit":
		cmd.words = cmd.words[1:]
		p.syntax.hasSubstitution = true
	default:
		if head[0] == '$' {
			if len(cmd.words) > 2 && strings.EqualFold(cmd.words[1], "in") {
				// The source of a foreach loop can be a command pipeline.
				cmd.words = cmd.words[2:]
				return
			}
			// Keep the command on the right side of an assignment. A
			// subexpression there already contributed its own children.
			for i, word := range cmd.words[:min(2, len(cmd.words))] {
				if _, rhs, ok := strings.Cut(word, "="); ok {
					p.syntax.hasSubstitution = true
					cmd.words = cmd.words[i+1:]
					if rhs != "" {
						cmd.words = append([]string{rhs}, cmd.words...)
					}
					if len(cmd.words) > 0 && strings.HasPrefix(cmd.words[0], "$") {
						cmd.words = nil
					}
					return
				}
			}
			if len(cmd.words) > 1 {
				p.syntax.uncertain = true
			}
			cmd.words = nil
		} else if head[0] == '(' || head[0] == '{' {
			cmd.words = nil
		}
	}
}

func isASCIILetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
