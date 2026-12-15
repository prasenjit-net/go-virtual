package mcp

import (
	"io"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// docToMarkdown turns a docs/*.html page into markdown: the <main>
// content, without the breadcrumb, table of contents and decoration.
func docToMarkdown(r io.Reader) (string, error) {
	doc, err := html.Parse(r)
	if err != nil {
		return "", err
	}
	root := find(doc, func(n *html.Node) bool { return n.DataAtom == atom.Main })
	if root == nil {
		root = doc
	}
	var w mdWriter
	w.children(root)
	return tidy(w.b.String()), nil
}

func find(n *html.Node, match func(*html.Node) bool) *html.Node {
	if n.Type == html.ElementNode && match(n) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := find(c, match); f != nil {
			return f
		}
	}
	return nil
}

func hasClass(n *html.Node, class string) bool {
	for _, a := range n.Attr {
		if a.Key == "class" {
			for _, c := range strings.Fields(a.Val) {
				if c == class {
					return true
				}
			}
		}
	}
	return false
}

type mdWriter struct {
	b     strings.Builder
	inPre bool
}

func (w *mdWriter) children(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.node(c)
	}
}

func (w *mdWriter) node(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		if w.inPre {
			w.b.WriteString(n.Data)
		} else {
			w.b.WriteString(collapseSpace(n.Data))
		}
		return
	case html.ElementNode:
	default:
		w.children(n)
		return
	}
	if hasClass(n, "toc") || hasClass(n, "breadcrumb") || hasClass(n, "callout-icon") {
		return
	}
	switch n.DataAtom {
	case atom.Script, atom.Style, atom.Nav, atom.Button, atom.Svg:
		return
	case atom.H1, atom.H2, atom.H3, atom.H4:
		level := int(n.Data[1] - '0')
		w.b.WriteString("\n\n" + strings.Repeat("#", level) + " ")
		w.b.WriteString(strings.TrimSpace(inlineText(n)))
		w.b.WriteString("\n\n")
	case atom.P, atom.Div:
		w.b.WriteString("\n")
		w.children(n)
		w.b.WriteString("\n")
	case atom.Br:
		w.b.WriteString("\n")
	case atom.Li:
		w.b.WriteString("\n- ")
		w.children(n)
	case atom.Ul, atom.Ol:
		w.children(n)
		w.b.WriteString("\n")
	case atom.Pre:
		w.b.WriteString("\n```\n")
		w.inPre = true
		w.children(n)
		w.inPre = false
		w.b.WriteString("\n```\n")
	case atom.Code:
		if w.inPre {
			w.children(n)
			return
		}
		w.b.WriteString("`" + inlineText(n) + "`")
	case atom.Strong, atom.B:
		if t := strings.TrimSpace(inlineText(n)); t != "" {
			w.b.WriteString("**" + t + "** ")
		}
	case atom.Table:
		w.table(n)
	default:
		w.children(n)
	}
}

// table writes a markdown table: the first row is the header.
func (w *mdWriter) table(n *html.Node) {
	var rows [][]string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.DataAtom == atom.Tr {
			var cells []string
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && (c.DataAtom == atom.Td || c.DataAtom == atom.Th) {
					cells = append(cells, strings.ReplaceAll(strings.TrimSpace(inlineText(c)), "|", `\|`))
				}
			}
			rows = append(rows, cells)
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	if len(rows) == 0 {
		return
	}
	w.b.WriteString("\n\n")
	for i, row := range rows {
		w.b.WriteString("| " + strings.Join(row, " | ") + " |\n")
		if i == 0 {
			sep := make([]string, len(row))
			for j := range sep {
				sep[j] = "---"
			}
			w.b.WriteString("| " + strings.Join(sep, " | ") + " |\n")
		}
	}
	w.b.WriteString("\n")
}

// inlineText is n's text with spaces collapsed.
func inlineText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return collapseSpace(b.String())
}

var spaces = regexp.MustCompile(`\s+`)

func collapseSpace(s string) string { return spaces.ReplaceAllString(s, " ") }

var blankLines = regexp.MustCompile(`\n[ \t]*(\n[ \t]*)+\n`)

// tidy trims each line outside code blocks and squeezes blank lines.
func tidy(s string) string {
	lines := strings.Split(s, "\n")
	inCode := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inCode = !inCode
			lines[i] = strings.TrimSpace(line)
			continue
		}
		if !inCode {
			lines[i] = strings.TrimSpace(line)
		}
	}
	return strings.TrimSpace(blankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n")) + "\n"
}
