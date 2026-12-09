package media

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	fileMagic           = "ONEIMGENC\x01"
	maxStoredSize       = MaxUploadBytes + 64
	temporaryNamePrefix = ".stage-"
)

var (
	errInvalidKey      = errors.New("invalid media key")
	errInvalidObject   = errors.New("invalid media object")
	errInvalidMediaKey = errors.New("media encryption key is empty")
)

type LocalStore struct {
	root      *os.Root
	aead      cipher.AEAD
	streamKey [32]byte
}

func NewLocalStore(directory, configSecret string) (*LocalStore, error) {
	if directory == "" {
		return nil, errors.New("media directory is empty")
	}
	directory, err := filepath.Abs(directory)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	directory, err = filepath.EvalSymlinks(directory)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	store := &LocalStore{root: root}
	if secret := strings.TrimSpace(configSecret); secret != "" {
		store.streamKey = sha256.Sum256([]byte("oneimg:file-storage:dare-v2:" + secret))
		key := sha256.Sum256([]byte("oneimg:file-storage:v1:" + secret))
		block, err := aes.NewCipher(key[:])
		if err != nil {
			_ = root.Close()
			return nil, err
		}
		store.aead, err = cipher.NewGCM(block)
		if err != nil {
			_ = root.Close()
			return nil, err
		}
	}
	return store, nil
}

func (s *LocalStore) Close() error {
	return s.root.Close()
}

// Put stages the bytes next to their destination. Linking the fully synced
// file publishes it atomically without overwriting an existing object.
func (s *LocalStore) Put(ctx context.Context, key string, data []byte, encrypt bool) (int64, error) {
	return s.put(ctx, key, data, encrypt, MaxUploadBytes)
}

func (s *LocalStore) PutPrivate(ctx context.Context, key string, encoded []byte, maxBytes int64) (int64, error) {
	return s.put(ctx, key, encoded, false, maxBytes)
}

func (s *LocalStore) put(ctx context.Context, key string, data []byte, encrypt bool, maxBytes int64) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if len(data) == 0 || int64(len(data)) > maxBytes {
		return 0, ErrFileTooLarge
	}
	if encrypt {
		var err error
		data, err = s.EncodeStored(data)
		if err != nil {
			return 0, err
		}
	}
	return s.PutPrivateReader(ctx, key, bytes.NewReader(data), int64(len(data)))
}

func (s *LocalStore) PutPrivateReader(ctx context.Context, key string, data io.Reader, size int64) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if size <= 0 {
		return 0, ErrFileTooLarge
	}
	dir, name, err := s.openParent(key, true)
	if err != nil {
		return 0, err
	}
	defer dir.Close()

	stage := stageName(name)
	file, err := dir.OpenFile(stage, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return 0, err
	}
	defer dir.Remove(stage)
	written, writeErr := io.Copy(file, io.LimitReader(data, size+1))
	if writeErr == nil && written != size {
		writeErr = io.ErrShortWrite
	}
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := linkObject(dir, stage, name); err != nil {
		return 0, err
	}
	if err := errors.Join(dir.Remove(stage), syncDirectory(dir)); err != nil {
		rollbackErr := dir.Remove(name)
		return 0, errors.Join(err, rollbackErr)
	}
	return written, nil
}

func (s *LocalStore) Read(ctx context.Context, key string) ([]byte, error) {
	data, err := s.ReadStored(ctx, key)
	if err != nil {
		return nil, err
	}
	return s.DecodeStored(data)
}

func (s *LocalStore) ReadStored(ctx context.Context, key string) ([]byte, error) {
	return s.readStored(ctx, key, maxStoredSize)
}

func (s *LocalStore) ReadPrivate(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	return s.readStored(ctx, key, maxBytes)
}

func (s *LocalStore) readStored(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := s.OpenPrivate(key)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := readLimited(file, maxBytes)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *LocalStore) OpenPrivate(key string) (*os.File, error) {
	dir, name, err := s.openParent(key, false)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	if _, err := regularObject(dir, name); err != nil {
		return nil, err
	}
	return dir.Open(name)
}

func IsEncryptedStored(data []byte) bool {
	return bytes.HasPrefix(data, []byte(fileMagic))
}

func (s *LocalStore) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, name, err := s.openParent(key, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	for _, artifact := range []string{name, stageName(name)} {
		if _, err := regularObject(dir, artifact); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := dir.Remove(artifact); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return syncDirectory(dir)
}

// Derive the staging name from the object so a restarted worker can remove it.
func stageName(name string) string {
	return fmt.Sprintf("%s%x", temporaryNamePrefix, sha256.Sum256([]byte(name)))
}

func regularObject(dir *os.Root, name string) (fs.FileInfo, error) {
	info, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errInvalidObject
	}
	return info, nil
}

func (s *LocalStore) openParent(key string, create bool) (*os.Root, string, error) {
	if len(key) > 1024 || !fs.ValidPath(key) || key == "." || strings.ContainsAny(key, "\\:") {
		return nil, "", errInvalidKey
	}
	dir := s.root
	parts := strings.Split(key, "/")
	for _, part := range parts {
		if strings.HasPrefix(part, temporaryNamePrefix) {
			return nil, "", errInvalidKey
		}
	}
	for _, part := range parts[:len(parts)-1] {
		child, err := openSubdirectory(dir, part, create)
		if dir != s.root {
			_ = dir.Close()
		}
		if err != nil {
			return nil, "", err
		}
		dir = child
	}
	if dir == s.root {
		var err error
		dir, err = s.root.OpenRoot(".")
		if err != nil {
			return nil, "", err
		}
	}
	return dir, path.Base(key), nil
}

func openSubdirectory(parent *os.Root, name string, create bool) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) && create {
		if err := parent.Mkdir(name, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if err := syncDirectory(parent); err != nil {
			return nil, err
		}
		info, err = parent.Lstat(name)
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errInvalidKey
	}
	return parent.OpenRoot(name)
}

func syncDirectory(root *os.Root) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (s *LocalStore) EncodeStored(data []byte) ([]byte, error) {
	if s.aead == nil {
		return nil, errInvalidMediaKey
	}
	header := []byte(fileMagic)
	prefix := make([]byte, len(header)+s.aead.NonceSize(), len(header)+s.aead.NonceSize()+len(data)+s.aead.Overhead())
	copy(prefix, header)
	nonce := prefix[len(header):]
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return s.aead.Seal(prefix, nonce, data, header), nil
}

func (s *LocalStore) DecodeStored(data []byte) ([]byte, error) {
	header := []byte(fileMagic)
	if !bytes.HasPrefix(data, header) {
		return data, nil
	}
	if s.aead == nil {
		return nil, errInvalidMediaKey
	}
	nonceEnd := len(header) + s.aead.NonceSize()
	if len(data) < nonceEnd+s.aead.Overhead() {
		return nil, errInvalidObject
	}
	plaintext, err := s.aead.Open(nil, data[len(header):nonceEnd], data[nonceEnd:], header)
	if err != nil {
		return nil, fmt.Errorf("%w: authentication failed", errInvalidObject)
	}
	return plaintext, nil
}
