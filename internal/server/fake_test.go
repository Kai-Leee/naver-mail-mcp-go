package server

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeMail struct {
	raw       string
	structure string // BODYSTRUCTURE; "" means a plain text part
	seen      bool
	size      int // advertised RFC822.SIZE; 0 means len(raw)
}

// fakeIMAP is a scripted server; it records every command after login.
type fakeIMAP struct {
	mu       sync.Mutex
	mails    map[int]*fakeMail
	folders  []string
	caps     string
	validity int
	commands []string
	conns    int
	// reply may take over a command: return true when handled. n is the connection number.
	reply func(n int, tag, command string, send func(string), conn net.Conn) bool
}

const plainStructure = `("text" "plain" ("charset" "utf-8") NIL NIL "7bit" 4 1 NIL NIL NIL NIL)`

func testCertificate(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fake"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

func startFake(t *testing.T, mails map[int]*fakeMail) *fakeIMAP {
	t.Helper()
	f := &fakeIMAP{mails: mails, folders: []string{"INBOX", "Deleted Messages", encodeMUTF7("영수증")}, caps: "IMAP4rev1 MOVE UIDPLUS", validity: 77}
	cert, pool := testCertificate(t)
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	oldAddr, oldRoots, oldIO := imapAddr, tlsRoots, ioTimeout
	imapAddr, tlsRoots = listener.Addr().String(), &tls.Config{RootCAs: pool}
	t.Cleanup(func() { listener.Close(); imapAddr, tlsRoots, ioTimeout = oldAddr, oldRoots, oldIO })
	t.Setenv("NAVER_EMAIL_ADDRESS", "dummy@example.test")
	t.Setenv("NAVER_EMAIL_PASSWORD", "dummy-secret")
	t.Setenv(logDirEnv, t.TempDir())
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.conns++
			n := f.conns
			f.mu.Unlock()
			go f.serve(n, conn)
		}
	}()
	return f
}

var literalSuffix = regexp.MustCompile(`\{(\d+)(\+?)\}$`)

func (f *fakeIMAP) serve(n int, conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	send := func(text string) { io.WriteString(conn, text+"\r\n") }
	send("* OK ready")
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		for m := literalSuffix.FindStringSubmatch(line); m != nil; m = literalSuffix.FindStringSubmatch(line) {
			if m[2] == "" {
				send("+ go")
			}
			size, _ := strconv.Atoi(m[1])
			data := make([]byte, size)
			if _, err := io.ReadFull(reader, data); err != nil {
				return
			}
			rest, _ := reader.ReadString('\n')
			line = strings.TrimSuffix(line, m[0]) + "<" + string(data) + ">" + strings.TrimRight(rest, "\r\n")
		}
		tag, command, _ := strings.Cut(line, " ")
		if !strings.HasPrefix(command, "LOGIN") && command != "LOGOUT" {
			f.mu.Lock()
			f.commands = append(f.commands, command)
			f.mu.Unlock()
		}
		if f.reply != nil && f.reply(n, tag, command, send, conn) {
			continue
		}
		f.handle(tag, command, send)
		if command == "LOGOUT" {
			return
		}
	}
}

func parseSet(set string) []int {
	var out []int
	for _, piece := range strings.Split(set, ",") {
		from, to, found := strings.Cut(piece, ":")
		a, _ := strconv.Atoi(from)
		b := a
		if found {
			b, _ = strconv.Atoi(to)
		}
		for i := a; i <= b; i++ {
			out = append(out, i)
		}
	}
	return out
}

func (f *fakeIMAP) handle(tag, command string, send func(string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	uids := make([]int, 0, len(f.mails))
	for uid := range f.mails {
		uids = append(uids, uid)
	}
	slices.Sort(uids)
	words := strings.Fields(command)
	switch {
	case command == "CAPABILITY":
		send("* CAPABILITY " + f.caps)
	case strings.HasPrefix(command, "LIST"):
		for _, name := range f.folders {
			send(fmt.Sprintf(`* LIST (\HasNoChildren) "/" "%s"`, name))
		}
	case words[0] == "STATUS":
		name, _, _ := strings.Cut(strings.TrimPrefix(command, "STATUS "), " (")
		send(fmt.Sprintf(`* STATUS %s (MESSAGES %d UNSEEN 1)`, name, len(uids)))
	case words[0] == "SELECT" || words[0] == "EXAMINE":
		send(fmt.Sprintf("* %d EXISTS", len(uids)))
		send(fmt.Sprintf("* OK [UIDVALIDITY %d] ok", f.validity))
	case strings.HasPrefix(command, "UID SEARCH"):
		out := "* SEARCH"
		for _, uid := range uids {
			out += " " + strconv.Itoa(uid)
		}
		send(out)
	case strings.HasPrefix(command, "UID FETCH"):
		for _, uid := range parseSet(words[2]) {
			if m := f.mails[uid]; m != nil {
				send(fetchLine(uid, m, command))
			}
		}
	case strings.HasPrefix(command, "UID COPY"), strings.HasPrefix(command, "UID MOVE"):
		send(fmt.Sprintf("%s OK [COPYUID 88 %s 10%s] done", tag, words[2], words[2]))
		return
	}
	send(tag + " OK done")
}

func literal(name, value string) string { return fmt.Sprintf("%s {%d}\r\n%s", name, len(value), value) }

func fetchLine(uid int, m *fakeMail, command string) string {
	items := []string{fmt.Sprintf("UID %d", uid)}
	flags := ""
	if m.seen {
		flags = `\Seen`
	}
	if strings.Contains(command, "FLAGS") {
		items = append(items, "FLAGS ("+flags+")")
	}
	if strings.Contains(command, "RFC822.SIZE") {
		size := m.size
		if size == 0 {
			size = len(m.raw)
		}
		items = append(items, fmt.Sprintf("RFC822.SIZE %d", size))
	}
	if strings.Contains(command, "BODYSTRUCTURE") {
		structure := m.structure
		if structure == "" {
			structure = plainStructure
		}
		items = append(items, "BODYSTRUCTURE "+structure)
	}
	header, _, _ := strings.Cut(m.raw, "\r\n\r\n")
	header += "\r\n\r\n"
	switch {
	case strings.Contains(command, "HEADER.FIELDS"):
		_, rest, _ := strings.Cut(command, "HEADER.FIELDS (")
		fields, _, _ := strings.Cut(rest, ")")
		items = append(items, literal("BODY[HEADER.FIELDS ("+fields+")]", header))
	case strings.Contains(command, "BODY.PEEK[HEADER]"):
		items = append(items, literal("BODY[HEADER]<0>", header))
	case strings.Contains(command, "BODY.PEEK[]"):
		items = append(items, literal("BODY[]<0>", m.raw))
	}
	return fmt.Sprintf("* %d FETCH (%s)", uid, strings.Join(items, " "))
}

// set changes server state under the lock; earlier connections may still be live.
func (f *fakeIMAP) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *fakeIMAP) connections() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conns
}

func (f *fakeIMAP) log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.commands)
}

func (f *fakeIMAP) with(prefixes ...string) []string {
	var out []string
	for _, c := range f.log() {
		for _, p := range prefixes {
			if strings.HasPrefix(c, p) {
				out = append(out, c)
			}
		}
	}
	return out
}

func message(subject string, extra ...string) *fakeMail {
	return &fakeMail{raw: "Subject: " + subject + "\r\nFrom: a@example.test\r\nDate: Tue, 22 Dec 2026 10:00:00 +0900\r\n" +
		"Message-ID: <m@example.test>\r\n" + strings.Join(extra, "") + "\r\nbody"}
}
