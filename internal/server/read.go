package server

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

const (
	maxPageSize        = 100
	maxAttachmentBytes = 10 << 20
	maxHeaderBytes     = 1 << 20
	maxThreadIDs       = 100
	maxThreadMessages  = 50
	maxSearchResults   = 1_000_000
	maxSummaryHeader   = 64 << 10
	maxFieldRunes      = 1000
	perConnection      = 25 // messages per extra connection
	maxConnections     = 4
)

type EmailSummary struct {
	UID            string `json:"uid"`
	Subject        string `json:"subject"`
	FromAddress    string `json:"from_address"`
	Date           string `json:"date"`
	IsRead         bool   `json:"is_read"`
	HasAttachments *bool  `json:"has_attachments"`
}

type SearchResult struct {
	Emails     []EmailSummary `json:"emails"`
	TotalCount int            `json:"total_count"`
	Page       int            `json:"page"`
	PageSize   int            `json:"page_size"`
	HasMore    bool           `json:"has_more"`
}

type Folder struct {
	Name         string `json:"name"`
	RawName      string `json:"raw_name"`
	MessageCount uint32 `json:"message_count"`
	UnseenCount  uint32 `json:"unseen_count"`
}

type Profile struct {
	Email          string `json:"email"`
	FullName       string `json:"full_name"`
	TotalMessages  uint32 `json:"total_messages"`
	UnseenMessages int    `json:"unseen_messages"`
}

type AttachmentContent struct {
	Filename      string `json:"filename"`
	ContentType   string `json:"content_type"`
	Size          int    `json:"size"`
	ContentBase64 string `json:"content_base64"`
}

var errNotFound = errors.New("email not found")

type notFoundError struct{ uid imap.UID }

func (e notFoundError) Error() string        { return fmt.Sprintf("Email with UID '%d' not found.", e.uid) }
func (e notFoundError) Is(target error) bool { return target == errNotFound }

type tooLargeError struct{ message string }

func (e tooLargeError) Error() string { return e.message }

// uidSearch returns matching UIDs in ascending order.
func (s *session) uidSearch(criteria *imap.SearchCriteria) ([]imap.UID, error) {
	data, err := s.UIDSearch(criteria, nil).Wait()
	if err != nil {
		return nil, err
	}
	set, _ := data.All.(imap.UIDSet)
	total := 0
	for _, r := range set {
		if r.Start == 0 || r.Stop < r.Start || int64(r.Stop-r.Start) >= maxSearchResults {
			return nil, errors.New("Search returned an invalid or oversized result.")
		}
		if total += int(r.Stop-r.Start) + 1; total > maxSearchResults {
			return nil, errors.New("Search returned too many results.")
		}
	}
	uids := data.AllUIDs()
	slices.Sort(uids)
	return uids, nil
}

type searchArgs struct {
	Folder                                       string
	Sender, Recipient, Subject, DateFrom, DateTo *string
	IsRead                                       *bool
	Page, PageSize                               int
}

// criteria splits the filters the way the Python server does: one search for
// everything ASCII, then one per non-ASCII value, intersected by the caller.
func (a searchArgs) criteria() ([]*imap.SearchCriteria, error) {
	for _, v := range []*string{a.Sender, a.Recipient, a.Subject, a.DateFrom, a.DateTo} {
		if v != nil && (len([]rune(*v)) > 4096 || strings.ContainsFunc(*v, func(r rune) bool { return r < 32 || r == 127 })) {
			return nil, errors.New("Search values must not contain control characters or exceed 4096 characters.")
		}
	}
	base, used := &imap.SearchCriteria{}, false
	var unicodeOnly []*imap.SearchCriteria
	for _, f := range []struct {
		key   string
		value *string
	}{{"From", a.Sender}, {"To", a.Recipient}, {"Subject", a.Subject}} {
		if f.value == nil || *f.value == "" {
			continue
		}
		field := imap.SearchCriteriaHeaderField{Key: f.key, Value: *f.value}
		if isASCII(*f.value) {
			base.Header, used = append(base.Header, field), true
		} else {
			unicodeOnly = append(unicodeOnly, &imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{field}})
		}
	}
	for _, f := range []struct {
		value  *string
		target *time.Time
	}{{a.DateFrom, &base.Since}, {a.DateTo, &base.Before}} {
		if f.value == nil || *f.value == "" {
			continue
		}
		date, err := time.Parse("2-Jan-2006", *f.value)
		if err != nil {
			return nil, fmt.Errorf("Invalid date '%s': use DD-Mon-YYYY, e.g. 01-Jan-2026.", *f.value)
		}
		*f.target, used = date, true
	}
	if a.IsRead != nil {
		used = true
		if *a.IsRead {
			base.Flag = []imap.Flag{imap.FlagSeen}
		} else {
			base.NotFlag = []imap.Flag{imap.FlagSeen}
		}
	}
	if used || len(unicodeOnly) == 0 {
		return append([]*imap.SearchCriteria{base}, unicodeOnly...), nil
	}
	return unicodeOnly, nil
}

func searchEmails(a searchArgs) (*SearchResult, error) {
	folder, err := mailboxName(a.Folder)
	if err != nil {
		return nil, err
	}
	if a.Page < 1 {
		return nil, errors.New("page must be >= 1.")
	}
	if a.PageSize < 1 || a.PageSize > maxPageSize {
		return nil, fmt.Errorf("page_size must be between 1 and %d.", maxPageSize)
	}
	searches, err := a.criteria()
	if err != nil {
		return nil, err
	}
	s, err := dial()
	if err != nil {
		return nil, err
	}
	defer s.close()
	selected, err := s.examine(folder, true)
	if err != nil {
		return nil, err
	}
	var uids []imap.UID
	for i, criteria := range searches {
		matches, err := s.uidSearch(criteria)
		if err != nil {
			return nil, fmt.Errorf("Search failed; filters were not relaxed: %w", err)
		}
		if i == 0 {
			uids = matches
			continue
		}
		uids = slices.DeleteFunc(uids, func(u imap.UID) bool {
			_, found := slices.BinarySearch(matches, u)
			return !found
		})
	}
	slices.Reverse(uids)

	total := len(uids)
	start := total
	if a.Page-1 <= total/a.PageSize {
		start = min((a.Page-1)*a.PageSize, total)
	}
	end := min(start+a.PageSize, total)
	emails, err := s.summaries(folder, selected.UIDValidity, uids[start:end])
	if err != nil {
		return nil, err
	}
	more := a.Page-1 <= total/a.PageSize && a.Page*a.PageSize < total
	return &SearchResult{Emails: emails, TotalCount: total, Page: a.Page, PageSize: a.PageSize, HasMore: more}, nil
}

// batchFetch fetches uids over at most maxConnections connections: the one given
// (already on folder) plus short-lived read-only ones. Any failure fails the call.
func (s *session) batchFetch(folder string, uidValidity uint32, uids []imap.UID, options *imap.FetchOptions) (map[imap.UID]*imapclient.FetchMessageBuffer, error) {
	found := map[imap.UID]*imapclient.FetchMessageBuffer{}
	if len(uids) == 0 {
		return found, nil
	}
	workers := min(maxConnections, (len(uids)+perConnection-1)/perConnection)
	chunks := slices.Collect(slices.Chunk(uids, (len(uids)+workers-1)/workers))
	results := make([][]*imapclient.FetchMessageBuffer, len(chunks))
	failures := make([]error, len(chunks))
	var wg sync.WaitGroup
	for i := 1; i < len(chunks); i++ {
		wg.Go(func() {
			other, err := dial()
			if err != nil {
				failures[i] = err
				return
			}
			defer other.close()
			selected, err := other.examine(folder, true)
			if err != nil {
				failures[i] = err
				return
			}
			if selected.UIDValidity != uidValidity {
				failures[i] = errors.New("Folder changed while reading (UIDVALIDITY differs). Try again.")
				return
			}
			results[i], failures[i] = other.Fetch(imap.UIDSetNum(chunks[i]...), options).Collect()
		})
	}
	results[0], failures[0] = s.Fetch(imap.UIDSetNum(chunks[0]...), options).Collect()
	wg.Wait()
	if err := errors.Join(failures...); err != nil {
		return nil, err
	}
	for _, chunk := range results {
		for _, message := range chunk {
			found[message.UID] = message
		}
	}
	var missing []imap.UID
	for _, uid := range uids {
		if found[uid] == nil {
			missing = append(missing, uid)
		}
	}
	return found, s.requireGone(missing)
}

func headerSection(fields ...string) *imap.FetchItemBodySection {
	return &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, HeaderFields: fields, Peek: true,
		Partial: &imap.SectionPartial{Size: maxSummaryHeader}}
}

func firstSection(m *imapclient.FetchMessageBuffer) []byte {
	if len(m.BodySection) == 0 {
		return nil
	}
	return m.BodySection[0].Bytes
}

// requireGone fails if a UID the server did not return still exists, so that a
// response the library could not match is never silently dropped.
func (s *session) requireGone(uids []imap.UID) error {
	if len(uids) == 0 {
		return nil
	}
	left, err := s.uidSearch(&imap.SearchCriteria{UID: []imap.UIDSet{imap.UIDSetNum(uids...)}})
	if err != nil {
		return err
	}
	for _, uid := range left {
		if slices.Contains(uids, uid) {
			return fmt.Errorf("The server's answer for UID '%d' could not be read.", uid)
		}
	}
	return nil
}

// field decodes a header for a listing and keeps it short.
func field(value string) string {
	out := decodeHeader(value)
	if r := []rune(out); len(r) > maxFieldRunes {
		return string(r[:maxFieldRunes])
	}
	return out
}

// structures fetches BODYSTRUCTUREs when the combined fetch failed. It halves
// the set until the unreadable message is alone; that one stays nil (unknown).
func structures(folder string, uids []imap.UID, into map[imap.UID]imap.BodyStructure) error {
	s, err := dial()
	if err != nil {
		return err
	}
	defer s.close()
	if _, err := s.examine(folder, true); err != nil {
		return err
	}
	messages, err := s.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{UID: true, BodyStructure: &imap.FetchItemBodyStructure{Extended: true}}).Collect()
	switch {
	case err == nil:
		for _, m := range messages {
			into[m.UID] = m.BodyStructure
		}
		return nil
	case !isContentError(err):
		return err
	case len(uids) == 1:
		return nil
	}
	half := len(uids) / 2
	if err := structures(folder, uids[:half], into); err != nil {
		return err
	}
	return structures(folder, uids[half:], into)
}

// summaries keeps the order of uids. A UID expunged since the search is skipped.
func (s *session) summaries(folder string, uidValidity uint32, uids []imap.UID) ([]EmailSummary, error) {
	options := &imap.FetchOptions{
		UID: true, Flags: true,
		BodyStructure: &imap.FetchItemBodyStructure{Extended: true},
		BodySection:   []*imap.FetchItemBodySection{headerSection("From", "Subject", "Date")},
	}
	bodies := map[imap.UID]imap.BodyStructure{}
	found, err := s.batchFetch(folder, uidValidity, uids, options)
	if err != nil && isContentError(err) {
		// A BODYSTRUCTURE that cannot be parsed kills the connection. Read the
		// headers without it, then the structures apart: nothing is left out.
		retry, dialErr := dial()
		if dialErr != nil {
			return nil, dialErr
		}
		defer retry.close()
		if _, err := retry.examine(folder, true); err != nil {
			return nil, err
		}
		options.BodyStructure = nil
		if found, err = retry.batchFetch(folder, uidValidity, uids, options); err != nil {
			return nil, err
		}
		if err := structures(folder, uids, bodies); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	for uid, m := range found {
		if m.BodyStructure != nil {
			bodies[uid] = m.BodyStructure
		}
	}
	out := []EmailSummary{}
	for _, uid := range uids {
		m := found[uid]
		if m == nil {
			continue
		}
		header := parseHeader(firstSection(m))
		summary := EmailSummary{
			UID:         fmt.Sprint(uid),
			Subject:     field(header.Get("Subject")),
			FromAddress: field(header.Get("From")),
			Date:        parseDate(header.Get("Date")),
			IsRead:      slices.Contains(m.Flags, imap.FlagSeen),
		}
		if body := bodies[uid]; body != nil {
			summary.HasAttachments = hasAttachments(body, 0)
		}
		out = append(out, summary)
	}
	return out, nil
}

// isContentError is true for a response that is malformed or too large, not for
// network failures. The library closes the connection when it cannot parse a
// response; a command still being sent then sees only net.ErrClosed.
func isContentError(err error) bool {
	if errors.Is(err, net.ErrClosed) {
		return true
	}
	text := err.Error()
	if strings.Contains(text, "timeout") || strings.Contains(text, "connection") || strings.Contains(text, "broken pipe") {
		return false
	}
	return strings.Contains(text, errTooMuch.Error()) || strings.Contains(text, "in response") && !strings.Contains(text, "EOF")
}

// hasAttachments applies read_email's rule to a BODYSTRUCTURE; nil means unknown.
func hasAttachments(body imap.BodyStructure, depth int) *bool {
	yes, no := true, false
	if depth > maxMIMEDepth {
		return nil
	}
	var children []imap.BodyStructure
	extended := false
	switch b := body.(type) {
	case *imap.BodyStructureMultiPart:
		children, extended = b.Children, b.Extended != nil
	case *imap.BodyStructureSinglePart:
		extended = b.Extended != nil
		if b.MessageRFC822 != nil && b.MessageRFC822.BodyStructure != nil {
			children = []imap.BodyStructure{b.MessageRFC822.BodyStructure}
		}
	}
	unknown := !extended
	if d := body.Disposition(); d != nil && strings.EqualFold(d.Value, "attachment") {
		return &yes
	}
	for _, child := range children {
		switch found := hasAttachments(child, depth+1); {
		case found == nil:
			unknown = true
		case *found:
			return &yes
		}
	}
	if unknown {
		return nil
	}
	return &no
}

// fetchOne fetches a single message; a UID that does not exist is errNotFound.
func (s *session) fetchOne(uid imap.UID, options *imap.FetchOptions) (*imapclient.FetchMessageBuffer, error) {
	options.UID = true
	messages, err := s.Fetch(imap.UIDSetNum(uid), options).Collect()
	if err != nil {
		return nil, err
	}
	for _, m := range messages {
		if m.UID == uid {
			return m, nil
		}
	}
	if err := s.requireGone([]imap.UID{uid}); err != nil {
		return nil, err
	}
	return nil, notFoundError{uid}
}

// fetchMessage checks the advertised size before a bounded, non-marking download.
func (s *session) fetchMessage(uid imap.UID) ([]string, []byte, error) {
	limit, err := maxMessageBytes()
	if err != nil {
		return nil, nil, err
	}
	sized, err := s.fetchOne(uid, &imap.FetchOptions{RFC822Size: true})
	if err != nil {
		return nil, nil, err
	}
	if sized.RFC822Size <= 0 {
		return nil, nil, tooLargeError{"Cannot determine message size; refusing body download."}
	}
	if sized.RFC822Size > limit {
		return nil, nil, tooLargeError{fmt.Sprintf("Message UID '%d' is %d bytes, which exceeds the %d-byte limit "+
			"(headers and MIME encoding included). Set %s to raise the limit.", uid, sized.RFC822Size, limit, maxMessageEnv)}
	}
	s.allow(limit + textBudget)
	defer s.allow(textBudget)
	m, err := s.fetchOne(uid, &imap.FetchOptions{Flags: true, BodySection: []*imap.FetchItemBodySection{
		{Peek: true, Partial: &imap.SectionPartial{Size: limit + 1}},
	}})
	if err != nil {
		return nil, nil, err
	}
	raw := firstSection(m)
	if int64(len(raw)) > limit {
		return nil, nil, tooLargeError{"Message response exceeds the download limit."}
	}
	return flagNames(m.Flags), raw, nil
}

func flagNames(flags []imap.Flag) []string {
	names := []string{}
	for _, f := range flags {
		names = append(names, string(f))
	}
	return names
}

func (s *session) readEmail(uid imap.UID) (*Email, error) {
	flags, raw, err := s.fetchMessage(uid)
	if err != nil {
		return nil, err
	}
	return buildEmail(fmt.Sprint(uid), flags, raw, ""), nil
}

// open validates the folder, dials and opens it read-only.
func open(folder string) (*session, error) {
	raw, err := mailboxName(folder)
	if err != nil {
		return nil, err
	}
	s, err := dial()
	if err != nil {
		return nil, err
	}
	if _, err := s.examine(raw, true); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func readEmail(uidText, folder string) (*Email, error) {
	uid, err := parseUID(uidText)
	if err != nil {
		return nil, err
	}
	s, err := open(folder)
	if err != nil {
		return nil, err
	}
	defer s.close()
	return s.readEmail(uid)
}

func downloadAttachment(uidText, partNumber, folder string) (*AttachmentContent, error) {
	uid, err := parseUID(uidText)
	if err != nil {
		return nil, err
	}
	s, err := open(folder)
	if err != nil {
		return nil, err
	}
	defer s.close()
	_, raw, err := s.fetchMessage(uid)
	if err != nil {
		return nil, err
	}
	parts, _ := walkMIME(raw)
	for i, part := range parts {
		if fmt.Sprint(i+1) != partNumber {
			continue
		}
		payload, ok := part.payload()
		if !ok {
			return nil, fmt.Errorf("Attachment part '%s' has no content.", partNumber)
		}
		if len(payload) > maxAttachmentBytes {
			return nil, fmt.Errorf("Attachment size (%d bytes) exceeds the %d-byte limit.", len(payload), maxAttachmentBytes)
		}
		name := part.filename()
		if name == "" {
			name = "attachment_" + partNumber
		}
		return &AttachmentContent{name, part.contentType, len(payload), base64.StdEncoding.EncodeToString(payload)}, nil
	}
	return nil, fmt.Errorf("Attachment part '%s' not found in email UID '%d'. Check the part_number from read_email attachment metadata.", partNumber, uid)
}

// sortByTime puts emails in chronological order across time zones; undated ones go last.
func sortByTime(emails []*Email) {
	when := func(e *Email) time.Time {
		t, err := time.Parse(time.RFC3339, e.Date)
		if err != nil { // no zone was given: read it as UTC
			t, err = time.Parse("2006-01-02T15:04:05", e.Date)
		}
		if err != nil {
			t = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		return t
	}
	slices.SortStableFunc(emails, func(a, b *Email) int { return when(a).Compare(when(b)) })
}

func readThread(messageID, folder string) ([]*Email, error) {
	messageID, err := normalizeMessageID(messageID)
	if err != nil {
		return nil, err
	}
	s, err := open(folder)
	if err != nil {
		return nil, err
	}
	defer s.close()

	byHeader := func(key, value string) ([]imap.UID, error) {
		return s.uidSearch(&imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: key, Value: value}}})
	}
	targets, err := byHeader("Message-ID", messageID)
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	if len(targets) > 0 {
		m, err := s.fetchOne(targets[0], &imap.FetchOptions{BodySection: []*imap.FetchItemBodySection{headerSection("References", "In-Reply-To")}})
		if err != nil && !errors.Is(err, errNotFound) {
			return nil, err
		}
		if m != nil {
			header := parseHeader(firstSection(m))
			for _, id := range strings.Fields(header.Get("References")) {
				ids[id] = true
			}
			if id := strings.TrimSpace(header.Get("In-Reply-To")); id != "" {
				ids[id] = true
			}
		}
	}
	delete(ids, messageID)
	related := make([]string, 0, len(ids))
	for id := range ids {
		related = append(related, id)
	}
	slices.Sort(related) // header-derived IDs are attacker-controlled, so cap them
	related = append([]string{messageID}, related[:min(len(related), maxThreadIDs-1)]...)

	all := map[imap.UID]bool{}
	for _, id := range related {
		safe, err := sanitizeMessageID(strings.TrimSpace(id))
		if err != nil {
			continue
		}
		for _, key := range []string{"Message-ID", "References", "In-Reply-To"} {
			uids, err := byHeader(key, safe)
			var status *imap.Error
			if errors.As(err, &status) {
				break
			} else if err != nil {
				return nil, err
			}
			for _, uid := range uids {
				all[uid] = true
			}
		}
		if len(all) > maxThreadMessages {
			return nil, fmt.Errorf("Thread matches more than the limit of %d messages: it exceeds the limit. Use search_emails and read_email to read them individually.", maxThreadMessages)
		}
	}
	uids := make([]imap.UID, 0, len(all))
	for uid := range all {
		uids = append(uids, uid)
	}
	slices.Sort(uids)

	emails := []*Email{}
	for _, uid := range uids {
		mail, err := s.readEmail(uid)
		var large tooLargeError
		if errors.As(err, &large) {
			// Keep the rest of the thread readable: return headers plus a notice.
			var m *imapclient.FetchMessageBuffer
			m, err = s.fetchOne(uid, &imap.FetchOptions{Flags: true, BodySection: []*imap.FetchItemBodySection{
				{Specifier: imap.PartSpecifierHeader, Peek: true, Partial: &imap.SectionPartial{Size: maxHeaderBytes}},
			}})
			if err == nil {
				mail = buildEmail(fmt.Sprint(uid), flagNames(m.Flags), firstSection(m), large.message)
			}
		}
		if errors.Is(err, errNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		emails = append(emails, mail)
	}
	sortByTime(emails)
	return emails, nil
}

func getProfile() (*Profile, error) {
	s, err := dial()
	if err != nil {
		return nil, err
	}
	defer s.close()
	selected, err := s.examine("INBOX", true)
	if err != nil {
		return nil, err
	}
	unseen, err := s.uidSearch(&imap.SearchCriteria{NotFlag: []imap.Flag{imap.FlagSeen}})
	if err != nil {
		return nil, err
	}
	user, _, err := credentials()
	if err != nil {
		return nil, err
	}
	return &Profile{user, envFullName(), selected.NumMessages, len(unseen)}, nil
}

func listFolders() ([]Folder, error) {
	s, err := dial()
	if err != nil {
		return nil, err
	}
	defer s.close()
	list, err := s.List("", "*", nil).Collect()
	if err != nil {
		return nil, err
	}
	folders := []Folder{}
	for _, item := range list {
		folder := Folder{Name: item.Mailbox, RawName: encodeMUTF7(item.Mailbox)}
		data, err := s.Status(item.Mailbox, &imap.StatusOptions{NumMessages: true, NumUnseen: true}).Wait()
		var status *imap.Error
		if err != nil && !errors.As(err, &status) {
			return nil, err
		}
		if err == nil {
			if data.NumMessages != nil {
				folder.MessageCount = *data.NumMessages
			}
			if data.NumUnseen != nil {
				folder.UnseenCount = *data.NumUnseen
			}
		}
		folders = append(folders, folder)
	}
	return folders, nil
}

func listDrafts() ([]EmailSummary, error) {
	s, err := dial()
	if err != nil {
		return nil, err
	}
	defer s.close()
	list, err := s.List("", "*", nil).Collect()
	if err != nil {
		return nil, err
	}
	folder := ""
	for _, item := range list {
		if slices.ContainsFunc(item.Attrs, func(a imap.MailboxAttr) bool { return strings.EqualFold(string(a), `\Drafts`) }) {
			folder = encodeMUTF7(item.Mailbox)
			break
		}
	}
	for i := 0; folder == "" && i < len(list); i++ {
		raw := encodeMUTF7(list[i].Mailbox)
		for _, name := range []string{"Drafts", "임시보관함", "&BCIENA0RBBQ-"} {
			if strings.EqualFold(list[i].Mailbox, name) || strings.EqualFold(raw, name) {
				folder = raw
			}
		}
	}
	if folder == "" {
		return nil, errors.New(`Could not find folder with role '\Drafts'. Use list_folders to see available folders.`)
	}
	selected, err := s.examine(folder, true)
	if err != nil {
		return nil, err
	}
	uids, err := s.uidSearch(&imap.SearchCriteria{})
	if err != nil {
		return nil, err
	}
	slices.Reverse(uids)
	return s.summaries(folder, selected.UIDValidity, uids)
}
