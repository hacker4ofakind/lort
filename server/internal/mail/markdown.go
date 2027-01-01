package mail

import (
	"bytes"
	"html"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"github.com/hacker4ofakind/lort/server/internal/changelog"
)

// postFiles is where a post's own images live. Others are dropped, as on the board: they would
// tell a third party who opened the email.
const postFiles = "/api/files/changelogs/"

// Mail apps drop stylesheets, so every element carries its own style. Long words, code and tables
// wrap instead of stretching the card.
const (
	monospace  = "font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;"
	imageStyle = "display:block;max-width:100%;height:auto;border:0;border-radius:10px;"
	linkStyle  = "color:#1e1a18;text-decoration:underline;"
	preStyle   = "margin:0 0 16px;padding:12px 14px;background-color:#f3f1ef;border-radius:10px;font-size:13px;line-height:20px;color:#1e1a18;" +
		"white-space:pre-wrap;word-break:break-word;overflow-wrap:anywhere;" + monospace
)

var styles = map[ast.NodeKind]string{
	ast.KindParagraph:      "margin:0 0 16px;font-size:16px;line-height:25px;color:#4a413c;",
	ast.KindList:           "margin:0 0 16px;padding:0 0 0 22px;font-size:16px;line-height:25px;color:#4a413c;",
	ast.KindListItem:       "margin:0 0 6px;",
	ast.KindBlockquote:     "margin:0 0 16px;padding:0 0 0 14px;border-left:3px solid #ded8d3;color:#4a413c;",
	ast.KindThematicBreak:  "margin:24px 0;border:0;border-top:1px solid #ded8d3;",
	ast.KindCodeSpan:       "padding:1px 5px;background-color:#f3f1ef;border-radius:5px;font-size:14px;color:#1e1a18;" + monospace,
	ast.KindLink:           linkStyle,
	ast.KindAutoLink:       linkStyle,
	ast.KindImage:          imageStyle,
	east.KindTable:         "width:100%;margin:0 0 16px;border-collapse:collapse;table-layout:fixed;font-size:15px;line-height:22px;color:#4a413c;",
	east.KindTableCell:     "padding:6px 8px;border:1px solid #ded8d3;word-break:break-word;overflow-wrap:anywhere;",
	east.KindStrikethrough: "text-decoration:line-through;",
}

func headingStyle(level int) string {
	size := "font-size:17px;line-height:24px;"
	if level <= 2 {
		size = "font-size:19px;line-height:26px;"
	}
	return "margin:24px 0 8px;font-weight:700;color:#1e1a18;" + size
}

var postMarkdown = changelog.NewMarkdown(goldmark.WithRendererOptions(
	renderer.WithNodeRenderers(util.Prioritized(nodes{}, 100)))) // before goldmark's own (1000 and 500)

// nodes renders what goldmark can't style: code blocks and task checkboxes.
type nodes struct{}

func (nodes) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	code := func(w util.BufWriter, src []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		_, _ = w.WriteString(`<pre style="` + preStyle + `"><code style="` + monospace + `">`)
		for i := range n.Lines().Len() {
			line := n.Lines().At(i)
			// goldmark only escapes what its own renderers write.
			_, _ = w.WriteString(html.EscapeString(string(line.Value(src))))
		}
		_, _ = w.WriteString("</code></pre>\n")
		return ast.WalkSkipChildren, nil
	}
	reg.Register(ast.KindCodeBlock, code)
	reg.Register(ast.KindFencedCodeBlock, code)
	reg.Register(east.KindTaskCheckBox, func(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering { // mail apps drop form controls
			box := "☐ "
			if n.(*east.TaskCheckBox).IsChecked {
				box = "☑ "
			}
			_, _ = w.WriteString(box)
		}
		return ast.WalkContinue, nil
	})
}

// postHTML is a post's markdown as HTML for an email. Raw HTML is dropped and dangerous links are
// emptied: goldmark does both unless told otherwise. board is the board's address.
func postHTML(md, board string) (string, error) {
	src := []byte(md)
	doc := postMarkdown.Parser().Parse(text.NewReader(src))
	var drop []ast.Node
	err := ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		style := styles[n.Kind()]
		switch n := n.(type) {
		case *ast.HTMLBlock, *ast.RawHTML:
			drop = append(drop, n)
			return ast.WalkSkipChildren, nil
		case *ast.Heading:
			style = headingStyle(n.Level)
		case *ast.Image:
			at, ok := imageAddress(string(n.Destination), board)
			if !ok {
				drop = append(drop, n)
				return ast.WalkSkipChildren, nil
			}
			n.Destination = []byte(at)
		case *ast.Link:
			n.Destination = []byte(absolute(string(n.Destination), board))
		}
		if style != "" {
			n.SetAttributeString("style", []byte(style))
		}
		return ast.WalkContinue, nil
	})
	if err != nil {
		return "", err
	}
	for _, n := range drop {
		parent := n.Parent()
		parent.RemoveChild(parent, n)
		if parent.Kind() == ast.KindParagraph && !parent.HasChildren() {
			parent.Parent().RemoveChild(parent.Parent(), parent)
		}
	}
	var b bytes.Buffer
	err = postMarkdown.Renderer().Render(&b, src, doc)
	return b.String(), err
}

// absolute makes a link to one of the board's own pages work outside the board.
func absolute(dest, board string) string {
	if strings.HasPrefix(dest, "/") && !strings.HasPrefix(dest, "//") {
		return board + dest
	}
	return dest
}

// imageAddress is where a post's image is for a mail app, the way markdown.tsx shows it: capped
// at 1600px wide, except a GIF, which a thumb would freeze. ok is false for anyone else's image.
func imageAddress(src, board string) (at string, ok bool) {
	if !strings.HasPrefix(src, postFiles) || strings.Contains(src, "..") {
		return "", false
	}
	if !strings.Contains(src, "?") && !strings.HasSuffix(strings.ToLower(src), ".gif") {
		src += "?thumb=1600x0"
	}
	return board + src, true
}

var (
	mdImage   = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	mdOwnLink = regexp.MustCompile(`(\]\()(/[^/])`)
	manyLines = regexp.MustCompile(`\n{3,}`)
)

// postText is a post's markdown for the plain text part. It already reads well: only images go and
// links get the board's address.
func postText(md, board string) string {
	md = mdImage.ReplaceAllString(strings.ReplaceAll(md, "\r\n", "\n"), "")
	md = mdOwnLink.ReplaceAllString(md, "${1}"+strings.ReplaceAll(board, "$", "$$")+"${2}")
	return strings.TrimSpace(manyLines.ReplaceAllString(md, "\n\n"))
}
