package server

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	maxMessageEnv = "NAVER_MAIL_MAX_MESSAGE_MB"
	organizeEnv   = "NAVER_MAIL_ORGANIZE"
	saveDirEnv    = "NAVER_MAIL_SAVE_DIR"
	logDirEnv     = "ORGANIZE_LOG_DIR"
)

func isOrganize() bool { return os.Getenv(organizeEnv) == "1" }

func saveDir() string { return strings.TrimSpace(os.Getenv(saveDirEnv)) }

// maxMessageBytes is the largest encoded message (headers included) to download.
func maxMessageBytes() (int64, error) {
	raw := strings.TrimSpace(os.Getenv(maxMessageEnv))
	if raw == "" {
		return 50 << 20, nil
	}
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || n < 1 || n > 1<<20 {
		return 0, fmt.Errorf("%s must be a positive integer (MiB), got '%s'.", maxMessageEnv, raw)
	}
	return int64(n) << 20, nil
}
