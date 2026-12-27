package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var korean = encodeMUTF7("영수증")

func ptr[T any](v T) *T { return &v }

func search() searchArgs { return searchArgs{Folder: "INBOX", Page: 1, PageSize: 100} }

func inbox(n int) map[int]*fakeMail {
	mails := map[int]*fakeMail{}
	for i := 1; i <= n; i++ {
		mails[i] = message(fmt.Sprint("s", i))
	}
	return mails
}

// noMarking fails if anything could have changed the read state.
func noMarking(t *testing.T, f *fakeIMAP) {
	t.Helper()
	for _, c := range f.log() {
		if strings.HasPrefix(c, "SELECT") || strings.HasPrefix(c, "UID STORE") || strings.HasPrefix(c, "CLOSE") ||
			strings.Contains(c, "BODY[") {
			t.Errorf("command may change state: %s", c)
		}
	}
}

func TestParallelOrder(t *testing.T) {
	f := startFake(t, inbox(100))
	got, err := searchEmails(search())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Emails) != 100 || got.TotalCount != 100 || got.HasMore {
		t.Fatalf("%d %+v", len(got.Emails), got.TotalCount)
	}
	for i, m := range got.Emails {
		if m.UID != fmt.Sprint(100-i) || m.Subject != fmt.Sprint("s", 100-i) {
			t.Fatalf("position %d: %+v", i, m)
		}
	}
	if f.connections() != 4 || len(f.with("UID FETCH")) != 4 {
		t.Fatalf("conns=%d fetches=%d", f.connections(), len(f.with("UID FETCH")))
	}
	noMarking(t, f)

	a := search()
	a.PageSize, a.Page = 30, 2
	f.set(func() { f.conns = 0 })
	got, err = searchEmails(a)
	if err != nil || got.Emails[0].UID != "70" || len(got.Emails) != 30 || !got.HasMore || f.connections() != 2 {
		t.Fatalf("%v %+v conns=%d", err, got, f.connections())
	}
	a.Page = 1 << 60
	if got, err = searchEmails(a); err != nil || len(got.Emails) != 0 || got.HasMore {
		t.Fatalf("%v %+v", err, got)
	}
}

func TestOneConnectionFailureFailsAll(t *testing.T) {
	for name, fail := range map[string]func(string, func(string), net.Conn){
		"dropped":  func(_ string, _ func(string), c net.Conn) { c.Close() },
		"refused":  func(tag string, send func(string), _ net.Conn) { send(tag + " NO busy") },
		"validity": nil,
	} {
		t.Run(name, func(t *testing.T) {
			f := startFake(t, inbox(100))
			f.reply = func(n int, tag, command string, send func(string), conn net.Conn) bool {
				if n != 3 {
					return false
				}
				if fail == nil && strings.HasPrefix(command, "EXAMINE") {
					send("* OK [UIDVALIDITY 78] changed")
					send(tag + " OK done")
					return true
				}
				if fail != nil && strings.HasPrefix(command, "UID FETCH") {
					fail(tag, send, conn)
					return true
				}
				return false
			}
			if got, err := searchEmails(search()); err == nil {
				t.Fatalf("partial result returned: %d", len(got.Emails))
			}
		})
	}
}

func TestInjectionRejected(t *testing.T) {
	f := startFake(t, inbox(1))
	for _, value := range []string{"x\r\nZ999 LOGOUT", "x\x00y", strings.Repeat("a", 4097)} {
		a := search()
		a.Subject = &value
		if _, err := searchEmails(a); err == nil {
			t.Errorf("accepted %q", value[:3])
		}
	}
	for _, folder := range []string{`a"b`, "a\r\nZ LOGOUT", "a\x00"} {
		if _, err := readEmail("1", folder); err == nil {
			t.Errorf("accepted folder %q", folder)
		}
	}
	for _, uid := range []string{"*", "0", "1:*", "1,2", "", "-1", "²", "4294967296"} {
		if _, err := readEmail(uid, "INBOX"); err == nil {
			t.Errorf("accepted uid %q", uid)
		}
	}
	for _, id := range []string{"<a\x00b>", `<a\>`, "<결제>", `<a"b>`, "<a b>", "<a><b>", "<>", "", "<" + strings.Repeat("a", 998) + ">"} {
		if _, err := readThread(id, "INBOX"); err == nil {
			t.Errorf("accepted message id %q", id)
		}
	}
	for _, name := range []string{`a"b`, "a\r\nZ LOGOUT", "a\x00", `a\`, ""} {
		if _, err := createFolder(name); err == nil {
			t.Errorf("accepted name %q", name)
		}
		if _, err := organize("move", []string{"1"}, "INBOX", name, true, ""); err == nil {
			t.Errorf("accepted destination %q", name)
		}
	}
	for _, id := range []string{".", "@", "a@b"} {
		if _, err := sanitizeMessageID(id); err == nil {
			t.Errorf("accepted bare id %q", id)
		}
	}
	if f.connections() != 0 {
		t.Fatalf("rejected input reached the server: %v", f.log())
	}
}

func TestSearchWire(t *testing.T) {
	f := startFake(t, inbox(3))
	a := search()
	a.Sender, a.Subject, a.Recipient = ptr("네이버"), ptr(`a "quoted" \ value`), ptr("결제")
	a.DateFrom, a.IsRead = ptr("01-Jan-2026"), ptr(false)
	if _, err := searchEmails(a); err != nil {
		t.Fatal(err)
	}
	got := f.with("UID SEARCH")
	if len(got) != 3 || !strings.Contains(got[0], `SUBJECT "a \"quoted\" \\ value"`) || !strings.Contains(got[0], "SINCE") ||
		!strings.Contains(got[0], "UNSEEN") || !strings.Contains(got[1], "CHARSET UTF-8 FROM <네이버>") || !strings.Contains(got[2], "TO <결제>") {
		t.Fatalf("%q", got)
	}
	a.DateFrom = ptr(`1" LOGOUT`)
	if _, err := searchEmails(a); err == nil {
		t.Fatal("bad date accepted")
	}
}

func TestSizeLimits(t *testing.T) {
	f := startFake(t, map[int]*fakeMail{1: message("big"), 2: message("liar")})
	f.mails[1].size = 100 << 20
	for _, read := range []func() error{
		func() error { _, err := readEmail("1", "INBOX"); return err },
		func() error { _, err := downloadAttachment("1", "1", "INBOX"); return err },
	} {
		if err := read(); err == nil || !strings.Contains(err.Error(), maxMessageEnv) {
			t.Fatal(err)
		}
	}
	if len(f.with("UID FETCH 1 (FLAGS")) != 0 || strings.Contains(strings.Join(f.log(), "\n"), "BODY.PEEK[]") {
		t.Fatalf("body requested: %v", f.log())
	}
	// The server advertises a small size and then sends far more.
	t.Setenv(maxMessageEnv, "1")
	f.mails[2].size = 10
	f.mails[2].raw += strings.Repeat("x", 2<<20)
	if _, err := readEmail("2", "INBOX"); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatal(err)
	}
	f.mails[2].raw += strings.Repeat("x", 20<<20)
	if _, err := readEmail("2", "INBOX"); err == nil {
		t.Fatal("oversized literal accepted")
	}
	if _, err := readEmail("999", "INBOX"); !errors.Is(err, errNotFound) {
		t.Fatal(err)
	}
	for _, value := range []string{"0", "-1", "abc", "1.5", "１０"} {
		t.Setenv(maxMessageEnv, value)
		if _, err := maxMessageBytes(); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestEndlessLineAndDeepNesting(t *testing.T) {
	old := textBudget
	textBudget = 1 << 20
	defer func() { textBudget = old }()
	// The nesting case would recurse 100,000 levels without the depth guard.
	for name, line := range map[string]string{
		"line":    `* LIST () "/" "` + strings.Repeat("a", 2<<20) + `"`,
		"literal": "* LIST () \"/\" {999999999}\r\n" + strings.Repeat("a", 2<<20),
		"nesting": "* 1 FETCH (BODYSTRUCTURE " + strings.Repeat("(", 100_000),
	} {
		f := startFake(t, inbox(1))
		ioTimeout = 500 * time.Millisecond
		f.reply = func(_ int, _, command string, send func(string), _ net.Conn) bool {
			if !strings.HasPrefix(command, "LIST") {
				return false
			}
			send(line)
			return true
		}
		if _, err := listFolders(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestTimeoutAndTLS(t *testing.T) {
	f := startFake(t, inbox(1))
	ioTimeout = 300 * time.Millisecond
	f.reply = func(_ int, _, command string, _ func(string), _ net.Conn) bool {
		return strings.HasPrefix(command, "LIST") // never answers
	}
	start := time.Now()
	if _, err := listFolders(); err == nil || time.Since(start) > 5*time.Second {
		t.Fatal(err, time.Since(start))
	}
	tlsRoots = &tls.Config{RootCAs: x509.NewCertPool()} // an untrusted certificate must be refused
	if _, err := dial(); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatal(err)
	}
}

func TestAuthFailureHidesPassword(t *testing.T) {
	f := startFake(t, inbox(1))
	f.reply = func(_ int, tag, command string, send func(string), _ net.Conn) bool {
		if strings.HasPrefix(command, "LOGIN") {
			send(tag + " NO bad dummy-secret")
			return true
		}
		return false
	}
	if _, err := listFolders(); err == nil || strings.Contains(err.Error(), "dummy-secret") {
		t.Fatal(err)
	}
	if err := redact(errors.New("x dummy-secret y")); strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
}

func TestReadDecodesKoreanAndDoesNotMark(t *testing.T) {
	eucKR := []byte{0xc7, 0xd1, 0xb1, 0xdb} // "한글"
	// One character split across two encoded words.
	split := "=?EUC-KR?B?" + base64.StdEncoding.EncodeToString(eucKR[:3]) + "?= =?EUC-KR?B?" + base64.StdEncoding.EncodeToString(eucKR[3:]) + "?="
	raw := "Subject: " + split + "\r\nFrom: " + string(eucKR) + " <a@example.test>\r\nTo: x@example.test, y@example.test\r\n" +
		"Date: Mon, 32 Foo 2026 99:99:99\r\nContent-Type: text/plain; charset=ks_c_5601-1987\r\nbroken header line\r\n\r\n" + string(eucKR)
	f := startFake(t, map[int]*fakeMail{1: {raw: raw, seen: true}})
	mail, err := readEmail("1", "영수증")
	if err != nil {
		t.Fatal(err)
	}
	if mail.Subject != "한글" || mail.FromAddress != "한글 <a@example.test>" || mail.BodyText != "한글" ||
		mail.Date != "" || len(mail.ToAddresses) != 2 || !slices.Equal(mail.Flags, []string{`\Seen`}) || mail.BodyTextSource != "plain" {
		t.Fatalf("%+v", mail)
	}
	if got := f.with("EXAMINE"); len(got) != 1 || !strings.Contains(got[0], korean) {
		t.Fatalf("%v", f.log())
	}
	noMarking(t, f)
}

func multi(body string) string {
	return "Subject: m\r\nDate: Tue, 22 Dec 2026 10:00:00 +0900\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n" + body + "--b--\r\n"
}

func TestHTMLOnlyAndAttachments(t *testing.T) {
	html := "--b\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>안녕<br>하세요</p><a href='https://example.test/x'>보기</a>\r\n"
	// Unquoted Korean and RFC 2231 EUC-KR file names.
	files := "--b\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=보고서.pdf\r\n" +
		"Content-Transfer-Encoding: base64\r\n\r\naGVsbG8=\r\n" +
		"--b\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename*=EUC-KR''%C7%D1%B1%DB.txt\r\n\r\nz\r\n" +
		"--b\r\nContent-Type: message/rfc822\r\nContent-Disposition: attachment\r\n\r\nSubject: inner\r\n\r\ninner body\r\n"
	startFake(t, map[int]*fakeMail{1: {raw: multi(html + files)}})
	mail, err := readEmail("1", "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	if mail.BodyTextSource != "html" || mail.BodyText != "안녕\n하세요\n보기 (https://example.test/x)" {
		t.Fatalf("%q %q", mail.BodyTextSource, mail.BodyText)
	}
	want := []AttachmentMeta{
		{"보고서.pdf", "application/pdf", 5, "3"}, {"한글.txt", "text/plain", 1, "4"},
		{"attachment_5", "message/rfc822", 0, "5"},
	}
	if !slices.Equal(mail.Attachments, want) {
		t.Fatalf("%+v", mail.Attachments)
	}
	got, err := downloadAttachment("1", "3", "INBOX")
	if err != nil || got.Filename != "보고서.pdf" || got.ContentBase64 != "aGVsbG8=" {
		t.Fatal(got, err)
	}
	for _, part := range []string{"1", "5", "99"} {
		if _, err := downloadAttachment("1", part, "INBOX"); err == nil {
			t.Errorf("part %s", part)
		}
	}
}

func TestHTMLMalformed(t *testing.T) {
	for _, source := range []string{"<style>p{}<p>본문", "<head><meta><body>본문", "<!-- 열린 <p>본문", "<title>x<p>본문",
		"<textarea><p>본문", "<plaintext>본문", "<![x<p>본문", `<p>본문</p><a href="`} {
		if got := htmlToText(source); !strings.Contains(got, "본문") {
			t.Errorf("%q -> %q", source, got)
		}
	}
	got := htmlToText("<html><head><title>T</title><style>p{}</style></head><body><script>bad()</script><p>a &amp; b</p>" +
		"<img src='https://remote.test/a.png' alt='할인'><!-- hidden --></body></html>")
	if got != "a & b\n할인" {
		t.Fatalf("%q", got)
	}
	start := time.Now()
	htmlToText(strings.Repeat("<style>", 50000))
	if time.Since(start) > 5*time.Second {
		t.Fatal("not linear")
	}
}

func TestMIMEDepthLimit(t *testing.T) {
	raw := strings.Repeat("Content-Type: message/rfc822\r\n\r\n", 5000) + "x"
	parts, deep := walkMIME([]byte(raw))
	if got := len(parts); !deep || got != maxMIMEDepth+1 {
		t.Fatal(got)
	}
}

func TestAttachmentFlag(t *testing.T) {
	text := plainStructure
	pdf := `("application" "pdf" ("name" "a.pdf") NIL NIL "base64" 4 NIL ("ATTACHMENT" ("filename" "a.pdf")) NIL NIL)`
	literalName := strings.Replace(pdf, `("filename" "a.pdf")`, "(\"filename\" {10}\r\n보고서\")", 1)
	image := `("image" "png" NIL "<c@x>" NIL "base64" 4 NIL ("inline" ("filename" "a.png")) NIL NIL)`
	mixed := func(parts ...string) string {
		return "(" + strings.Join(parts, "") + ` "mixed" ("boundary" "b") NIL NIL NIL)`
	}
	forwarded := `("message" "rfc822" NIL NIL NIL "7bit" 9 (NIL "s" NIL NIL NIL NIL NIL NIL NIL NIL) ` + mixed(text, pdf) + " 3 NIL NIL NIL NIL)"
	for _, c := range []struct {
		structure string
		want      *bool
	}{
		{text, ptr(false)}, {mixed(text, image), ptr(false)}, {mixed(mixed(text, image), pdf), ptr(true)},
		{mixed(text, forwarded), ptr(true)}, {mixed(text, literalName), ptr(true)},
		{`("text" "plain" NIL NIL NIL "7bit" 4 1)`, nil}, {`("broken")`, nil},
	} {
		startFake(t, map[int]*fakeMail{1: {raw: "Subject: hi\r\n\r\n", structure: c.structure, seen: true}})
		got, err := searchEmails(search())
		if err != nil || len(got.Emails) != 1 || got.Emails[0].Subject != "hi" || !got.Emails[0].IsRead {
			t.Fatalf("%.40s: %+v %v", c.structure, got, err)
		}
		if h := got.Emails[0].HasAttachments; (h == nil) != (c.want == nil) || h != nil && *h != *c.want {
			t.Errorf("%.60s: %v", c.structure, h)
		}
	}
}

func TestThread(t *testing.T) {
	refs := "References: . @ <real@example.test>\r\n"
	large := message("large")
	large.size = 100 << 20
	f := startFake(t, map[int]*fakeMail{1: message("small", refs), 2: large})
	got, err := readThread(" m@example.test ", "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	bySubject := map[string]*Email{}
	for _, m := range got {
		bySubject[m.Subject] = m
	}
	if len(got) != 2 || bySubject["small"].BodyText != "body" || bySubject["small"].Notice != "" ||
		bySubject["large"].BodyText != "" || !strings.Contains(bySubject["large"].Notice, "exceeds") {
		t.Fatalf("%+v", got)
	}
	searches := strings.Join(f.with("UID SEARCH"), "\n")
	if !strings.Contains(searches, `"<real@example.test>"`) || strings.Contains(searches, `"."`) || strings.Contains(searches, `"@"`) {
		t.Fatal(searches)
	}
	noMarking(t, f)

	f = startFake(t, inbox(51))
	if _, err := readThread("<a@example.test>", "INBOX"); err == nil || !strings.Contains(err.Error(), "exceeds the limit") {
		t.Fatal(err)
	}
}

func TestFoldersProfileDrafts(t *testing.T) {
	f := startFake(t, inbox(2))
	folders, err := listFolders()
	if err != nil || len(folders) != 3 || folders[2] != (Folder{"영수증", korean, 2, 1}) {
		t.Fatalf("%+v %v", folders, err)
	}
	profile, err := getProfile()
	if err != nil || profile.TotalMessages != 2 || profile.UnseenMessages != 2 || profile.Email != "dummy@example.test" {
		t.Fatalf("%+v %v", profile, err)
	}
	if _, err := listDrafts(); err == nil {
		t.Fatal("no drafts folder expected")
	}
	f.set(func() { f.folders = append(f.folders, "Drafts") })
	drafts, err := listDrafts()
	if err != nil || len(drafts) != 2 || drafts[0].UID != "2" {
		t.Fatalf("%+v %v", drafts, err)
	}
	noMarking(t, f)
}

func preview(t *testing.T, action string, uids []string, from, to string) string {
	t.Helper()
	out, err := organize(action, uids, from, to, true, "")
	if err != nil {
		t.Fatal(err)
	}
	return out["confirm_token"].(string)
}

func changes(f *fakeIMAP) []string {
	return f.with("UID MOVE", "UID COPY", "UID STORE", "UID EXPUNGE", "CREATE", "EXPUNGE", "CLOSE")
}

func TestOrganizeMoveAndLog(t *testing.T) {
	f := startFake(t, inbox(3))
	out, err := organize("move", []string{"1", "2", "2"}, "INBOX", "영수증", true, "")
	if err != nil || out["count"] != 2 || out["to_folder"] != korean || out["messages"].([]previewMessage)[0].MessageID != "<m@example.test>" {
		t.Fatal(out, err)
	}
	if len(changes(f)) != 0 || len(f.with("SELECT")) != 0 {
		t.Fatalf("dry run changed something: %v", f.log())
	}
	out, err = organize("move", []string{"1", "2"}, "INBOX", korean, false, out["confirm_token"].(string))
	if err != nil || out["complete"] != true {
		t.Fatal(out, err)
	}
	if got := changes(f); !slices.Equal(got, []string{`UID MOVE 1 "` + korean + `"`, `UID MOVE 2 "` + korean + `"`}) {
		t.Fatalf("%q", got)
	}
	if got := out["results"].([]itemResult)[0]; got != (itemResult{"1", "ok", "101", ""}) {
		t.Fatalf("%+v", got)
	}
	logs, _ := filepath.Glob(filepath.Join(os.Getenv(logDirEnv), "*.tsv"))
	data, err := os.ReadFile(logs[0])
	if err != nil {
		t.Fatal(err)
	}
	var results []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		cells := strings.Split(line, "\t")
		results = append(results, cells[7])
	}
	if info, _ := os.Stat(logs[0]); !windowsNames && info.Mode().Perm() != 0o600 || !slices.Equal(results, []string{"intent", "intent", "ok", "ok"}) {
		t.Fatal(results)
	}
}

func TestOrganizeCopyPathAndFailures(t *testing.T) {
	for _, c := range []struct {
		name, fail, answer string
		want               []string
		status             string
	}{
		{"ok", "", "", []string{`UID COPY 2 "Deleted Messages"`, `UID STORE 2 +FLAGS.SILENT (\Deleted)`, "UID EXPUNGE 2"}, "ok"},
		{"copy", "UID COPY", "NO", []string{`UID COPY 2 "Deleted Messages"`}, "failed"},
		{"expunge", "UID EXPUNGE", "NO", []string{`UID COPY 2 "Deleted Messages"`, `UID STORE 2 +FLAGS.SILENT (\Deleted)`, "UID EXPUNGE 2", `UID STORE 2 -FLAGS.SILENT (\Deleted)`}, "failed"},
		{"bad", "UID COPY", "BAD", []string{`UID COPY 2 "Deleted Messages"`}, "unknown"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := startFake(t, inbox(3))
			f.caps = "IMAP4rev1 UIDPLUS"
			f.reply = func(_ int, tag, command string, send func(string), _ net.Conn) bool {
				if c.fail != "" && strings.HasPrefix(command, c.fail) {
					send(tag + " " + c.answer + " no")
					return true
				}
				return false
			}
			out, err := organize("trash", []string{"2"}, "INBOX", trashFolder, false, preview(t, "trash", []string{"2"}, "INBOX", trashFolder))
			if err != nil || out["results"].([]itemResult)[0].Status != c.status {
				t.Fatal(out, err)
			}
			if got := changes(f); !slices.Equal(got, c.want) {
				t.Fatalf("%q", got)
			}
		})
	}
}

func TestOrganizeLostConnectionStops(t *testing.T) {
	f := startFake(t, inbox(3))
	f.reply = func(_ int, tag, command string, send func(string), conn net.Conn) bool {
		switch {
		case strings.HasPrefix(command, "UID MOVE 1 "):
			send(tag + " NO no")
		case strings.HasPrefix(command, "UID MOVE 2 "):
			conn.Close()
		default:
			return false
		}
		return true
	}
	uids := []string{"1", "2", "3"}
	out, err := organize("move", uids, "INBOX", korean, false, preview(t, "move", uids, "INBOX", korean))
	if err != nil || out["failed"] != 1 || out["unknown"] != 1 || out["not_attempted"] != 1 || out["complete"] != false {
		t.Fatal(out, err)
	}
	if len(changes(f)) != 2 {
		t.Fatalf("retried: %v", changes(f))
	}
}

func TestTokenRules(t *testing.T) {
	f := startFake(t, inbox(3))
	one := []string{"1"}
	for _, bad := range []string{"", "nope"} {
		if _, err := organize("move", one, "INBOX", korean, false, bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	token := preview(t, "move", one, "INBOX", korean)
	if _, err := organize("move", one, "INBOX", korean, false, token); err != nil {
		t.Fatal(err)
	}
	if _, err := organize("move", one, "INBOX", korean, false, token); err == nil {
		t.Fatal("token reused")
	}
	before := len(changes(f))
	for _, change := range []string{"uids", "uidvalidity", "action", "destination", "expiry"} {
		f.set(func() { f.validity = 77 })
		clock = time.Now
		token := preview(t, "move", one, "INBOX", trashFolder)
		action, uids, to := "move", one, trashFolder
		switch change {
		case "uids":
			uids = []string{"1", "2"}
		case "uidvalidity":
			f.set(func() { f.validity = 78 })
		case "action":
			action = "trash"
		case "destination":
			to = korean
		case "expiry":
			clock = func() time.Time { return time.Now().Add(tokenTTL + time.Second) }
		}
		if _, err := organize(action, uids, "INBOX", to, false, token); err == nil {
			t.Error("accepted changed", change)
		}
	}
	clock = time.Now
	if len(changes(f)) != before {
		t.Fatal(changes(f))
	}
}

func TestOrganizeRefusals(t *testing.T) {
	f := startFake(t, inbox(3))
	many := make([]string, 101)
	for i := range many {
		many[i] = fmt.Sprint(i + 1)
	}
	for _, uids := range [][]string{{"*"}, {"1:*"}, {"1,2"}, {"0"}, {" 1"}, {"01"}, nil, many} {
		if _, err := organize("mark_read", uids, "INBOX", "", true, ""); err == nil {
			t.Error("accepted", uids)
		}
	}
	if f.connections() != 0 {
		t.Fatal("reached server")
	}
	if _, err := organize("mark_read", []string{"1", "9"}, "INBOX", "", true, ""); err == nil || !strings.Contains(err.Error(), "9") {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"trash", trashFolder}, {"move", "INBOX"}, {"move", "없는폴더"}} {
		to := trashFolder
		from := c[1]
		if c[0] == "move" {
			from, to = "INBOX", c[1]
		}
		if _, err := organize(c[0], []string{"1"}, from, to, true, ""); err == nil {
			t.Error("accepted", c)
		}
	}
	f.caps = "IMAP4rev1"
	if _, err := organize("move", []string{"1"}, "INBOX", korean, true, ""); err == nil {
		t.Fatal("moved without MOVE or UIDPLUS")
	}
	if len(changes(f)) != 0 {
		t.Fatal(changes(f))
	}
}

func TestMarkCreateAndLogFailure(t *testing.T) {
	f := startFake(t, inbox(1))
	for _, action := range []string{"mark_read", "mark_unread"} {
		if _, err := organize(action, []string{"1"}, "영수증", "", false, preview(t, action, []string{"1"}, "영수증", "")); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, raw string
		created   bool
	}{{"청구서", encodeMUTF7("청구서"), true}, {"R&D", "R&-D", true}, {"영수증", korean, false}, {korean, korean, false}} {
		out, err := createFolder(c.name)
		if err != nil || out["created"] != c.created || out["raw_name"] != c.raw {
			t.Fatal(out, err)
		}
	}
	want := []string{`UID STORE 1 +FLAGS.SILENT (\Seen)`, `UID STORE 1 -FLAGS.SILENT (\Seen)`,
		`CREATE "` + encodeMUTF7("청구서") + `"`, `CREATE "R&-D"`}
	if got := changes(f); !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	blocked := filepath.Join(t.TempDir(), "file")
	os.WriteFile(blocked, nil, 0o600)
	t.Setenv(logDirEnv, blocked)
	token := preview(t, "mark_read", []string{"1"}, "INBOX", "")
	if _, err := organize("mark_read", []string{"1"}, "INBOX", "", false, token); err == nil {
		t.Fatal("changed without a log")
	}
	if _, err := createFolder("새폴더"); err == nil || len(changes(f)) != len(want) {
		t.Fatal(err, changes(f))
	}
	if got := logCell("=1+1\t\n"); got != "'=1+1  " {
		t.Fatalf("%q", got)
	}
	if got := logCell("\t@x"); got != "' @x" {
		t.Fatalf("%q", got)
	}
}

func saveFixture(t *testing.T, mails map[int]*fakeMail) (*fakeIMAP, string) {
	t.Helper()
	f := startFake(t, mails)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "save")
	t.Setenv(saveDirEnv, root)
	return f, root
}

func attachments(subject string, names ...string) *fakeMail {
	body := "--b\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n본문\r\n--b\r\nContent-Type: text/html\r\n\r\n<p>rich</p>\r\n"
	for _, name := range names {
		// RFC 2047 keeps control characters intact through header parsing.
		body += "--b\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=\"=?utf-8?b?" +
			base64.StdEncoding.EncodeToString([]byte(name)) + "?=\"\r\n\r\ndata\r\n"
	}
	return &fakeMail{raw: "Subject: =?utf-8?b?" + base64.StdEncoding.EncodeToString([]byte(subject)) + "?=\r\n" +
		strings.TrimPrefix(multi(body), "Subject: m\r\n")}
}

func save(t *testing.T, uids []string, folder string, withFiles bool) []map[string]any {
	t.Helper()
	out, err := saveEmails(uids, folder, withFiles)
	if err != nil {
		t.Fatal(err)
	}
	return out["results"].([]map[string]any)
}

func TestSave(t *testing.T) {
	f, root := saveFixture(t, map[int]*fakeMail{1: attachments("회의록", "보고서.pdf", "보고서.pdf")})
	out := save(t, []string{"1", "9"}, "영수증", true)
	if out[0]["status"] != "saved" || out[1]["status"] != "failed" {
		t.Fatal(out)
	}
	directory := out[0]["path"].(string)
	if filepath.Base(directory) != "2026-12-22_1_회의록" {
		t.Fatal(directory)
	}
	var names []string
	filepath.WalkDir(directory, func(path string, d fs.DirEntry, _ error) error {
		info, _ := d.Info()
		want := fs.FileMode(0o600)
		if d.IsDir() {
			want = 0o700
		}
		if !windowsNames && info.Mode().Perm() != want { // Windows has ACLs instead
			t.Errorf("%s: %v", path, info.Mode())
		}
		rel, _ := filepath.Rel(directory, path)
		names = append(names, filepath.ToSlash(rel))
		return nil
	})
	slices.Sort(names)
	if !slices.Equal(names, []string{".", ".saved.json", "attachments", "attachments/보고서.pdf", "attachments/보고서_2.pdf", "body.html", "message.md"}) {
		t.Fatal(names)
	}
	if text, _ := os.ReadFile(filepath.Join(directory, "message.md")); !strings.Contains(string(text), "본문") {
		t.Fatal(string(text))
	}
	if data, _ := json.Marshal(out); strings.Contains(string(data), "본문") {
		t.Fatal("mail content returned")
	}
	noMarking(t, f)
	fetches := len(f.with("UID FETCH"))
	if got := save(t, []string{"1"}, korean, true); got[0]["status"] != "already_saved" || len(f.with("UID FETCH")) != fetches {
		t.Fatal(got)
	}
	if got := save(t, []string{"1"}, "INBOX", true); filepath.Base(got[0]["path"].(string)) != "2026-12-22_1_회의록_2" {
		t.Fatal(got)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 2 {
		t.Fatal(entries)
	}
}

func TestSaveHostileNamesAndSymlinks(t *testing.T) {
	hostile := []string{"../../escape.txt", "/etc/passwd", "..", ".hidden", "a\x00b\u202e.txt", strings.Repeat("가", 300) + ".pdf"}
	_, root := saveFixture(t, map[int]*fakeMail{1: attachments("../../x/"+strings.Repeat("긴", 200), hostile...)})
	directory := save(t, []string{"1"}, "INBOX", true)[0]["path"].(string)
	if filepath.Dir(directory) != root {
		t.Fatal(directory)
	}
	saved, _ := os.ReadDir(filepath.Join(directory, "attachments"))
	if len(saved) != len(hostile) {
		t.Fatal(saved)
	}
	for _, e := range saved {
		if strings.HasPrefix(e.Name(), ".") || len(e.Name()) > 255 {
			t.Error(e.Name())
		}
	}
	if entries, _ := os.ReadDir(filepath.Dir(root)); len(entries) != 1 {
		t.Fatal("escaped", entries)
	}

	_, root = saveFixture(t, map[int]*fakeMail{1: attachments("제목")})
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, savedMarker), []byte(`{"account":"`+accountHash("dummy@example.test")+`","folder":"INBOX","uidvalidity":"77","uid":"1","attachments":true}`), 0o600)
	os.MkdirAll(root, 0o700)
	if err := os.Symlink(outside, filepath.Join(root, "2026-12-22_1_제목")); err != nil {
		t.Fatal(err)
	}
	got := save(t, []string{"1"}, "INBOX", true)
	if got[0]["status"] != "saved" || filepath.Base(got[0]["path"].(string)) != "2026-12-22_1_제목_2" {
		t.Fatal(got)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Fatal("wrote through a symlink")
	}
}

func TestSaveHalfAndLimits(t *testing.T) {
	_, root := saveFixture(t, map[int]*fakeMail{1: attachments("s", "a.bin")})
	real := writeNew
	writeNew = func(directory, name string, data []byte) error {
		if name == "a.bin" {
			return errors.New("disk full")
		}
		return real(directory, name, data)
	}
	got := save(t, []string{"1"}, "INBOX", true)
	writeNew = real
	if entries, _ := os.ReadDir(root); got[0]["status"] != "failed" || len(entries) != 0 {
		t.Fatal(got, entries)
	}
	first := save(t, []string{"1"}, "INBOX", false)[0]
	if _, err := os.Stat(filepath.Join(first["path"].(string), "attachments")); err == nil {
		t.Fatal("attachments saved")
	}
	if second := save(t, []string{"1"}, "INBOX", true)[0]; second["status"] != "saved" || second["path"] == first["path"] {
		t.Fatal(second)
	}
	many := make([]string, 51)
	for i := range many {
		many[i] = fmt.Sprint(i + 1)
	}
	for _, uids := range [][]string{many, {"1:*"}} {
		if _, err := saveEmails(uids, "INBOX", true); err == nil {
			t.Fatal("accepted")
		}
	}
	t.Setenv(saveDirEnv, "relative")
	if _, err := saveEmails([]string{"1"}, "INBOX", true); err == nil {
		t.Fatal("relative save dir accepted")
	}
}

func client(t *testing.T) *mcp.ClientSession {
	t.Helper()
	serverSide, clientSide := mcp.NewInMemoryTransports()
	if _, err := newServer().Connect(context.Background(), serverSide, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(context.Background(), clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func TestToolSetsAndDefaults(t *testing.T) {
	names := func(organizeValue, dir string) []string {
		t.Setenv(organizeEnv, organizeValue)
		t.Setenv(saveDirEnv, dir)
		list, err := client(t).ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, tool := range list.Tools {
			out = append(out, tool.Name)
		}
		slices.Sort(out)
		return out
	}
	base := []string{"download_attachment", "get_profile", "list_drafts", "list_folders", "read_email", "read_thread", "search_emails"}
	withSave := []string{"download_attachment", "get_profile", "list_drafts", "list_folders", "read_email", "read_thread", "save_emails", "search_emails"}
	organizing := []string{"create_folder", "list_folders", "mark_read", "move_emails", "search_emails", "trash_emails"}
	for _, c := range []struct {
		organize, dir string
		want          []string
	}{{"", "", base}, {"0", "", base}, {"", "/tmp/x", withSave}, {"1", "", organizing}, {"1", "/tmp/x", organizing}} {
		if got := names(c.organize, c.dir); !slices.Equal(got, c.want) {
			t.Errorf("%+v: %v", c, got)
		}
	}

	f := startFake(t, inbox(1))
	call := func(name string, args map[string]any) (string, bool) {
		result, err := client(t).CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			return err.Error(), true
		}
		return result.Content[0].(*mcp.TextContent).Text, result.IsError
	}
	t.Setenv(organizeEnv, "1")
	text, failed := call("mark_read", map[string]any{"uids": []string{"1"}, "folder": "INBOX"})
	if failed || !strings.Contains(text, `"dry_run":true`) || len(changes(f)) != 0 {
		t.Fatal(text)
	}
	text, failed = call("search_emails", map[string]any{"sender": nil})
	want := `{"emails":[{"uid":"1","subject":"s1","from_address":"a@example.test","date":"2026-12-22T10:00:00+09:00","is_read":false,"has_attachments":false}],"total_count":1,"page":1,"page_size":20,"has_more":false}`
	if failed || text != want {
		t.Fatal(text)
	}
	if text, failed = call("search_emails", map[string]any{"page": 0}); !failed {
		t.Fatal(text)
	}
}
