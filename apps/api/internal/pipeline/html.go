package pipeline

import (
	"bytes"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"

	readability "codeberg.org/readeck/go-readability/v2"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/strikethrough"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"github.com/PuerkitoBio/goquery"
	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/html"
)

// ugcPolicy is bluemonday's UGCPolicy, built once (a built policy is safe
// for concurrent use).
var ugcPolicy = sync.OnceValue(bluemonday.UGCPolicy)

var fullPageRe = regexp.MustCompile(`(?i)<(?:!doctype|html|body)[\s>]`)

// minArticleText is the readable-text length below which the readability
// result is ignored and the whole sanitized body is used instead.
const minArticleText = 140

// HTMLResult is the cleaned form of an HTML body.
type HTMLResult struct {
	Markdown string
	Text     string
	Links    []string
	Images   []string
	Readable bool // readability extracted the main content
}

// ConvertHTML runs steps 1-3 for HTML bodies:
//
//  1. parse with goquery (golang.org/x/net/html underneath);
//  2. if the input is a full page (doctype/html/body tag) that readability's
//     CheckDocument considers readerable, keep only the readable article;
//  3. sanitize with bluemonday UGCPolicy, rewrite every link and image URL
//     to an absolute, tracking-free http(s) URL (others are removed), then
//     convert to markdown with html-to-markdown v2 using the item URL as the
//     base for relative links.
//
// Text is the plain text of the sanitized DOM (block elements become line
// breaks); it is normalized later with the other formats.
func ConvertHTML(raw string, baseURL *url.URL) (HTMLResult, error) {
	var res HTMLResult
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(raw))
	if err != nil {
		return res, fmt.Errorf("parse html: %w", err)
	}
	content := ""
	if fullPageRe.MatchString(raw) && len(doc.Nodes) > 0 && readability.CheckDocument(doc.Nodes[0]) {
		art, err := readability.FromDocument(doc.Nodes[0], baseURL)
		if err == nil && art.Node != nil {
			var buf bytes.Buffer
			if err := art.RenderText(&buf); err == nil && len(strings.TrimSpace(buf.String())) >= minArticleText {
				buf.Reset()
				if err := art.RenderHTML(&buf); err == nil {
					content = buf.String()
					res.Readable = true
				}
			}
		}
	}
	if content == "" {
		sel := doc.Find("body")
		if sel.Length() == 0 {
			sel = doc.Selection
		}
		content, err = sel.Html()
		if err != nil {
			return res, fmt.Errorf("render body: %w", err)
		}
	}

	clean := ugcPolicy().Sanitize(content)
	cdoc, err := goquery.NewDocumentFromReader(strings.NewReader(clean))
	if err != nil {
		return res, fmt.Errorf("parse sanitized html: %w", err)
	}
	cdoc.Find("a").Each(func(_ int, s *goquery.Selection) {
		href, _ := s.Attr("href")
		abs, web, mailto := ResolveURL(href, baseURL)
		switch {
		case web:
			s.SetAttr("href", abs)
			res.Links = append(res.Links, abs)
		case mailto:
			s.SetAttr("href", abs)
		default:
			s.RemoveAttr("href")
		}
	})
	cdoc.Find("img").Each(func(_ int, s *goquery.Selection) {
		src, _ := s.Attr("src")
		if abs, web, _ := ResolveURL(src, baseURL); web {
			s.SetAttr("src", abs)
			res.Images = append(res.Images, abs)
		} else {
			s.Remove()
		}
	})

	conv := converter.NewConverter(converter.WithPlugins(
		base.NewBasePlugin(),
		commonmark.NewCommonmarkPlugin(),
		table.NewTablePlugin(),
		strikethrough.NewStrikethroughPlugin(),
	))
	domain := ""
	if baseURL != nil {
		domain = baseURL.String()
	}
	md, err := conv.ConvertNode(cdoc.Nodes[0], converter.WithDomain(domain))
	if err != nil {
		return res, fmt.Errorf("html to markdown: %w", err)
	}
	res.Markdown = EscapeRawHTML(strings.TrimSpace(string(md)))

	var tb strings.Builder
	domText(&tb, cdoc.Nodes[0])
	res.Text = tb.String()
	return res, nil
}

var blockTags = map[string]bool{
	"p": true, "div": true, "li": true, "ul": true, "ol": true, "dl": true, "dt": true, "dd": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "blockquote": true,
	"pre": true, "table": true, "tr": true, "section": true, "article": true, "aside": true,
	"figure": true, "figcaption": true, "header": true, "footer": true, "hr": true, "details": true,
	"summary": true, "main": true,
}

// domText writes the text content of n with line breaks around block
// elements and at <br>; cells are separated by spaces.
func domText(b *strings.Builder, n *html.Node) {
	switch n.Type {
	case html.TextNode:
		b.WriteString(n.Data)
		return
	case html.ElementNode:
		switch n.Data {
		case "script", "style", "head", "template":
			return
		case "br":
			b.WriteByte('\n')
			return
		case "td", "th":
			b.WriteByte(' ')
		}
	}
	block := n.Type == html.ElementNode && blockTags[n.Data]
	if block {
		b.WriteByte('\n')
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		domText(b, c)
	}
	if block {
		b.WriteByte('\n')
	}
}
