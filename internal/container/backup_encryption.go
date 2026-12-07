//go:build linux

package container

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"cardinal/internal/state"
)

const (
	// EncryptionKeyEnv is the environment variable for the encryption key.
	EncryptionKeyEnv = "CARDINAL_BACKUP_KEY"

	// EncryptionKeyFile is the path to the encryption key file.
	EncryptionKeyFile = ".backup-key"

	// GCMNonceSize is the size of the GCM nonce.
	GCMNonceSize = 12

	// GCMTagSize is the size of the GCM authentication tag.
	GCMTagSize = 16

	// backupFormatV2 — маркер нового формата шифрования:
	// соль + nonce + ciphertext. Старый формат (nonce + ciphertext, ключ
	// из одного SHA-256) читается по-прежнему.
	backupFormatV2 = "CARDBAK2"
	backupFormatV3 = "CARDBAK3"

	backupChunkSize       = 64 << 10
	maxBackupDecryptBytes = 1 << 40 // 1 TiB authenticated plaintext ceiling
	maxLegacyBackupBytes  = 1 << 30 // legacy whole-file GCM compatibility

	// backupSaltSize — размер соли для вывода ключа (KDF).
	backupSaltSize = 16

	// pbkdf2Iterations — число итераций PBKDF2-HMAC-SHA256 (OWASP: 600k).
	pbkdf2Iterations = 600000
)

// BackupEncryptor provides encryption/decryption for backup files.
type BackupEncryptor struct {
	// raw — исходный материал ключа (как задал оператор). Реальный ключ
	// AES выводится из него через KDF с солью, соль хранится в файле.
	raw []byte
}

// NewBackupEncryptor creates a new BackupEncryptor with the given key.
//
// Реальный ключ AES выводится из материала через PBKDF2-HMAC-SHA256 со
// случайной солью (соль — в заголовке файла). Раньше не-32-байтовый ключ
// кодировался ОДНИМ SHA-256: GCM аутентифицирован, но стойкость ключа
// определялась KDF, а перебор паролей шёл на полной скорости SHA-256.
func NewBackupEncryptor(key []byte) (*BackupEncryptor, error) {
	if len(key) == 0 {
		return nil, fmt.Errorf("empty encryption key")
	}
	return &BackupEncryptor{raw: key}, nil
}

// derive выводит ключ AES из материала с заданной солью.
func (e *BackupEncryptor) derive(salt []byte) ([]byte, error) {
	return pbkdf2.Key(sha256.New, string(e.raw), salt, pbkdf2Iterations, 32)
}

// legacyKey воспроизводит старую схему вывода ключа (один SHA-256),
// чтобы старые зашифрованные бэкапы оставались читаемыми.
func (e *BackupEncryptor) legacyKey() []byte {
	if len(e.raw) == 32 {
		return e.raw
	}
	h := sha256.Sum256(e.raw)
	return h[:]
}

// NewBackupEncryptorFromEnv creates a BackupEncryptor from the CARDINAL_BACKUP_KEY env var.
func NewBackupEncryptorFromEnv() (*BackupEncryptor, error) {
	keyStr := os.Getenv(EncryptionKeyEnv)
	if keyStr == "" {
		// Try to load from file
		keyPath := getKeyFilePath()
		if data, err := os.ReadFile(keyPath); err == nil {
			keyStr = strings.TrimSpace(string(data))
		}
	}

	if keyStr == "" {
		return nil, fmt.Errorf("encryption key not found (set %s env var or create %s file)", EncryptionKeyEnv, EncryptionKeyFile)
	}

	// Support hex-encoded keys
	key, err := hex.DecodeString(keyStr)
	if err != nil {
		// Treat as raw string key
		key = []byte(keyStr)
	}

	return NewBackupEncryptor(key)
}

// GenerateEncryptionKey generates a new random 32-byte encryption key.
func GenerateEncryptionKey() ([]byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate encryption key: %w", err)
	}
	return key, nil
}

// SaveEncryptionKey saves an encryption key to the default key file.
func SaveEncryptionKey(key []byte) error {
	keyPath := getKeyFilePath()
	return os.WriteFile(keyPath, []byte(hex.EncodeToString(key)), 0600)
}

func getKeyFilePath() string {
	// Ключ лежит в каталоге состояния (0700), а не в текущем рабочем
	// каталоге: раньше путь был относительным, и файл ключа оказывался
	// там, откуда запустили cardinal (репозиторий, общая папка, образ
	// контейнера) — то есть ключ уезжал в бэкапы и архивы.
	return filepath.Join(state.DataDir(), EncryptionKeyFile)
}

// Encrypt encrypts the input data using AES-256-GCM.
//
// Формат: "CARDBAK2" || salt(16) || nonce(12) || ciphertext+tag.
// Старый формат (nonce || ciphertext) тоже читается — см. Decrypt.
func (e *BackupEncryptor) Encrypt(data []byte) ([]byte, error) {
	salt := make([]byte, backupSaltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("generate salt: %w", err)
	}
	key, err := e.derive(salt)
	if err != nil {
		return nil, fmt.Errorf("derive key: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create GCM: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}

	ciphertext := gcm.Seal(nil, nonce, data, nil)
	out := make([]byte, 0, len(backupFormatV2)+len(salt)+len(nonce)+len(ciphertext))
	out = append(out, backupFormatV2...)
	out = append(out, salt...)
	out = append(out, nonce...)
	out = append(out, ciphertext...)
	return out, nil
}

// Decrypt decrypts the input data using AES-256-GCM.
//
// Понимает оба формата: новый (с солью) и старый (ключ из одного SHA-256).
func (e *BackupEncryptor) Decrypt(data []byte) ([]byte, error) {
	if len(data) >= len(backupFormatV2) && string(data[:len(backupFormatV2)]) == backupFormatV2 {
		rest := data[len(backupFormatV2):]
		if len(rest) < backupSaltSize+GCMNonceSize {
			return nil, fmt.Errorf("ciphertext too short")
		}
		salt := rest[:backupSaltSize]
		key, err := e.derive(salt)
		if err != nil {
			return nil, fmt.Errorf("derive key: %w", err)
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, fmt.Errorf("create cipher: %w", err)
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return nil, fmt.Errorf("create GCM: %w", err)
		}
		nonce := rest[backupSaltSize : backupSaltSize+GCMNonceSize]
		ciphertext := rest[backupSaltSize+GCMNonceSize:]
		return gcm.Open(nil, nonce, ciphertext, nil)
	}

	// Старый формат: nonce || ciphertext, ключ — один SHA-256.
	key := e.legacyKey()
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create GCM: %w", err)
	}

	nonceSize := gcm.NonceSize()
	if len(data) < nonceSize {
		return nil, fmt.Errorf("ciphertext too short")
	}

	nonce, ciphertext := data[:nonceSize], data[nonceSize:]
	return gcm.Open(nil, nonce, ciphertext, nil)
}

// EncryptFile encrypts a file in place using bounded-memory chunked GCM.
func (e *BackupEncryptor) EncryptFile(path string) error {
	in, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("read file: %w", err)
	}
	defer func() { _ = in.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cardinal-enc-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp: %w", err)
	}
	tmpPath := tmp.Name()
	remove := true
	defer func() {
		_ = tmp.Close()
		if remove {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := e.encryptStreamV3(in, tmp); err != nil {
		return fmt.Errorf("encrypt: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename: %w", err)
	}
	remove = false
	return nil
}

// DecryptFile decrypts a file in place. V3 is streamed; legacy V2 remains
// readable with an explicit size ceiling.
func (e *BackupEncryptor) DecryptFile(path string) error {
	in, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("read file: %w", err)
	}
	defer func() { _ = in.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cardinal-dec-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp: %w", err)
	}
	tmpPath := tmp.Name()
	remove := true
	defer func() {
		_ = tmp.Close()
		if remove {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := e.decryptStream(in, tmp); err != nil {
		return fmt.Errorf("decrypt: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename: %w", err)
	}
	remove = false
	return nil
}

// EncryptReader writes the authenticated chunked V3 format with constant
// memory use. Each chunk has a fresh nonce and an index AAD, preventing
// chunk reordering, duplication, and truncation from being accepted.
func (e *BackupEncryptor) EncryptReader(r io.Reader, w io.Writer) error {
	return e.encryptStreamV3(r, w)
}

func (e *BackupEncryptor) encryptStreamV3(r io.Reader, w io.Writer) error {
	salt := make([]byte, backupSaltSize)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	key, err := e.derive(salt)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(w, backupFormatV3); err != nil {
		return err
	}
	if _, err := w.Write(salt); err != nil {
		return err
	}
	buf := make([]byte, backupChunkSize)
	var index uint64
	for {
		n, readErr := io.ReadFull(r, buf)
		if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
			return readErr
		}
		if n > 0 {
			if err := writeEncryptedChunk(w, gcm, index, buf[:n]); err != nil {
				return err
			}
			index++
		}
		if readErr != nil {
			break
		}
	}
	// An authenticated empty terminal record makes truncation detectable.
	return writeEncryptedChunk(w, gcm, index, nil)
}

func writeEncryptedChunk(w io.Writer, gcm cipher.AEAD, index uint64, plaintext []byte) error {
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	aad := make([]byte, 8)
	binary.BigEndian.PutUint64(aad, index)
	ciphertext := gcm.Seal(nil, nonce, plaintext, aad)
	header := make([]byte, 4)
	binary.BigEndian.PutUint32(header, uint32(len(ciphertext)))
	if _, err := w.Write(nonce); err != nil {
		return err
	}
	if _, err := w.Write(header); err != nil {
		return err
	}
	_, err := w.Write(ciphertext)
	return err
}

// DecryptReader decrypts either streamed V3 or bounded legacy V2 input.
func (e *BackupEncryptor) DecryptReader(r io.Reader, w io.Writer) error {
	return e.decryptStream(r, w)
}

func (e *BackupEncryptor) decryptStream(r io.Reader, w io.Writer) error {
	reader := bufio.NewReader(r)
	header, _ := reader.Peek(len(backupFormatV3))
	if string(header) == backupFormatV3 {
		return e.decryptStreamV3(reader, w)
	}
	data, err := io.ReadAll(io.LimitReader(reader, maxLegacyBackupBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxLegacyBackupBytes {
		return fmt.Errorf("legacy encrypted backup exceeds %d bytes", maxLegacyBackupBytes)
	}
	plaintext, err := e.Decrypt(data)
	if err != nil {
		return err
	}
	_, err = w.Write(plaintext)
	return err
}

func (e *BackupEncryptor) decryptStreamV3(r io.Reader, w io.Writer) error {
	magic := make([]byte, len(backupFormatV3))
	if _, err := io.ReadFull(r, magic); err != nil {
		return err
	}
	salt := make([]byte, backupSaltSize)
	if _, err := io.ReadFull(r, salt); err != nil {
		return err
	}
	key, err := e.derive(salt)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	var index uint64
	var total int64
	for {
		nonce := make([]byte, gcm.NonceSize())
		if _, err := io.ReadFull(r, nonce); err != nil {
			return fmt.Errorf("read chunk nonce: %w", err)
		}
		lengthBytes := make([]byte, 4)
		if _, err := io.ReadFull(r, lengthBytes); err != nil {
			return fmt.Errorf("read chunk length: %w", err)
		}
		length := binary.BigEndian.Uint32(lengthBytes)
		if length > backupChunkSize+GCMTagSize {
			return fmt.Errorf("invalid encrypted chunk length %d", length)
		}
		ciphertext := make([]byte, int(length))
		if _, err := io.ReadFull(r, ciphertext); err != nil {
			return fmt.Errorf("read chunk ciphertext: %w", err)
		}
		aad := make([]byte, 8)
		binary.BigEndian.PutUint64(aad, index)
		plaintext, err := gcm.Open(nil, nonce, ciphertext, aad)
		if err != nil {
			return fmt.Errorf("authenticate chunk %d: %w", index, err)
		}
		index++
		if len(plaintext) == 0 {
			var trailing [1]byte
			if n, err := r.Read(trailing[:]); n != 0 || err != io.EOF {
				return fmt.Errorf("trailing data after authenticated backup")
			}
			return nil
		}
		total += int64(len(plaintext))
		if total > maxBackupDecryptBytes {
			return fmt.Errorf("decrypted backup exceeds %d bytes", maxBackupDecryptBytes)
		}
		if _, err := w.Write(plaintext); err != nil {
			return err
		}
	}
}

// IsEncrypted checks if a file appears to be encrypted.
// Encrypted files start with a GCM nonce (12 bytes) followed by ciphertext.
func IsEncrypted(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()

	// Read first 12 bytes (nonce size) + some ciphertext
	header := make([]byte, 32)
	n, err := f.Read(header)
	if err != nil || n < 32 {
		return false, nil
	}

	// Simple heuristic: if the file doesn't start with valid gzip/tar magic,
	// it might be encrypted. This is not perfect but works for common cases.
	if header[0] == 0x1f && header[1] == 0x8b { // gzip magic
		return false, nil
	}

	// Check for tar magic (ustar)
	if n >= 263 && string(header[257:263]) == "ustar" {
		return false, nil
	}

	return true, nil
}

// SecureDelete overwrites a file with random data before deleting it.
func SecureDelete(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}

	size := info.Size()

	// Overwrite with random data
	f, err := os.OpenFile(path, os.O_WRONLY, 0600)
	if err != nil {
		return err
	}

	// Overwrite 3 times
	for i := 0; i < 3; i++ {
		if _, err := f.Seek(0, 0); err != nil {
			_ = f.Close()
			return err
		}

		buf := make([]byte, 4096)
		written := int64(0)
		for written < size {
			toWrite := int64(len(buf))
			if toWrite > size-written {
				toWrite = size - written
			}

			if _, err := rand.Read(buf[:toWrite]); err != nil {
				_ = f.Close()
				return err
			}

			if _, err := f.Write(buf[:toWrite]); err != nil {
				_ = f.Close()
				return err
			}

			written += toWrite
		}

		if err := f.Sync(); err != nil {
			_ = f.Close()
			return err
		}
	}

	_ = f.Close()
	return os.Remove(path)
}
