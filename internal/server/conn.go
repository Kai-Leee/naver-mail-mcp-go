package server

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2/imapclient"
)

// Variables so that tests can point at a local fake server.
var (
	imapAddr    = "imap.naver.com:993"
	tlsRoots    *tls.Config // nil: system roots
	ioTimeout   = 30 * time.Second
	cmdTimeout  = 5 * time.Minute
	dialTimeout = 30 * time.Second
	textBudget  = int64(16 << 20) // bytes a server may send in answer to one non-body command
	errTooMuch  = errors.New("IMAP response exceeds the size limit")
)

// guardConn bounds what the server can make the parser buffer (literals, lines,
// untagged floods) and how long it may stall. Every write opens a new budget.
type guardConn struct {
	net.Conn
	budget *budget
}

type budget struct {
	mu       chan struct{} // 1-slot lock
	limit    int64
	left     int64
	deadline time.Time
	depth    depthScanner
}

func (b *budget) lock()   { b.mu <- struct{}{} }
func (b *budget) unlock() { <-b.mu }

func (g guardConn) Write(p []byte) (int, error) {
	g.budget.lock()
	g.budget.left = g.budget.limit
	g.budget.deadline = time.Now().Add(cmdTimeout)
	g.arm()
	g.budget.unlock()
	return g.Conn.Write(p)
}

// arm must be called with the budget locked.
func (g guardConn) arm() {
	next := time.Now().Add(ioTimeout)
	if g.budget.deadline.Before(next) {
		next = g.budget.deadline
	}
	_ = g.Conn.SetReadDeadline(next)
}

func (g guardConn) Read(p []byte) (int, error) {
	n, err := g.Conn.Read(p)
	g.budget.lock()
	defer g.budget.unlock()
	g.budget.left -= int64(n)
	if g.budget.left < 0 {
		return 0, errTooMuch
	}
	g.arm()
	if g.budget.depth.scan(p[:n]) {
		return 0, fmt.Errorf("%w: parentheses nested too deeply", errTooMuch)
	}
	return n, err
}

// maxParenDepth bounds the recursion of the library's BODYSTRUCTURE parser,
// which has no limit of its own: deep input costs quadratic time and can
// overflow the stack, which kills the process.
const maxParenDepth = 200

// depthScanner counts unquoted, non-literal parentheses per response.
type depthScanner struct {
	depth, words, literal, size int
	word                        []byte
	quoted, escaped, text       bool
	digits                      bool // inside {N}
}

func (d *depthScanner) scan(p []byte) bool {
	for _, c := range p {
		switch {
		case d.literal > 0:
			d.literal--
			continue
		case c == '\n':
			if d.digits && d.size > 0 && !d.text { // "{N}\r\n": the literal follows, same response
				d.literal, d.digits, d.size = d.size, false, 0
				continue
			}
			*d = depthScanner{word: d.word[:0]}
			continue
		case d.text || c == '\r':
			continue
		}
		if d.words < 2 { // status responses carry free text: do not interpret it
			if c != ' ' {
				if len(d.word) < 8 {
					d.word = append(d.word, c)
				}
			} else {
				if d.words == 1 {
					switch strings.ToUpper(string(d.word)) {
					case "OK", "NO", "BAD", "BYE", "PREAUTH":
						d.text = true
					}
				}
				d.words++
				d.word = d.word[:0]
			}
		}
		switch {
		case d.escaped:
			d.escaped = false
		case d.quoted:
			d.escaped, d.quoted = c == '\\', c != '"'
		case c == '"':
			d.quoted, d.digits = true, false
		case c == '{':
			d.digits, d.size = true, 0
		case c >= '0' && c <= '9' && d.digits:
			d.size = min(d.size*10+int(c-'0'), 1<<40)
		case c == '}' || c == '+':
		default:
			d.digits = false
			if c == '(' {
				if d.depth++; d.depth > maxParenDepth {
					return true
				}
			} else if c == ')' {
				d.depth--
			}
		}
	}
	return false
}

// The client library's own read deadlines are replaced by the ones above.
func (g guardConn) SetReadDeadline(time.Time) error { return nil }

type session struct {
	*imapclient.Client
	budget *budget
}

// allow raises the response budget for the next command (message bodies).
func (s *session) allow(limit int64) {
	s.budget.lock()
	s.budget.limit = limit
	s.budget.unlock()
}

func (s *session) close() {
	_ = s.Logout().Wait()
	_ = s.Client.Close()
}

func credentials() (string, string, error) {
	user, password := os.Getenv("NAVER_EMAIL_ADDRESS"), os.Getenv("NAVER_EMAIL_PASSWORD")
	if password == "" {
		if storedUser, stored := storedCredentials(); user == "" || strings.EqualFold(user, storedUser) {
			user, password = storedUser, stored
		}
	}
	if user == "" || password == "" {
		return "", "", errors.New("Missing required environment variables: NAVER_EMAIL_ADDRESS and NAVER_EMAIL_PASSWORD must be set.")
	}
	return user, password, nil
}

func dial() (*session, error) {
	user, password, err := credentials()
	if err != nil {
		return nil, err
	}
	host, _, err := net.SplitHostPort(imapAddr)
	if err != nil {
		return nil, err
	}
	config := &tls.Config{}
	if tlsRoots != nil {
		config = tlsRoots.Clone()
	}
	config.MinVersion = tls.VersionTLS12
	config.ServerName = host
	raw, err := tls.DialWithDialer(&net.Dialer{Timeout: dialTimeout}, "tcp", imapAddr, config)
	if err != nil {
		return nil, fmt.Errorf("Cannot connect to Naver IMAP server (%s). Check your network connection. Error: %w", imapAddr, err)
	}
	b := &budget{mu: make(chan struct{}, 1), limit: textBudget, left: textBudget, deadline: time.Now().Add(cmdTimeout)}
	guard := guardConn{raw, b}
	b.lock()
	guard.arm()
	b.unlock()
	client := imapclient.New(guard, nil)
	if err := client.WaitGreeting(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("Cannot connect to Naver IMAP server (%s): %w", imapAddr, err)
	}
	if err := client.Login(user, password).Wait(); err != nil {
		_ = client.Close()
		// The server's text is dropped: it must never echo credentials back.
		return nil, errors.New("IMAP authentication failed. Check your Naver email address and app password.")
	}
	return &session{client, b}, nil
}
