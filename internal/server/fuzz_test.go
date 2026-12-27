package server

import (
	"testing"
	"time"
)

// Hostile mail must never panic, hang or crash the server.
func FuzzMail(f *testing.F) {
	f.Add([]byte("Subject: =?utf-8?B?7ZWc6riA?=\r\nDate: Tue, 22 Dec 2026 10:00:00 +0900\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/html; charset=euc-kr\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n<p>=B0=A1</p>\r\n--b\r\nContent-Type: application/pdf; name*0*=utf-8''%EA%B0\r\nContent-Disposition: attachment\r\nContent-Transfer-Encoding: base64\r\n\r\nQUJD\r\n--b--\r\n"))
	f.Add([]byte("Content-Type: message/rfc822\r\n\r\nContent-Type: text/plain; charset=iso-2022-kr\r\n\r\n\x1b$)C\x0eGQ\x0f"))
	f.Add([]byte("<a href='x'><!-- <style><script>&#x110000;</p>"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		start := time.Now()
		header := parseHeader(raw)
		decodeHeader(header.Get("Subject"))
		parseDate(header.Get("Date"))
		parts, _ := walkMIME(raw)
		for _, part := range parts {
			part.filename()
			decodeBytes(part.body, part.params["charset"])
			decodeBase64(part.body)
			decodeQP(part.body)
		}
		htmlToText(string(raw))
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("%d bytes took %v", len(raw), d)
		}
	})
}
