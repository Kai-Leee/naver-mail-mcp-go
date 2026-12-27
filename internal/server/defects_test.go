package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestCharsetAllowList(t *testing.T) {
	// "한글" in ISO-2022-KR.
	if got := decodeBytes([]byte("\x1b$)C\x0eGQ1[\x0f ok"), "iso-2022-kr"); got != "한글 ok" {
		t.Fatalf("%q", got)
	}
	for _, charset := range []string{"utf-7", "utf-16", "hz-gb-2312", "iso-2022-cn", "replacement", "x-nonsense"} {
		if got := decodeBytes([]byte("plain"), charset); got != "plain" {
			t.Errorf("%s: %q", charset, got)
		}
	}
	if got := decodeBytes([]byte{0x93, 'a', 0x94}, "cp1252"); got != "“a”" {
		t.Fatalf("%q", got)
	}
}

// One broken message damages only its own fields.
func TestMalformedMailIsContained(t *testing.T) {
	bad := &fakeMail{raw: "Subject: =?utf-8?b?!!!%%%?= \xff\xfe\r\nFrom: =?nope?q?=FF?=\r\nDate: Tue, 99 Zzz 999999 77:77:77 +9999999\r\n" +
		"Content-Type: text/plain; charset=???\r\nReferences: \xff\r\n\r\n\xff\xfe body"}
	broken := message("broken structure")
	broken.structure = `("broken")`
	deepStructure := message("deep structure")
	deepStructure.structure = strings.Repeat("(", 3000)
	good := message("good")
	good.structure = `("application" "pdf" NIL NIL NIL "base64" 4 NIL ("attachment" NIL) NIL NIL)`
	f := startFake(t, map[int]*fakeMail{1: good, 2: bad, 3: broken, 4: deepStructure})
	got, err := searchEmails(search())
	if err != nil || len(got.Emails) != 4 {
		t.Fatal(got, err)
	}
	for _, m := range got.Emails {
		switch m.UID {
		case "1":
			if m.HasAttachments == nil || !*m.HasAttachments {
				t.Error("good message lost its flag", m.HasAttachments)
			}
		case "2":
			if m.Date != "" || m.HasAttachments == nil {
				t.Errorf("%+v", m)
			}
		default:
			if m.HasAttachments != nil || m.Subject == "" {
				t.Errorf("%+v", m)
			}
		}
	}
	data, err := json.Marshal(got)
	if err != nil || !utf8.Valid(data) {
		t.Fatal("invalid JSON", err)
	}
	if out, err := organize("mark_read", []string{"1", "2", "3", "4"}, "INBOX", "", true, ""); err != nil || out["count"] != 4 {
		t.Fatal(out, err)
	}
	thread, err := readThread("<m@example.test>", "INBOX")
	if err != nil || len(thread) != 4 {
		t.Fatal(len(thread), err)
	}
	if data, err = json.Marshal(thread); err != nil || !utf8.Valid(data) {
		t.Fatal(err)
	}
	noMarking(t, f)
}

func TestEmptyHeaderIsNotMissing(t *testing.T) {
	startFake(t, map[int]*fakeMail{1: {raw: "\r\n\r\nbody"}})
	if out, err := organize("mark_read", []string{"1"}, "INBOX", "", true, ""); err != nil || out["count"] != 1 {
		t.Fatal(out, err)
	}
}

func TestLongHeaderTruncated(t *testing.T) {
	f := startFake(t, map[int]*fakeMail{1: message(strings.Repeat("a", 5000))})
	got, err := searchEmails(search())
	if err != nil || len(got.Emails[0].Subject) != maxFieldRunes {
		t.Fatal(err)
	}
	if fetch := f.with("UID FETCH")[0]; !strings.Contains(fetch, "<0.65536>") {
		t.Fatal(fetch)
	}
}

func TestHTMLLinear(t *testing.T) {
	for _, piece := range []string{"<style ", "<xmp ", "<script>", "<!--", "<a href=x ", "<"} {
		source := strings.Repeat(piece, (1<<20)/len(piece))
		start := time.Now()
		htmlToText(source)
		if d := time.Since(start); d > htmlTimeLimit {
			t.Errorf("%q took %v", piece, d)
		}
	}
}

func TestAttachedMailIsNotTheBody(t *testing.T) {
	inner := "Subject: inner\r\nContent-Type: multipart/mixed; boundary=c\r\n\r\n--c\r\n\r\nINNER TEXT\r\n" +
		"--c\r\nContent-Disposition: attachment; filename=deep.txt\r\n\r\ndeep\r\n--c--\r\n"
	for _, disposition := range []string{"Content-Disposition: attachment\r\n", ""} {
		raw := multi("--b\r\nContent-Type: message/rfc822\r\n" + disposition + "\r\n" + inner + "\r\n" +
			"--b\r\nContent-Type: text/html\r\n\r\n<p>OUTER</p>\r\n")
		startFake(t, map[int]*fakeMail{1: {raw: raw}})
		mail, err := readEmail("1", "INBOX")
		if err != nil || mail.BodyText != "OUTER" || mail.BodyTextSource != "html" {
			t.Fatalf("%+v %v", mail, err)
		}
		// Every tool numbers parts the same way.
		last := mail.Attachments[len(mail.Attachments)-1]
		got, err := downloadAttachment("1", last.PartNumber, "INBOX")
		if err != nil || got.Filename != "deep.txt" || last.Filename != "deep.txt" {
			t.Fatal(got, err)
		}
	}
}

func TestDeepMIMENoticeOnlyOnThatMessage(t *testing.T) {
	deep := message("deep")
	deep.raw = strings.Replace(deep.raw, "\r\n\r\nbody", "\r\n"+strings.Repeat("Content-Type: message/rfc822\r\n\r\n", 100)+"x", 1)
	startFake(t, map[int]*fakeMail{1: message("flat"), 2: deep})
	thread, err := readThread("<m@example.test>", "INBOX")
	if err != nil || len(thread) != 2 {
		t.Fatal(err)
	}
	for _, m := range thread {
		if (m.Notice != "") != (m.Subject == "deep") {
			t.Errorf("%s: %q", m.Subject, m.Notice)
		}
	}
}

func TestSaveCaps(t *testing.T) {
	names := make([]string, 250)
	for i := range names {
		names[i] = fmt.Sprintf("f%03d.txt", i)
	}
	saveFixture(t, map[int]*fakeMail{1: attachments("many", names...), 2: attachments("second", "a.bin")})
	first := save(t, []string{"1"}, "INBOX", true)[0]
	saved, _ := os.ReadDir(filepath.Join(first["path"].(string), "attachments"))
	if len(saved) != maxSavedPerMail || len(first["files"].([]savedFile)) != maxListedFiles || first["file_count"] != maxSavedPerMail+2 {
		t.Fatal(len(saved), first["file_count"])
	}
	// Another account does not reuse the saved folder.
	t.Setenv("NAVER_EMAIL_ADDRESS", "other@example.test")
	if got := save(t, []string{"1"}, "INBOX", true)[0]; got["status"] != "saved" {
		t.Fatal(got)
	}
	old := maxSaveBytes
	maxSaveBytes = 300
	defer func() { maxSaveBytes = old }()
	out := save(t, []string{"2", "1"}, "INBOX", false)
	if out[0]["status"] != "saved" {
		t.Fatal(out)
	}
	maxSaveBytes = 10
	if got := save(t, []string{"2"}, "영수증", true)[0]; got["status"] != "failed" {
		t.Fatal(got)
	}
}

func TestDefaultLogDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(logDirEnv, "")
	if err := writeLog(logRow{action: "x"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(home, ".local/state/naver-mail-mcp"))
	if err != nil || !windowsNames && info.Mode().Perm() != 0o700 {
		t.Fatal(info, err)
	}
}

func TestAnnotations(t *testing.T) {
	for _, mode := range []string{"", "1"} {
		t.Setenv(organizeEnv, mode)
		t.Setenv(saveDirEnv, "/tmp/x")
		list, err := client(t).ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range list.Tools {
			a := tool.Annotations
			switch tool.Name {
			case "move_emails", "trash_emails", "mark_read":
				if a.ReadOnlyHint || a.DestructiveHint == nil || !*a.DestructiveHint {
					t.Error(tool.Name, a)
				}
			case "create_folder", "save_emails":
				if a.ReadOnlyHint || *a.DestructiveHint {
					t.Error(tool.Name, a)
				}
			default:
				if !a.ReadOnlyHint {
					t.Error(tool.Name, a)
				}
			}
		}
	}
}

func TestDepthScanner(t *testing.T) {
	deep := strings.Repeat("(", maxParenDepth+1)
	for input, want := range map[string]bool{
		"* 1 FETCH (BODYSTRUCTURE " + deep:                        true,
		"* 1 FETCH (X \"" + deep + "\")\r\n":                      false,
		"* 1 FETCH (BODY[] {300}\r\n" + deep + ")\r\n":            false,
		"* OK text {999}\r\n* 1 FETCH (" + deep:                   true,
		"T1 NO \"unbalanced\r\n* 1 FETCH (" + deep:                true,
		strings.Repeat("* 1 FETCH (FLAGS ())\r\n", maxParenDepth): false,
	} {
		var d depthScanner
		got := false
		for i := 0; i < len(input) && !got; i += 7 { // split across reads
			got = d.scan([]byte(input[i:min(i+7, len(input))]))
		}
		if got != want {
			t.Errorf("%.40q: %v", input, got)
		}
	}
}

// A message the server knows but does not return from FETCH must be an error.
func TestUnansweredFetchIsNotSilent(t *testing.T) {
	f := startFake(t, inbox(2))
	f.reply = func(_ int, tag, command string, send func(string), _ net.Conn) bool {
		if !strings.HasPrefix(command, "UID FETCH") {
			return false
		}
		send(tag + " OK done")
		return true
	}
	if got, err := searchEmails(search()); err == nil {
		t.Fatal("messages silently dropped", got)
	}
	if _, err := readEmail("1", "INBOX"); err == nil || errors.Is(err, errNotFound) {
		t.Fatal(err)
	}
}

func TestBrokenMultipartSaysSo(t *testing.T) {
	raw := multi("--b\r\n\r\nfirst\r\n--b\r\nbad header\r\n\r\nsecond\r\n")
	mail := buildEmail("1", nil, []byte(raw), "")
	if mail.BodyText != "first" || mail.Notice == "" {
		t.Fatalf("%q %q", mail.BodyText, mail.Notice)
	}
	if whole := buildEmail("1", nil, []byte(multi("--b\r\n\r\nfirst\r\n")), ""); whole.Notice != "" {
		t.Fatal(whole.Notice)
	}
}

// Both shapes were seen in real mail.
func TestQWordKeepsTrailingSpace(t *testing.T) {
	if got := decodeHeader("=?UTF-8?Q?a_?= =?UTF-8?Q?b ?= =?UTF-8?Q?c?="); got != "a b c" {
		t.Errorf("got %q", got)
	}
}

func TestDateWithColonInOffset(t *testing.T) {
	if got := parseDate("Wed, 23 Dec 2026 09:46:19 +09:00"); got != "2026-12-23T09:46:19+09:00" {
		t.Errorf("got %q", got)
	}
}

func TestMarkerWithoutAccountStillCounts(t *testing.T) {
	id := savedIdentity{Account: "a", Folder: "INBOX", UIDValidity: "1", UID: "2"}
	old := id
	old.Account = ""
	if !(marker{savedIdentity: old}).matches(id) {
		t.Error("a marker from before accounts were recorded must match")
	}
	old.Account = "b"
	if (marker{savedIdentity: old}).matches(id) {
		t.Error("another account's marker must not match")
	}
}

func together(n int, call func(i int)) {
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { call(i) })
	}
	wg.Wait()
}

func TestConcurrentConfirmRunsOnce(t *testing.T) {
	f := startFake(t, inbox(1))
	token := preview(t, "move", []string{"1"}, "INBOX", korean)
	together(8, func(int) { _, _ = organize("move", []string{"1"}, "INBOX", korean, false, token) })
	if got := f.with("UID MOVE"); len(got) != 1 {
		t.Fatalf("%q", got)
	}
}

func TestConcurrentSavesKeepOneCopy(t *testing.T) {
	_, root := saveFixture(t, map[int]*fakeMail{1: attachments("a", "a.txt")})
	statuses := make([]any, 6)
	together(len(statuses), func(i int) {
		out, err := saveEmails([]string{"1"}, "INBOX", true)
		if err != nil {
			statuses[i] = err
			return
		}
		statuses[i] = out["results"].([]map[string]any)[0]["status"]
	})
	entries, _ := os.ReadDir(root)
	if len(entries) != 1 || slices.Contains(statuses, any("failed")) {
		t.Fatalf("%d folders, %v", len(entries), statuses)
	}
}

func TestThreadOrderUsesRealTime(t *testing.T) {
	emails := []*Email{{UID: "none"}, {UID: "second", Date: "2026-12-23T02:00:00+00:00"}, {UID: "first", Date: "2026-12-23T10:00:00+09:00"}, {UID: "zoneless", Date: "2026-12-23T03:00:00"}}
	sortByTime(emails)
	var got []string
	for _, e := range emails {
		got = append(got, e.UID)
	}
	if !slices.Equal(got, []string{"first", "second", "zoneless", "none"}) {
		t.Fatal(got)
	}
}

// go-imap issues 803 and 741: it cannot parse these, but other messages must still be listed.
func TestUnparsableStructureAffectsOneMessage(t *testing.T) {
	for _, structure := range []string{
		"(" + plainStructure + ` "mixed" ("boundary" NIL) NIL NIL NIL)`,
		"(" + plainStructure + `("message" "global" NIL NIL NIL "8bit" 9 NIL ("attachment" NIL) NIL NIL) "mixed" ("boundary" "b") NIL NIL NIL)`,
	} {
		mails := inbox(3)
		mails[2].structure = structure
		startFake(t, mails)
		got, err := searchEmails(search())
		if err != nil || len(got.Emails) != 3 {
			t.Fatalf("%.60s: %+v %v", structure, got, err)
		}
		for _, m := range got.Emails {
			if (m.HasAttachments == nil) != (m.UID == "2") {
				t.Errorf("%.60s: uid %s has_attachments %v", structure, m.UID, m.HasAttachments)
			}
		}
	}
}

func TestWindowsName(t *testing.T) {
	for name, want := range map[string]string{
		"NUL": "_NUL", "con.txt": "_con.txt", "COM1 .log": "_COM1 .log", "lpt9.tar.gz": "_lpt9.tar.gz",
		"CONSOLE.txt": "CONSOLE.txt", "COM10.txt": "COM10.txt", `a<b>"c"|d?*.pdf`: "a_b__c__d__.pdf", "보고서.pdf": "보고서.pdf",
	} {
		if got := windowsName(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}
