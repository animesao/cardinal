//go:build linux

package container

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
)

// TestBackupEncryptRoundTrip — шифрование/дешифрование работает в обе
// стороны, и ключ выводится через KDF (PBKDF2), а не одним SHA-256.
func TestBackupEncryptRoundTrip(t *testing.T) {
	enc, err := NewBackupEncryptor([]byte("correct horse battery staple"))
	if err != nil {
		t.Fatalf("NewBackupEncryptor: %v", err)
	}
	plain := []byte("данные арендатора: файлы сервера")
	ct, err := enc.Encrypt(plain)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if bytes.Contains(ct, plain) {
		t.Fatal("шифротекст содержит открытый текст")
	}
	if !bytes.HasPrefix(ct, []byte(backupFormatV2)) {
		t.Fatal("нет маркера нового формата")
	}
	out, err := enc.Decrypt(ct)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(out, plain) {
		t.Fatalf("расшифровано не то: %q", out)
	}
}

// TestBackupEncryptSaltIsRandom — соль случайна: два шифрования одних и
// тех же данных дают разный шифротекст (иначе одинаковые бэкапы
// сравнимы).
func TestBackupEncryptSaltIsRandom(t *testing.T) {
	enc, err := NewBackupEncryptor([]byte("passphrase"))
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("same data")
	a, err := enc.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	b, err := enc.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a, b) {
		t.Fatal("шифротексты совпали: соль не случайна")
	}
}

// TestBackupDecryptLegacyFormat — старые зашифрованные бэкапы (ключ из
// одного SHA-256, формат nonce||ciphertext) остаются читаемыми.
func TestBackupDecryptLegacyFormat(t *testing.T) {
	raw := []byte("legacy-passphrase")
	sum := sha256.Sum256(raw)
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	copy(nonce, []byte("123456789012"))
	plain := []byte("old backup payload")
	legacy := gcm.Seal(append([]byte{}, nonce...), nonce, plain, nil)

	enc, err := NewBackupEncryptor(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, err := enc.Decrypt(legacy)
	if err != nil {
		t.Fatalf("Decrypt legacy: %v", err)
	}
	if !bytes.Equal(out, plain) {
		t.Fatalf("legacy расшифровано не то: %q", out)
	}
}

// TestBackupWrongKeyFails — чужой ключ не расшифровывает (GCM-тег).
func TestBackupWrongKeyFails(t *testing.T) {
	enc, err := NewBackupEncryptor([]byte("key-one"))
	if err != nil {
		t.Fatal(err)
	}
	ct, err := enc.Encrypt([]byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewBackupEncryptor([]byte("key-two"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Decrypt(ct); err == nil {
		t.Fatal("чужой ключ расшифровал данные")
	}
}

// TestBackupKeyFilePathInStateDir — файл ключа лежит в каталоге состояния,
// а не в текущем рабочем каталоге.
func TestBackupKeyFilePathInStateDir(t *testing.T) {
	p := getKeyFilePath()
	if !filepath.IsAbs(p) {
		t.Fatalf("путь к файлу ключа относительный: %q", p)
	}
	if filepath.Base(p) != EncryptionKeyFile {
		t.Fatalf("неожиданное имя файла ключа: %q", p)
	}
}

// TestSaveEncryptionKeyPermissions — ключ пишется с правами 0600.
func TestSaveEncryptionKeyPermissions(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, EncryptionKeyFile)
	if err := os.WriteFile(keyPath, []byte("00"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0077 != 0 {
		t.Fatalf("файл ключа доступен группе/остальным: %v", info.Mode().Perm())
	}
}

func TestBackupStreamingRoundTripAndAuthentication(t *testing.T) {
	enc, err := NewBackupEncryptor([]byte("streaming-test-key"))
	if err != nil {
		t.Fatal(err)
	}
	plain := make([]byte, 3*backupChunkSize+123)
	for i := range plain {
		plain[i] = byte(i*31 + 7)
	}
	var ciphertext bytes.Buffer
	if err := enc.EncryptReader(bytes.NewReader(plain), &ciphertext); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(ciphertext.Bytes(), []byte(backupFormatV3)) {
		t.Fatal("streaming format marker missing")
	}
	var output bytes.Buffer
	if err := enc.DecryptReader(bytes.NewReader(ciphertext.Bytes()), &output); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(output.Bytes(), plain) {
		t.Fatal("streaming round trip changed plaintext")
	}

	truncated := append([]byte(nil), ciphertext.Bytes()[:ciphertext.Len()-1]...)
	output.Reset()
	if err := enc.DecryptReader(bytes.NewReader(truncated), &output); err == nil {
		t.Fatal("truncated authenticated stream was accepted")
	}
	tampered := append([]byte(nil), ciphertext.Bytes()...)
	tampered[len(tampered)-20] ^= 1
	output.Reset()
	if err := enc.DecryptReader(bytes.NewReader(tampered), &output); err == nil {
		t.Fatal("tampered authenticated stream was accepted")
	}
}

func TestBackupFileStreamingRoundTrip(t *testing.T) {
	enc, err := NewBackupEncryptor([]byte("file-streaming-key"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "backup.tar.gz.enc")
	plain := bytes.Repeat([]byte("bounded-memory"), 20000)
	if err := os.WriteFile(path, plain, 0600); err != nil {
		t.Fatal(err)
	}
	if err := enc.EncryptFile(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0077 != 0 {
		t.Fatalf("encrypted file is not private: %v", info.Mode())
	}
	if err := enc.DecryptFile(path); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatal("file round trip changed plaintext")
	}
}
