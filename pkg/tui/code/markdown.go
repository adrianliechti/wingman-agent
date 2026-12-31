package code

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/adrianliechti/go-cli/ansi"
	"github.com/adrianliechti/go-cli/highlight"
	"github.com/adrianliechti/go-cli/markdown"
	"github.com/adrianliechti/go-cli/termtext"
	"github.com/adrianliechti/wingman-agent/pkg/tui/theme"
)

// newMarkdown returns a renderer in the current colors. References to files
// become links, with relative paths below the directory.
func newMarkdown(width int, directory string) *markdown.Renderer {
	t := theme.Default
	links := fileLinks{directory: directory, files: map[string]string{}}
	return &markdown.Renderer{Options: markdown.Options{
		Width:      max(width, 1),
		LineBreaks: true,
		Selectable: true,
		Theme: markdown.Theme{
			Muted:   fg(t.BrBlack),
			Border:  fg(t.Border),
			Accent:  fg(t.Cyan),
			Heading: fg(t.Blue),
			Done:    fg(t.Green),
			Code:    codeTheme(),
			Alerts: map[string]string{
				"note":      fg(t.Blue),
				"tip":       fg(t.Green),
				"important": fg(t.Magenta),
				"warning":   fg(t.Yellow),
				"caution":   fg(t.Red),
			},
		},
		Link:     links.destination,
		CodeLink: links.file,
	}}
}

func codeTheme() highlight.Theme {
	t := theme.Default
	return highlight.Theme{
		highlight.Comment:  fg(t.BrBlack) + ansi.Italic,
		highlight.Keyword:  fg(t.Blue),
		highlight.Type:     fg(t.Yellow),
		highlight.Function: fg(t.Cyan),
		highlight.String:   fg(t.Green),
		highlight.Number:   fg(t.Magenta),
		highlight.Constant: fg(t.Magenta),
		highlight.Variable: fg(t.Yellow),
		highlight.Property: fg(t.Cyan),
		highlight.Tag:      fg(t.Blue),
		highlight.Meta:     fg(t.Magenta),
		highlight.Heading:  ansi.Bold,
		highlight.Inserted: fg(t.Green),
		highlight.Deleted:  fg(t.Red),
	}
}

type fileLinks struct {
	directory string
	files     map[string]string // results of file, which reads the disk
}

var fileLineSuffix = regexp.MustCompile(`:(\d+)(?::\d+)?$`)

func (l fileLinks) destination(destination string) string {
	if destination == "" || strings.ContainsFunc(destination, unicode.IsControl) {
		return ""
	}
	u, err := url.Parse(destination)
	if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		return u.String()
	}
	if err == nil && u.Scheme == "file" && strings.HasPrefix(u.Path, "/") {
		return u.String()
	}
	// Relative paths may have a colon line suffix, which url.Parse interprets
	// as a scheme. Strip the suffix before recognizing local file references.
	path, fragment := splitFileReference(destination)
	if strings.Contains(path, "://") || strings.HasPrefix(path, "#") || path == "" {
		return ""
	}
	if path, err = url.PathUnescape(path); err != nil || strings.ContainsFunc(path, unicode.IsControl) {
		return ""
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		path = filepath.Join(home, path[2:])
	}
	if !filepath.IsAbs(path) {
		if l.directory == "" || strings.Contains(path, ":") {
			return ""
		}
		path = filepath.Join(l.directory, path)
	}
	path = filepath.ToSlash(filepath.Clean(path))
	if !strings.HasPrefix(path, "/") { // Windows drive path in a file URI.
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path, Fragment: fragment}).String()
}

func splitFileReference(reference string) (string, string) {
	path, fragment, _ := strings.Cut(reference, "#")
	if suffix := fileLineSuffix.FindStringSubmatchIndex(path); suffix != nil {
		fragment = "L" + path[suffix[2]:suffix[3]]
		path = path[:suffix[0]]
	}
	return path, fragment
}

// file links inline code only when it names an existing file. Ordinary code
// and commands keep their normal styling.
func (l fileLinks) file(text string) string {
	destination, ok := l.files[text]
	if !ok {
		destination = l.findFile(text)
		l.files[text] = destination
	}
	return destination
}

func (l fileLinks) findFile(text string) string {
	path, _ := splitFileReference(text)
	if strings.ContainsAny(path, "\n\t") || !strings.ContainsAny(path, "/\\.") {
		return ""
	}
	destination := l.destination(text)
	u, err := url.Parse(destination)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	local := u.Path
	if len(local) > 2 && local[0] == '/' && local[2] == ':' {
		local = local[1:]
	}
	if info, err := os.Stat(filepath.FromSlash(local)); err != nil || info.IsDir() {
		return ""
	}
	return destination
}

type copyTarget struct {
	Label string
	Text  string
}

// copyTargets extracts exact code payloads and readable blockquotes from the
// source, independent of terminal wrapping and syntax highlighting.
func copyTargets(source string) []copyTarget {
	var targets []copyTarget
	code, quotes := 0, 0
	var collect func(node *markdown.Node, quoted bool)
	collect = func(node *markdown.Node, quoted bool) {
		switch node.Kind {
		case markdown.CodeBlock:
			code++
			label := fmt.Sprintf("Code block %d", code)
			if language, _, _ := strings.Cut(termtext.Sanitize(node.Info), " "); language != "" {
				label += " · " + language
			}
			targets = append(targets, copyTarget{Label: label, Text: node.Text})
		case markdown.Quote:
			if text := quoteText(node); text != "" && !quoted {
				quotes++
				targets = append(targets, copyTarget{Label: fmt.Sprintf("Blockquote %d", quotes), Text: text})
			}
			quoted = true
		}
		for _, child := range node.Children {
			collect(child, quoted)
		}
	}
	collect(markdown.Parse(source), false)
	return targets
}

func quoteText(quote *markdown.Node) string {
	var paragraphs []string
	for node := range quote.All() {
		if node.Kind == markdown.Paragraph || node.Kind == markdown.Heading {
			paragraphs = append(paragraphs, node.PlainText())
		}
	}
	return strings.Join(paragraphs, "\n\n")
}
