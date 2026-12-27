package server

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/htmlindex"
)

const (
	maxMIMEDepth = 50
	maxMIMEParts = 10_000
)

type AttachmentMeta struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int    `json:"size"`
	PartNumber  string `json:"part_number"`
}

type Email struct {
	UID            string           `json:"uid"`
	MessageID      string           `json:"message_id"`
	Subject        string           `json:"subject"`
	FromAddress    string           `json:"from_address"`
	ToAddresses    []string         `json:"to_addresses"`
	CcAddresses    []string         `json:"cc_addresses"`
	Date           string           `json:"date"`
	BodyText       string           `json:"body_text"`
	BodyHTML       string           `json:"body_html"`
	Flags          []string         `json:"flags"`
	References     []string         `json:"references"`
	InReplyTo      string           `json:"in_reply_to"`
	Attachments    []AttachmentMeta `json:"attachments"`
	Notice         string           `json:"notice"`
	BodyTextSource string           `json:"body_text_source"`
}

// Only charsets named here are honoured; anything else takes the fallback chain.
var allowedCharset = regexp.MustCompile(`^(euc-kr|ks_c_5601-1987|ks_c_5601-1989|iso-8859-([1-9]|1[0-6])|(windows|cp)-?125[0-8]|` +
	`shift_jis|shift-jis|sjis|windows-31j|euc-jp|iso-2022-jp|gbk|gb2312|gb18030|big5|big5-hkscs|windows-874|tis-620|koi8-r|koi8-u)$`)

// decodeISO2022KR: SO/SI switch to 7-bit KS X 1001 pairs, which are EUC-KR without the high bit.
func decodeISO2022KR(data []byte) []byte {
	data = bytes.ReplaceAll(data, []byte("\x1b$)C"), nil)
	out := make([]byte, 0, len(data))
	shifted := false
	for _, c := range data {
		switch {
		case c == 0x0e:
			shifted = true
		case c == 0x0f:
			shifted = false
		case shifted && c > 0x20 && c < 0x7f:
			out = append(out, c|0x80)
		default:
			out = append(out, c)
		}
	}
	return out
}

func decodeStrict(data []byte, charset string) (string, bool) {
	charset = strings.ToLower(strings.TrimSpace(charset))
	switch charset {
	case "cp949", "ms949", "uhc":
		charset = "euc-kr"
	case "utf-8", "utf8", "us-ascii", "ascii":
		return string(data), utf8.Valid(data)
	case "iso-2022-kr":
		data, charset = decodeISO2022KR(data), "euc-kr"
	}
	if !allowedCharset.MatchString(charset) {
		return "", false
	}
	if strings.HasPrefix(charset, "cp125") {
		charset = "windows-" + charset[2:]
	}
	encoding, err := htmlindex.Get(charset)
	if err != nil {
		return "", false
	}
	out, err := encoding.NewDecoder().Bytes(data)
	if err != nil || bytes.ContainsRune(out, utf8.RuneError) {
		return "", false
	}
	return string(out), true
}

// decodeBytes tries: given charset, UTF-8, EUC-KR (CP949), latin-1.
func decodeBytes(data []byte, charset string) string {
	for _, c := range []string{charset, "utf-8", "euc-kr"} {
		if c != "" {
			if text, ok := decodeStrict(data, c); ok {
				return text
			}
		}
	}
	runes := make([]rune, len(data))
	for i, b := range data {
		runes[i] = rune(b)
	}
	return string(runes)
}

var encodedWord = regexp.MustCompile(`=\?([^?\s]+?)\?([qQbB])\?(.*?)\?=`)

// Spaces are escaped because the quoted-printable reader drops trailing ones.
var qSpaces = strings.NewReplacer("_", "=20", " ", "=20")

// decodeHeader decodes RFC 2047 words. Adjacent words of one charset are joined
// before decoding, because senders split Korean characters across words.
func decodeHeader(value string) string {
	if !utf8.ValidString(value) {
		value = decodeBytes([]byte(value), "")
	}
	var out strings.Builder
	var pending []byte
	charset, position := "", 0
	flush := func() {
		if pending != nil {
			out.WriteString(decodeBytes(pending, charset))
			pending = nil
		}
	}
	for _, m := range encodedWord.FindAllStringSubmatchIndex(value, -1) {
		between := value[position:m[0]]
		word, encoding, body := value[m[2]:m[3]], value[m[4]:m[5]], value[m[6]:m[7]]
		word, _, _ = strings.Cut(strings.ToLower(word), "*")
		var data []byte
		if strings.EqualFold(encoding, "b") {
			data = decodeBase64([]byte(body))
		} else {
			data = decodeQP([]byte(qSpaces.Replace(body)))
		}
		if pending == nil || strings.TrimSpace(between) != "" {
			flush()
			out.WriteString(between)
		} else if word != charset {
			flush()
		}
		charset = word
		pending = append(pending, data...)
		position = m[1]
	}
	flush()
	out.WriteString(value[position:])
	return out.String()
}

func decodeBase64(data []byte) []byte {
	clean := make([]byte, 0, len(data))
	for _, c := range data {
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/' {
			clean = append(clean, c)
		}
	}
	if len(clean)%4 == 1 {
		clean = clean[:len(clean)-1]
	}
	out, err := base64.RawStdEncoding.AppendDecode(nil, clean)
	if err != nil {
		return data
	}
	return out
}

func decodeQP(data []byte) []byte {
	out, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(data)))
	if err != nil {
		return data
	}
	return out
}

var headerLine = regexp.MustCompile(`^[!-9;-~]+:`)

// splitMessage separates headers from the body, dropping lines net/textproto rejects.
func splitMessage(raw []byte) (textproto.MIMEHeader, []byte) {
	var clean bytes.Buffer
	rest, kept := raw, false
	for len(rest) > 0 {
		line, tail, _ := bytes.Cut(rest, []byte("\n"))
		rest = tail
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) == 0 {
			break
		}
		if line[0] == ' ' || line[0] == '\t' {
			if !kept {
				continue
			}
		} else if kept = headerLine.Match(line); !kept {
			continue
		}
		for _, c := range line {
			if c < 32 && c != '\t' || c == 127 {
				c = ' '
			}
			clean.WriteByte(c)
		}
		clean.WriteString("\r\n")
	}
	clean.WriteString("\r\n")
	header, _ := textproto.NewReader(bufio.NewReader(&clean)).ReadMIMEHeader()
	return header, rest
}

func parseHeader(raw []byte) textproto.MIMEHeader {
	header, _ := splitMessage(raw)
	return header
}

// Some senders write the zone as +09:00, which RFC 5322 does not allow.
var colonOffset = regexp.MustCompile(`([+-]\d{2}):(\d{2})\s*$`)

// parseDate returns ISO 8601 like Python's isoformat, or "".
func parseDate(value string) string {
	if value == "" {
		return ""
	}
	t, err := mail.ParseDate(colonOffset.ReplaceAllString(value, "$1$2"))
	if err != nil {
		return ""
	}
	if strings.Contains(value, "-0000") {
		return t.Format("2006-01-02T15:04:05")
	}
	return t.Format("2006-01-02T15:04:05-07:00")
}

// mimeParams parses "type; k=v", falling back to a lenient split for the
// unquoted or non-UTF-8 parameters that Korean mail often carries.
func mimeParams(value string) (string, map[string]string) {
	kind, _, _ := strings.Cut(value, ";")
	kind = strings.ToLower(strings.TrimSpace(kind))
	_, params, err := mime.ParseMediaType(value)
	if err != nil {
		params = map[string]string{}
	}
	loose := map[string]string{}
	for _, piece := range strings.Split(value, ";")[1:] {
		key, v, ok := strings.Cut(piece, "=")
		if ok {
			loose[strings.ToLower(strings.TrimSpace(key))] = strings.Trim(strings.TrimSpace(v), `"`)
		}
	}
	for _, key := range []string{"filename", "name", "boundary", "charset"} {
		if _, have := params[key]; have {
			continue
		}
		if v, ok := loose[key]; ok {
			params[key] = v
		} else if v := extended(loose, key); v != "" {
			params[key] = v
		}
	}
	return kind, params
}

// extended decodes RFC 2231 key*=charset”... (and key*0*= continuations) in
// charsets the standard library drops, such as EUC-KR.
func extended(params map[string]string, key string) string {
	joined, encoded := params[key+"*"], params[key+"*"] != ""
	for i := 0; joined == "" || strings.HasPrefix(joined, "\x00"); i++ {
		n := key + "*" + strconv.Itoa(i)
		part, star := params[n+"*"]
		if !star {
			part = params[n]
		}
		if part == "" || i > 99 {
			break
		}
		encoded = encoded || star
		joined = "\x00" + strings.TrimPrefix(joined, "\x00") + part
	}
	joined = strings.TrimPrefix(joined, "\x00")
	if !encoded {
		return joined
	}
	pieces := strings.SplitN(joined, "'", 3)
	charset := ""
	if len(pieces) == 3 {
		charset, joined = pieces[0], pieces[2]
	}
	if unescaped, err := url.PathUnescape(joined); err == nil {
		joined = unescaped
	}
	return decodeBytes([]byte(joined), charset)
}

type mimePart struct {
	contentType, disposition string
	params, dispParams       map[string]string
	encoding                 string
	raw, body                []byte // whole part and its undecoded body
	container                bool
	nested                   bool // inside an attachment or an attached message: never the body
}

// payload is the decoded content; containers have none.
func (p *mimePart) payload() ([]byte, bool) {
	if p.container {
		return nil, false
	}
	switch p.encoding {
	case "base64":
		return decodeBase64(p.body), true
	case "quoted-printable":
		return decodeQP(p.body), true
	}
	return p.body, true
}

func (p *mimePart) isAttachment() bool { return p.disposition == "attachment" }

func (p *mimePart) filename() string {
	name := p.dispParams["filename"]
	if name == "" {
		name = p.params["name"]
	}
	return decodeHeader(name)
}

// walkMIME lists parts depth-first, containers included, like Python's Message.walk.
// deep reports that something was not parsed: beyond a limit, or malformed.
func walkMIME(raw []byte) (parts []*mimePart, deep bool) {
	var walk func(header textproto.MIMEHeader, raw, body []byte, depth int, nested bool)
	walk = func(header textproto.MIMEHeader, raw, body []byte, depth int, nested bool) {
		if len(parts) >= maxMIMEParts {
			deep = true
			return
		}
		contentType, params := mimeParams(header.Get("Content-Type"))
		if strings.Count(contentType, "/") != 1 {
			contentType = "text/plain"
		}
		disposition, dispParams := mimeParams(header.Get("Content-Disposition"))
		part := &mimePart{
			contentType: contentType, params: params,
			disposition: disposition, dispParams: dispParams,
			encoding: strings.ToLower(strings.TrimSpace(header.Get("Content-Transfer-Encoding"))),
			raw:      raw, body: body, nested: nested,
		}
		parts = append(parts, part)
		nested = nested || part.isAttachment()
		if depth >= maxMIMEDepth {
			deep = deep || strings.HasPrefix(contentType, "multipart/") || contentType == "message/rfc822"
			return
		}
		if strings.HasPrefix(contentType, "multipart/") && params["boundary"] != "" {
			reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
			for {
				next, err := reader.NextRawPart()
				if err != nil {
					deep = deep || err != io.EOF // malformed or cut off: later parts are lost
					break
				}
				data, _ := io.ReadAll(next) // a truncated part keeps what there is
				part.container = true
				walk(next.Header, nil, data, depth+1, nested)
			}
		} else if contentType == "message/rfc822" {
			part.container = true
			header, inner := splitMessage(body)
			walk(header, body, inner, depth+1, true)
		}
	}
	header, body := splitMessage(raw)
	walk(header, raw, body, 0, false)
	return parts, deep
}

func addressList(value string) []string {
	out := []string{}
	for _, a := range strings.Split(value, ",") {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, decodeHeader(a))
		}
	}
	return out
}

func buildEmail(uid string, flags []string, raw []byte, notice string) *Email {
	header := parseHeader(raw)
	references := strings.Fields(decodeHeader(header.Get("References")))
	if references == nil {
		references = []string{}
	}
	out := &Email{
		UID: uid, MessageID: decodeHeader(header.Get("Message-ID")),
		Subject:     decodeHeader(header.Get("Subject")),
		FromAddress: decodeHeader(header.Get("From")),
		ToAddresses: addressList(header.Get("To")), CcAddresses: addressList(header.Get("Cc")),
		Date: parseDate(header.Get("Date")), Flags: flags, References: references,
		InReplyTo: decodeHeader(header.Get("In-Reply-To")), Attachments: []AttachmentMeta{}, Notice: notice,
	}
	parts, deep := walkMIME(raw)
	if deep && out.Notice == "" {
		out.Notice = "MIME structure could not be fully parsed (nested too deeply or malformed); some parts may be missing."
	}
	for i, part := range parts {
		switch {
		case part.isAttachment():
			name := part.filename()
			if name == "" {
				name = "attachment_" + strconv.Itoa(i+1)
			}
			payload, _ := part.payload()
			out.Attachments = append(out.Attachments, AttachmentMeta{name, part.contentType, len(payload), strconv.Itoa(i + 1)})
		case part.nested:
		case part.contentType == "text/plain" && out.BodyText == "":
			if payload, ok := part.payload(); ok && len(payload) > 0 {
				out.BodyText = decodeBytes(payload, part.params["charset"])
			}
		case part.contentType == "text/html" && out.BodyHTML == "":
			if payload, ok := part.payload(); ok && len(payload) > 0 {
				out.BodyHTML = decodeBytes(payload, part.params["charset"])
			}
		}
	}
	out.BodyTextSource = "plain"
	if strings.TrimSpace(out.BodyText) == "" {
		out.BodyTextSource = "none"
		if converted := htmlToText(out.BodyHTML); converted != "" {
			out.BodyText, out.BodyTextSource = converted, "html"
		}
	}
	return out
}
