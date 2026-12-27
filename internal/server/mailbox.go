package server

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/emersion/go-imap/v2"
)

var mutf7Encoding = base64.NewEncoding("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+,").WithPadding(base64.NoPadding)

func encodeMUTF7(text string) string {
	var out strings.Builder
	var pending []rune
	flush := func() {
		if len(pending) == 0 {
			return
		}
		var raw []byte
		for _, u := range utf16.Encode(pending) {
			raw = binary.BigEndian.AppendUint16(raw, u)
		}
		out.WriteString("&" + mutf7Encoding.EncodeToString(raw) + "-")
		pending = pending[:0]
	}
	for _, r := range text {
		if r < 0x20 || r > 0x7e {
			pending = append(pending, r)
			continue
		}
		flush()
		if r == '&' {
			out.WriteString("&-")
		} else {
			out.WriteRune(r)
		}
	}
	flush()
	return out.String()
}

func decodeMUTF7(data string) (string, error) {
	var out strings.Builder
	for {
		start := strings.IndexByte(data, '&')
		if start < 0 {
			out.WriteString(data)
			return out.String(), nil
		}
		out.WriteString(data[:start])
		data = data[start+1:]
		end := strings.IndexByte(data, '-')
		if end < 0 {
			return "", errors.New("invalid modified UTF-7")
		}
		if end == 0 {
			out.WriteByte('&')
		} else {
			raw, err := mutf7Encoding.DecodeString(data[:end])
			if err != nil || len(raw)%2 != 0 {
				return "", errors.New("invalid modified UTF-7")
			}
			units := make([]uint16, len(raw)/2)
			for i := range units {
				units[i] = binary.BigEndian.Uint16(raw[2*i:])
			}
			out.WriteString(string(utf16.Decode(units)))
		}
		data = data[end+1:]
	}
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func isMUTF7(name string) bool {
	if !isASCII(name) || !strings.Contains(name, "&") {
		return false
	}
	decoded, err := decodeMUTF7(name)
	return err == nil && encodeMUTF7(decoded) == name
}

func sanitizeFolder(folder string) error {
	if strings.ContainsAny(folder, "\"\r\n\x00") {
		return errors.New("Invalid folder name: contains prohibited characters.")
	}
	return nil
}

// mailboxName accepts a raw_name (modified UTF-7) or a display name.
func mailboxName(folder string) (string, error) {
	if err := sanitizeFolder(folder); err != nil {
		return "", err
	}
	if isASCII(folder) && (!strings.Contains(folder, "&") || isMUTF7(folder)) {
		return folder, nil // already a raw_name; never encode twice
	}
	return encodeMUTF7(folder), nil
}

// wire converts a raw_name to what the client library expects (it encodes itself).
func wire(raw string) string {
	if decoded, err := decodeMUTF7(raw); err == nil {
		return decoded
	}
	return raw
}

// examine opens a mailbox read-only and returns its UIDVALIDITY and message count.
func (s *session) examine(raw string, readOnly bool) (*imap.SelectData, error) {
	data, err := s.Select(wire(raw), &imap.SelectOptions{ReadOnly: readOnly}).Wait()
	if err != nil {
		var status *imap.Error
		if errors.As(err, &status) {
			return nil, fmt.Errorf("Folder '%s' not found. Use list_folders to see available folders.", raw)
		}
		return nil, err
	}
	return data, nil
}

var messageIDPattern = regexp.MustCompile(`^<[!#-;=?-\[\]-~]+>$`)

func sanitizeMessageID(value string) (string, error) {
	if len(value) > 998 || !messageIDPattern.MatchString(value) {
		return "", errors.New("Invalid Message-ID: expected a single value in the form '<id@domain>'.")
	}
	return value, nil
}

func normalizeMessageID(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value != "" && !(strings.HasPrefix(value, "<") && strings.HasSuffix(value, ">")) {
		value = "<" + value + ">"
	}
	return sanitizeMessageID(value)
}

// parseUID rejects 0 as well: the client library would send it as "*".
func parseUID(value string) (imap.UID, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(value), 10, 32)
	if err != nil || n == 0 {
		return 0, fmt.Errorf("Invalid UID: must be a positive integer, got '%s'.", value)
	}
	return imap.UID(n), nil
}
