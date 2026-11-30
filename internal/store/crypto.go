package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/crypto/scrypt"
)

func decodeKey(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		key, err := encoding.DecodeString(value)
		if err == nil && len(key) == 32 {
			return key, nil
		}
	}
	return nil, errors.New("master key must be 32 bytes encoded as base64")
}

// LoadMasterKey uses the same precedence and file encoding as the Node backend.
func LoadMasterKey(dataDir, envValue string) ([]byte, error) {
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, err
	}
	if envValue != "" {
		return decodeKey(envValue)
	}
	path := filepath.Join(dataDir, "master.key")
	readKey := func() ([]byte, error) {
		value, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		return decodeKey(string(value))
	}
	key, err := readKey()
	if !errors.Is(err, os.ErrNotExist) {
		return key, err
	}
	info, err := os.Stat(filepath.Join(dataDir, "mcp-shell.db"))
	if err == nil && info.Size() > 0 {
		return nil, errors.New("existing mcp-shell.db has no master.key; restore the original key or set MASTER_KEY")
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key = make([]byte, 32)
	if _, err = rand.Read(key); err != nil {
		return nil, err
	}
	temp, err := os.CreateTemp(dataDir, ".master-key-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(temp.Name())
	_, err = temp.WriteString(base64.StdEncoding.EncodeToString(key))
	if err == nil {
		err = temp.Sync()
	}
	closeErr := temp.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	// Publish the complete file without replacing a key from a concurrent start.
	if err = os.Link(temp.Name(), path); errors.Is(err, os.ErrExist) {
		return readKey()
	}
	if err != nil {
		return nil, err
	}
	return key, nil
}

func Encrypt(key []byte, plain string) (string, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err = rand.Read(iv); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, iv, []byte(plain), nil)
	end := len(sealed) - gcm.Overhead()
	encode := base64.StdEncoding.EncodeToString
	return strings.Join([]string{"v1", encode(iv), encode(sealed[end:]), encode(sealed[:end])}, ":"), nil
}

func Decrypt(key []byte, payload string) (string, error) {
	parts := strings.Split(payload, ":")
	if len(parts) != 4 || parts[0] != "v1" {
		return "", errors.New("unsupported ciphertext format")
	}
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	decode := base64.StdEncoding.DecodeString
	iv, errIV := decode(parts[1])
	tag, errTag := decode(parts[2])
	ct, errCT := decode(parts[3])
	if errIV != nil || errTag != nil || errCT != nil || len(iv) != gcm.NonceSize() || len(tag) != gcm.Overhead() {
		return "", errors.New("invalid ciphertext format")
	}
	plain, err := gcm.Open(nil, iv, append(ct, tag...), nil)
	return string(plain), err
}

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("AES-256-GCM requires a 32-byte key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func RandomToken(n int) (string, error) {
	bytes := make([]byte, n)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(bytes), nil
}

func tokenHash(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}

func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	hash, err := scrypt.Key([]byte(password), salt, 16384, 8, 1, 64)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("scrypt$16384$8$1$%s$%s", base64.StdEncoding.EncodeToString(salt), base64.StdEncoding.EncodeToString(hash)), nil
}

func VerifyPassword(password, stored string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 6 || parts[0] != "scrypt" {
		return false
	}
	n, errN := strconv.Atoi(parts[1])
	r, errR := strconv.Atoi(parts[2])
	p, errP := strconv.Atoi(parts[3])
	salt, errSalt := base64.StdEncoding.DecodeString(parts[4])
	want, errHash := base64.StdEncoding.DecodeString(parts[5])
	if errN != nil || errR != nil || errP != nil || errSalt != nil || errHash != nil || len(want) == 0 ||
		n < 2 || n > 1<<20 || r < 1 || r > 32 || p < 1 || p > 16 || int64(n)*int64(r) > 1<<19 {
		return false
	}
	got, err := scrypt.Key([]byte(password), salt, n, r, p, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}
