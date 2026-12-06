package serviceauth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

func UserToken(master string, userID int64) string {
	h := hmac.New(sha256.New, []byte(master))
	h.Write([]byte("telegram-user:" + strconv.FormatInt(userID, 10)))
	return hex.EncodeToString(h.Sum(nil))
}

func AllowedUsers() ([]int64, error) {
	value := os.Getenv("TELEGRAM_ALLOWED_USER_IDS")
	if value == "" {
		values, err := godotenv.Read(".env")
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		value = values["TELEGRAM_ALLOWED_USER_IDS"]
	}
	var ids []int64
	seen := map[int64]bool{}
	for _, part := range strings.Split(value, ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || id <= 0 {
			return nil, errors.New("set TELEGRAM_ALLOWED_USER_IDS to comma-separated positive numeric IDs")
		}
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	return ids, nil
}

func Token() (string, error) {
	if value := os.Getenv("OTSOOS_SERVICE_TOKEN"); value != "" {
		return value, nil
	}
	values, err := godotenv.Read(".env")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if value := values["OTSOOS_SERVICE_TOKEN"]; value != "" {
		return value, nil
	}
	return LocalToken()
}

func LocalURL() string {
	if value := os.Getenv("OTSOOS_SERVICE_URL"); value != "" {
		return value
	}
	values, err := godotenv.Read(".env")
	if err == nil && values["OTSOOS_SERVICE_URL"] != "" {
		return values["OTSOOS_SERVICE_URL"]
	}
	base, err := os.UserConfigDir()
	if err == nil {
		if data, err := os.ReadFile(filepath.Join(base, "otsoos", "task-service", "endpoint")); err == nil {
			return strings.TrimSpace(string(data))
		}
	}
	return "http://127.0.0.1:8080"
}

func SetLocalURL(value string) error {
	base, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(base, "otsoos", "task-service")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "endpoint"), []byte(value), 0600)
}

func LocalToken() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "otsoos", "task-service")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "token")
	if data, err := os.ReadFile(path); err == nil {
		token := strings.TrimSpace(string(data))
		if token == "" {
			return "", errors.New("empty local service token")
		}
		return token, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(key[:])
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		data, readErr := os.ReadFile(path)
		return strings.TrimSpace(string(data)), readErr
	}
	if err != nil {
		return "", err
	}
	if _, err = f.WriteString(token); err != nil {
		f.Close()
		return "", err
	}
	if err = f.Close(); err != nil {
		return "", err
	}
	return token, nil
}
