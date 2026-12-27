package server

import (
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

var (
	// Their content is dropped when properly closed.
	hiddenEnd = map[string]*regexp.Regexp{
		"style":  regexp.MustCompile(`(?i)</style\s*>`),
		"script": regexp.MustCompile(`(?i)</script\s*>`),
		"title":  regexp.MustCompile(`(?i)</title\s*>`),
		"!--":    regexp.MustCompile(`-->`),
	}
	hiddenOpen = regexp.MustCompile(`(?i)<(!--|(?:style|script|title)\b[^<>]*>)`)
	// Elements a parser reads as raw text: drop the tags and keep the content.
	rawTags    = regexp.MustCompile(`(?i)</?(?:xmp|iframe|noembed|noframes|noscript|textarea|plaintext)\b[^<>]*>`)
	anyTag     = regexp.MustCompile(`<[^<>]*>`)
	spaces     = regexp.MustCompile(`[\s\p{Z}]+`)
	lineSpaces = regexp.MustCompile(`[\t\v\f\r \p{Z}]+`)
	blankLines = regexp.MustCompile(`\n{3,}`)
	invisible  = regexp.MustCompile("[\u00ad\u034f\u200b-\u200f\u2060\ufeff]")
	blocks     = map[string]bool{}
)

func init() {
	for _, tag := range strings.Fields("address article aside blockquote br caption dd div dl dt figure footer " +
		"h1 h2 h3 h4 h5 h6 header hr li main nav ol p pre section table tbody tfoot thead tr ul") {
		blocks[tag] = true
	}
}

// stripHidden drops closed hidden blocks; an unclosed opener loses only itself.
func stripHidden(source string) string {
	if !strings.Contains(source, ">") {
		return source // no tag is closed, so nothing below can match
	}
	var kept strings.Builder
	position, unclosed := 0, map[string]bool{}
	for _, m := range hiddenOpen.FindAllStringSubmatchIndex(source, -1) {
		if m[0] < position {
			continue
		}
		name := strings.ToLower(source[m[2]:m[3]])
		if !strings.HasPrefix(name, "!--") {
			name = name[:strings.IndexFunc(name, func(r rune) bool { return r < 'a' || r > 'z' })]
		}
		var end []int
		if !unclosed[name] {
			end = hiddenEnd[name].FindStringIndex(source[m[1]:])
		}
		kept.WriteString(source[position:m[0]])
		if end == nil {
			unclosed[name] = true // never rescan: stays linear
			position = m[1]
		} else {
			position = m[1] + end[1]
		}
	}
	kept.WriteString(source[position:])
	return rawTags.ReplaceAllString(kept.String(), " ")
}

func tidy(text string) string {
	lines := strings.Split(invisible.ReplaceAllString(text, ""), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(lineSpaces.ReplaceAllString(line, " "))
	}
	return strings.TrimSpace(blankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

// htmlToText keeps line breaks, link URLs and image alt text. Nothing is fetched.
func htmlToText(source string) string {
	if source == "" {
		return ""
	}
	cleaned := stripHidden(source)
	var out []byte
	inHead, link, linkStart := false, "", 0
	closeLink := func() {
		if link != "" && !strings.Contains(string(out[linkStart:]), link) {
			out = append(out, " ("+link+")"...)
		}
		link = ""
	}
	z := html.NewTokenizer(strings.NewReader(cleaned))
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		token := z.Token()
		tag := token.Data
		attr := func(key string) string {
			for _, a := range token.Attr {
				if a.Key == key {
					return strings.TrimSpace(a.Val)
				}
			}
			return ""
		}
		if kind == html.TextToken {
			if !inHead {
				out = append(out, spaces.ReplaceAllString(tag, " ")...)
			}
			continue
		}
		if kind == html.StartTagToken || kind == html.SelfClosingTagToken {
			switch {
			case tag == "head":
				inHead = true
			case tag == "body":
				inHead = false
			case tag == "a":
				closeLink()
				url := attr("href")
				lower := strings.ToLower(url)
				if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
					link, linkStart = url, len(out)
				}
			case tag == "img":
				if alt := attr("alt"); alt != "" {
					out = append(out, " "+alt+" "...)
				}
			case blocks[tag]:
				out = append(out, '\n')
			case tag == "td" || tag == "th":
				out = append(out, ' ')
			}
		}
		if kind == html.EndTagToken || kind == html.SelfClosingTagToken {
			switch {
			case tag == "head":
				inHead = false
			case tag == "a":
				closeLink()
			case blocks[tag]:
				out = append(out, '\n')
			}
		}
	}
	closeLink()
	if text := tidy(string(out)); text != "" {
		return text
	}
	return tidy(html.UnescapeString(anyTag.ReplaceAllString(cleaned, " ")))
}
