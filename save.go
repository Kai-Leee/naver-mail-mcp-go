package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	maxSaveUIDs     = 50
	maxSavedPerMail = 200
	maxListedFiles  = 50
	savedMarker     = ".saved.json"
)

var maxSaveBytes = int64(500 << 20) // written per save_emails call

// safeName makes one path component: no separators, "..", control characters or leading dot.
func safeName(name, fallback string, maxBytes int) string {
	name = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.C, r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, norm.NFC.String(name))
	name = strings.NewReplacer("/", "_", `\`, "_", ":", "_", "..", "_").Replace(name)
	if name = strings.Trim(name, " ."); name == "" {
		name = fallback
	}
	suffix := filepath.Ext(name)
	if len(suffix) > 20 {
		suffix = ""
	}
	stem := strings.TrimSuffix(name, suffix)
	if limit := maxBytes - len(suffix); len(stem) > limit {
		for limit > 0 && !utf8.RuneStart(stem[limit]) {
			limit--
		}
		stem = stem[:limit]
	}
	if out := strings.Trim(stem+suffix, " ."); out != "" {
		return out
	}
	return fallback
}

// writeNew creates a new file, adding _2, _3, ... instead of ever overwriting.
var writeNew = func(directory, name string, data []byte) error {
	suffix := filepath.Ext(name)
	stem := strings.TrimSuffix(name, suffix)
	for number := 1; number < 1000; number++ {
		candidate := name
		if number > 1 {
			candidate = fmt.Sprintf("%s_%d%s", stem, number, suffix)
		}
		file, err := os.OpenFile(filepath.Join(directory, candidate), os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		} else if err != nil {
			return err
		}
		_, err = file.Write(data)
		return errors.Join(file.Chmod(0o600), err, file.Close())
	}
	return fmt.Errorf("Too many files named %s", name)
}

func saveRoot() (string, error) {
	root, err := expandHome(saveDir())
	if err != nil || saveDir() == "" || !filepath.IsAbs(root) {
		return "", fmt.Errorf("%s must be set to an absolute path.", saveDirEnv)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(root)
}

type savedFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

type savedIdentity struct {
	Account     string `json:"account"` // hash: another account's UIDs are other messages
	Folder      string `json:"folder"`
	UIDValidity string `json:"uidvalidity"`
	UID         string `json:"uid"`
}

type marker struct {
	savedIdentity
	Attachments *bool `json:"attachments"`
}

// listFiles never follows symlinks.
func listFiles(directory string) []savedFile {
	files := []savedFile{}
	_ = filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() && entry.Name() != savedMarker {
			if info, err := entry.Info(); err == nil {
				files = append(files, savedFile{path, info.Size()})
			}
		}
		return nil
	})
	return files
}

// addFiles lists at most maxListedFiles; file_count tells when there are more.
func addFiles(result map[string]any, directory string) {
	files := listFiles(directory)
	if len(files) > maxListedFiles {
		result["file_count"] = len(files)
		files = files[:maxListedFiles]
	}
	result["files"] = files
}

// matches also accepts markers written before they recorded an account.
func (m marker) matches(identity savedIdentity) bool {
	if m.Account == "" {
		m.Account = identity.Account
	}
	return m.savedIdentity == identity
}

func findSaved(root string, identity savedIdentity, includeAttachments bool) (string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") || !entry.IsDir() { // a symlink is not a dir here
			continue
		}
		path := filepath.Join(root, entry.Name())
		file, err := os.OpenFile(filepath.Join(path, savedMarker), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			continue
		}
		var m marker
		err = json.NewDecoder(file).Decode(&m)
		file.Close()
		if err == nil && m.Attachments != nil && m.matches(identity) && (*m.Attachments || !includeAttachments) {
			return path, nil
		}
	}
	return "", nil
}

func accountHash(user string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(user)))
	return hex.EncodeToString(sum[:8])
}

func oneLine(value string) string { return strings.Join(strings.Fields(value), " ") }

func (s *session) saveOne(root string, identity savedIdentity, includeAttachments bool, budget *int64) (result map[string]any, err error) {
	uid, err := parseUID(identity.UID)
	if err != nil {
		return nil, err
	}
	flags, raw, err := s.fetchMessage(uid)
	if err != nil {
		return nil, err
	}
	mail := buildEmail(identity.UID, flags, raw, "")
	subject := oneLine(mail.Subject)
	if subject == "" {
		subject = "(제목 없음)"
	}
	header := []string{
		"# " + subject, "",
		"- From: " + oneLine(mail.FromAddress),
		"- To: " + oneLine(strings.Join(mail.ToAddresses, ", ")),
		"- Cc: " + oneLine(strings.Join(mail.CcAddresses, ", ")),
		"- Date: " + oneLine(mail.Date),
		"- Message-ID: " + oneLine(mail.MessageID),
		fmt.Sprintf("- Folder: %s, UID: %s", identity.Folder, identity.UID),
		"- Body source: " + mail.BodyTextSource, "", "",
	}
	date := "0000-00-00"
	if len(mail.Date) >= 10 {
		date = mail.Date[:10]
	}
	base := fmt.Sprintf("%s_%s_%s", safeName(date, "0000-00-00", 200), identity.UID, safeName(mail.Subject, "no-subject", 100))

	temp, err := os.MkdirTemp(root, ".tmp-") // 0700; ignored if left behind
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(temp)
		}
	}()
	spent := int64(0)
	write := func(directory, name string, data []byte) error {
		if spent+int64(len(data)) > *budget {
			return fmt.Errorf("Saving this message would exceed the %d-byte limit for one call.", maxSaveBytes)
		}
		spent += int64(len(data))
		return writeNew(directory, name, data)
	}
	if err := write(temp, "message.md", []byte(strings.Join(header, "\n")+mail.BodyText+"\n")); err != nil {
		return nil, err
	}
	if mail.BodyHTML != "" {
		// The BOM overrides a stale charset declaration inside the original HTML.
		if err := write(temp, "body.html", []byte("\ufeff"+mail.BodyHTML)); err != nil {
			return nil, err
		}
	}
	parts, _ := walkMIME(raw)
	warnings := []string{}
	folder := filepath.Join(temp, "attachments")
	saved := 0
	for i, part := range parts {
		if !includeAttachments || !part.isAttachment() {
			continue
		}
		number := i + 1 // the part_number of read_email and download_attachment
		fallback := fmt.Sprintf("attachment_%d", number)
		name := part.filename()
		if name == "" {
			name = fallback
		}
		payload, ok := part.payload()
		if !ok && part.contentType == "message/rfc822" {
			payload, ok = part.body, true
			if !strings.HasSuffix(strings.ToLower(name), ".eml") {
				name += ".eml"
			}
		}
		if !ok {
			warnings = append(warnings, fmt.Sprintf("Part %d has no content and was not saved.", number))
			continue
		}
		if saved == maxSavedPerMail {
			warnings = append(warnings, fmt.Sprintf("Only the first %d attachments were saved.", maxSavedPerMail))
			break
		}
		if saved == 0 {
			if err := os.Mkdir(folder, 0o700); err != nil {
				return nil, err
			}
		}
		saved++
		if err := write(folder, safeName(name, fallback, 200), payload); err != nil {
			return nil, err
		}
	}
	data, err := json.Marshal(marker{identity, &includeAttachments})
	if err != nil {
		return nil, err
	}
	if err := writeNew(temp, savedMarker, data); err != nil {
		return nil, err
	}
	final := filepath.Join(root, base)
	for number := 2; ; number++ {
		if _, err := os.Lstat(final); errors.Is(err, fs.ErrNotExist) {
			break
		} else if err != nil {
			return nil, err
		}
		final = filepath.Join(root, fmt.Sprintf("%s_%d", base, number))
	}
	if err := os.Rename(temp, final); err != nil {
		return nil, err
	}
	*budget -= spent
	result = map[string]any{"uid": identity.UID, "status": "saved", "path": final, "warnings": warnings}
	addFiles(result, final)
	return result, nil
}

// lockDirectory makes other saves wait, including those of other server processes,
// so that two of them cannot both find a message missing and save it twice.
func lockDirectory(path string) (unlock func() error, err error) {
	directory, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(directory.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		directory.Close()
		return nil, fmt.Errorf("Cannot lock the save directory: %w", err)
	}
	return directory.Close, nil
}

func saveEmails(values []string, folder string, includeAttachments bool) (map[string]any, error) {
	if len(values) > maxSaveUIDs {
		return nil, fmt.Errorf("uids must contain at most %d entries.", maxSaveUIDs)
	}
	uids, err := checkUIDs(values)
	if err != nil {
		return nil, err
	}
	raw, err := mailboxName(folder)
	if err != nil {
		return nil, err
	}
	root, err := saveRoot()
	if err != nil {
		return nil, err
	}
	unlock, err := lockDirectory(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	s, err := dial()
	if err != nil {
		return nil, err
	}
	defer s.close()
	selected, err := s.examine(raw, true)
	if err != nil {
		return nil, err
	}
	if selected.UIDValidity == 0 {
		return nil, errors.New("Server did not report UIDVALIDITY; refusing to act on UIDs.")
	}
	user, _, err := credentials()
	if err != nil {
		return nil, err
	}
	account := accountHash(user)
	budget := maxSaveBytes
	results := []map[string]any{}
	counts := map[string]int{}
	for _, uid := range uids {
		identity := savedIdentity{account, raw, fmt.Sprint(selected.UIDValidity), fmt.Sprint(uid)}
		var result map[string]any
		existing, err := findSaved(root, identity, includeAttachments)
		if err == nil && existing != "" {
			result = map[string]any{"uid": identity.UID, "status": "already_saved", "path": existing}
			addFiles(result, existing)
		} else if err == nil {
			result, err = s.saveOne(root, identity, includeAttachments, &budget)
		}
		if err != nil { // one bad message must not stop the rest
			result = map[string]any{"uid": identity.UID, "status": "failed", "error": err.Error()}
		}
		counts[result["status"].(string)]++
		results = append(results, result)
	}
	return map[string]any{
		"folder": raw, "saved": counts["saved"], "already_saved": counts["already_saved"],
		"failed": counts["failed"], "results": results,
	}, nil
}
