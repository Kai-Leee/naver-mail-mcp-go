package server

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
)

// There is deliberately no permanent delete. A bare EXPUNGE or CLOSE is never
// sent: either would also purge messages another client had flagged \Deleted.
// Nothing here runs in parallel or retries a change.

const (
	trashFolder = "Deleted Messages"
	maxUIDs     = 100
	tokenTTL    = 300 * time.Second
)

var (
	clock    = time.Now
	tokensMu sync.Mutex
	tokens   = map[string]pendingToken{} // process memory only, single use
)

type pendingToken struct {
	binding string
	expires time.Time
}

func checkName(name string) error {
	if name == "" || strings.ContainsFunc(name, func(r rune) bool { return r == '\\' || r < 32 || r >= 127 && r < 160 }) {
		return errors.New("Invalid folder name: empty, or contains control characters or a backslash.")
	}
	return sanitizeFolder(name)
}

func checkUIDs(values []string) ([]imap.UID, error) {
	if len(values) == 0 || len(values) > maxUIDs {
		return nil, fmt.Errorf("uids must contain between 1 and %d entries.", maxUIDs)
	}
	var uids []imap.UID
	for _, value := range values {
		uid, err := parseUID(value)
		if err != nil || value != fmt.Sprint(uid) {
			return nil, fmt.Errorf("Invalid UID '%s': one positive integer per entry, no ranges or wildcards.", value)
		}
		if !slices.Contains(uids, uid) {
			uids = append(uids, uid)
		}
	}
	return uids, nil
}

// folderNames returns the raw (modified UTF-7) names.
func (s *session) folderNames() ([]string, error) {
	list, err := s.List("", "*", nil).Collect()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, item := range list {
		names = append(names, encodeMUTF7(item.Mailbox))
	}
	return names, nil
}

func findFolder(names []string, name string) string {
	if slices.Contains(names, name) {
		return name
	}
	for _, raw := range names {
		if decoded, err := decodeMUTF7(raw); err == nil && decoded == name {
			return raw
		}
	}
	return ""
}

func resolveFolder(names []string, name string) (string, error) {
	if err := checkName(name); err != nil {
		return "", err
	}
	raw := findFolder(names, name)
	if raw == "" {
		return "", fmt.Errorf("Folder '%s' not found. Use list_folders to see available folders.", name)
	}
	return raw, checkName(raw)
}

// --- log ---

// logCell removes separators and defuses spreadsheet formulas.
func logCell(value string) string {
	text := strings.Map(func(r rune) rune {
		if r < 32 || r >= 127 && r < 160 || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, value)
	if trimmed := strings.TrimLeft(text, " \u00a0\u3000"); trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return "'" + text
	}
	return text
}

type logRow struct{ action, source, destination, uid, newUID, messageID, result string }

func writeLog(rows ...logRow) error {
	directory := os.Getenv(logDirEnv)
	if directory == "" {
		directory = "~/.local/state/naver-mail-mcp"
	}
	directory, err := expandHome(directory)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	now := time.Now()
	path := filepath.Join(directory, "naver-mail-organize-"+now.Format("20060102")+".tsv")
	file, err := openNoFollow(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := file.Chmod(0o600); err != nil {
		return err
	}
	var text strings.Builder
	for _, r := range rows {
		cells := []string{now.Format("2006-01-02T15:04:05-07:00"), r.action, r.source, r.destination, r.uid, r.newUID, r.messageID, r.result}
		for i := range cells {
			cells[i] = logCell(cells[i])
		}
		text.WriteString(strings.Join(cells, "\t") + "\n")
	}
	if _, err := file.WriteString(text.String()); err != nil {
		return err
	}
	return file.Sync()
}

func expandHome(path string) (string, error) {
	if path != "~" && (len(path) < 2 || path[0] != '~' || !os.IsPathSeparator(path[1])) {
		return path, nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, strings.TrimPrefix(path, "~")), err
}

// --- operations ---

func createFolder(name string) (map[string]any, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	s, err := dial()
	if err != nil {
		return nil, err
	}
	defer s.close()
	names, err := s.folderNames()
	if err != nil {
		return nil, err
	}
	raw := name
	if !isMUTF7(name) {
		raw = encodeMUTF7(name)
	}
	existing := findFolder(names, name)
	if existing == "" {
		existing = findFolder(names, raw)
	}
	if existing != "" {
		return map[string]any{"created": false, "raw_name": existing, "message": "Folder already exists."}, nil
	}
	row := func(result string) logRow { return logRow{action: "create_folder", destination: raw, result: result} }
	if err := writeLog(row("intent")); err != nil {
		return nil, err
	}
	result := map[string]any{"created": true, "raw_name": raw, "message": "Folder created."}
	outcome := "ok"
	if err := s.Create(wire(raw), nil).Wait(); err != nil {
		var status *imap.Error
		if !errors.As(err, &status) || status.Code != imap.ResponseCodeAlreadyExists {
			_ = writeLog(row("failed"))
			return nil, fmt.Errorf("Failed to create folder '%s': %w", name, err)
		}
		result["created"], result["message"], outcome = false, "Folder already exists.", "already exists"
	}
	if writeLog(row(outcome)) != nil {
		result["warning"] = "The result could not be written to the log."
	}
	return result, nil
}

type previewMessage struct {
	UID       string `json:"uid"`
	From      string `json:"from"`
	Subject   string `json:"subject"`
	Date      string `json:"date"`
	MessageID string `json:"message_id"`
}

type itemResult struct {
	UID    string `json:"uid"`
	Status string `json:"status"`
	NewUID string `json:"new_uid"`
	Detail string `json:"detail"`
}

// previews requires every UID to exist. parallel is for dry runs only.
func (s *session) previews(folder string, uidValidity uint32, uids []imap.UID, parallel bool) ([]previewMessage, error) {
	options := &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{headerSection("From", "Subject", "Date", "Message-ID")}}
	found := map[imap.UID][]byte{} // presence matters: a header section may be empty
	if parallel {
		messages, err := s.batchFetch(folder, uidValidity, uids, options)
		if err != nil {
			return nil, err
		}
		for uid, m := range messages {
			found[uid] = firstSection(m)
		}
	} else {
		messages, err := s.Fetch(imap.UIDSetNum(uids...), options).Collect()
		if err != nil {
			return nil, err
		}
		var absent []imap.UID
		for _, m := range messages {
			found[m.UID] = firstSection(m)
		}
		for _, uid := range uids {
			if _, ok := found[uid]; !ok {
				absent = append(absent, uid)
			}
		}
		if err := s.requireGone(absent); err != nil {
			return nil, err
		}
	}
	out := []previewMessage{}
	var missing []string
	for _, uid := range uids {
		raw, ok := found[uid]
		if !ok {
			missing = append(missing, fmt.Sprint(uid))
			continue
		}
		header := parseHeader(raw)
		out = append(out, previewMessage{
			UID: fmt.Sprint(uid), From: field(header.Get("From")),
			Subject: field(header.Get("Subject")), Date: parseDate(header.Get("Date")),
			MessageID: strings.TrimSpace(field(header.Get("Message-ID"))),
		})
	}
	if missing != nil {
		return nil, fmt.Errorf("UIDs not found in this folder: %s. Nothing was changed.", strings.Join(missing, ", "))
	}
	return out, nil
}

func uidString(set imap.NumSet) string {
	if set == nil {
		return ""
	}
	if uids, ok := set.(imap.UIDSet); ok && len(uids) == 0 {
		return ""
	}
	return set.String()
}

// applyOne changes one message; status is ok, failed or unknown.
func (s *session) applyOne(uid imap.UID, destination, action string, move bool) (status, newUID, detail string) {
	set := imap.UIDSetNum(uid)
	seen := action == "mark_read" || action == "mark_unread"
	classify := func(err error) (string, string, string) {
		var response *imap.Error
		if !errors.As(err, &response) {
			return "unknown", "", "connection lost: " + err.Error()
		}
		// On the COPY path a BAD reply can leave a copy behind, so the outcome is unknown.
		if response.Type == imap.StatusResponseTypeNo || seen || move {
			return "failed", "", err.Error()
		}
		return "unknown", "", err.Error()
	}
	store := func(op imap.StoreFlagsOp, flag imap.Flag) error {
		return s.Store(set, &imap.StoreFlags{Op: op, Silent: true, Flags: []imap.Flag{flag}}, nil).Close()
	}
	if seen {
		op := imap.StoreFlagsAdd
		if action == "mark_unread" {
			op = imap.StoreFlagsDel
		}
		if err := store(op, imap.FlagSeen); err != nil {
			return classify(err)
		}
		return "ok", "", ""
	}
	if move {
		data, err := s.Move(set, wire(destination)).Wait()
		if err != nil {
			return classify(err)
		}
		return "ok", uidString(data.DestUIDs), ""
	}
	data, err := s.Copy(set, wire(destination)).Wait()
	if err != nil {
		var response *imap.Error
		if errors.As(err, &response) && response.Type == imap.StatusResponseTypeNo {
			return "failed", "", "copy failed; original untouched"
		}
		return classify(err)
	}
	newUID = uidString(data.DestUIDs)
	const remains = "copied, but the original remains in the source folder"
	err = store(imap.StoreFlagsAdd, imap.FlagDeleted)
	if err == nil {
		if err = s.UIDExpunge(set).Close(); err != nil {
			var response *imap.Error
			if errors.As(err, &response) {
				_ = store(imap.StoreFlagsDel, imap.FlagDeleted)
			}
		}
	}
	if err != nil {
		var response *imap.Error
		if !errors.As(err, &response) {
			return "unknown", newUID, "connection lost: " + err.Error()
		}
		return "failed", newUID, remains
	}
	return "ok", newUID, ""
}

// organize previews or executes move, trash, mark_read and mark_unread.
func organize(action string, values []string, folder, toFolder string, dryRun bool, token string) (map[string]any, error) {
	uids, err := checkUIDs(values)
	if err != nil {
		return nil, err
	}
	if !dryRun && token == "" {
		return nil, errors.New("confirm_token is required. Run with dry_run=true first.")
	}
	seen := action == "mark_read" || action == "mark_unread"
	if err := checkName(folder); err != nil {
		return nil, err
	}
	if !seen {
		if err := checkName(toFolder); err != nil {
			return nil, err
		}
	}
	s, err := dial()
	if err != nil {
		return nil, err
	}
	defer s.close()
	names, err := s.folderNames()
	if err != nil {
		return nil, err
	}
	source, err := resolveFolder(names, folder)
	if err != nil {
		return nil, err
	}
	destination, move := "", false
	if !seen {
		if destination, err = resolveFolder(names, toFolder); err != nil {
			return nil, err
		}
		if action == "trash" && source == findFolder(names, trashFolder) {
			return nil, errors.New("Source is already the trash; refusing, to avoid permanent deletion.")
		}
		if source == destination || strings.EqualFold(source, "INBOX") && strings.EqualFold(destination, "INBOX") {
			return nil, errors.New("Source and destination folders are the same.")
		}
		caps, err := s.Capability().Wait()
		if err != nil {
			return nil, err
		}
		if move = caps.Has(imap.CapMove); !move && !caps.Has(imap.CapUIDPlus) {
			return nil, errors.New("Server supports neither MOVE nor UIDPLUS; refusing to move messages.")
		}
	}
	selected, err := s.examine(source, dryRun)
	if err != nil {
		return nil, err
	}
	if selected.UIDValidity == 0 {
		return nil, errors.New("Server did not report UIDVALIDITY; refusing to act on UIDs.")
	}
	sorted := slices.Sorted(slices.Values(uids))
	binding := fmt.Sprintf("%q %q %q %v %d", action, source, destination, sorted, selected.UIDValidity)
	if !dryRun {
		tokensMu.Lock()
		stored, ok := tokens[token]
		delete(tokens, token)
		tokensMu.Unlock()
		if !ok || stored.binding != binding || stored.expires.Before(clock()) {
			return nil, errors.New("Invalid, used or expired confirm_token. Run with dry_run=true again.")
		}
	}
	messages, err := s.previews(source, selected.UIDValidity, uids, dryRun)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"action": action, "folder": source, "to_folder": destination, "count": len(messages), "dry_run": dryRun}
	if dryRun {
		raw := make([]byte, 16)
		rand.Read(raw) // never fails
		token := base64.RawURLEncoding.EncodeToString(raw)
		now := clock()
		tokensMu.Lock()
		for old, p := range tokens {
			if p.expires.Before(now) {
				delete(tokens, old)
			}
		}
		tokens[token] = pendingToken{binding, now.Add(tokenTTL)}
		tokensMu.Unlock()
		out["messages"], out["confirm_token"], out["expires_in_seconds"] = messages, token, int(tokenTTL.Seconds())
		return out, nil
	}

	row := func(m previewMessage, newUID, result string) logRow {
		return logRow{action, source, destination, m.UID, newUID, m.MessageID, result}
	}
	// If the intent cannot be recorded, nothing is changed.
	var intent []logRow
	for _, m := range messages {
		intent = append(intent, row(m, "", "intent"))
	}
	if err := writeLog(intent...); err != nil {
		return nil, err
	}
	results := []itemResult{}
	counts := map[string]int{}
	warning := ""
	for i, m := range messages {
		status, newUID, detail := s.applyOne(uids[i], destination, action, move)
		results = append(results, itemResult{m.UID, status, newUID, detail})
		counts[status]++
		if writeLog(row(m, newUID, strings.TrimSpace(status+" "+detail))) != nil {
			warning = "Stopped: the result could not be written to the log."
			break
		}
		if status == "unknown" {
			warning = "Stopped: check the folders before retrying."
			break
		}
	}
	out["succeeded"], out["failed"], out["unknown"] = counts["ok"], counts["failed"], counts["unknown"]
	out["not_attempted"] = len(messages) - len(results)
	out["complete"] = counts["ok"] == len(messages) && warning == ""
	out["warning"], out["results"] = warning, results
	return out, nil
}
