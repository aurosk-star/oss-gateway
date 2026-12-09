package media

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"io"
	"os"

	"github.com/minio/sio"
)

const privateStreamMagic = "ONEIMGENC\x02"

func (s *LocalStore) privateStreamConfig(key string) (sio.Config, error) {
	if s.aead == nil {
		return sio.Config{}, errInvalidMediaKey
	}
	mac := hmac.New(sha256.New, s.streamKey[:])
	_, _ = io.WriteString(mac, key)
	return sio.Config{Key: mac.Sum(nil), MinVersion: sio.Version20, MaxVersion: sio.Version20}, nil
}

func (s *LocalStore) EncryptPrivate(dst io.Writer, key string) (io.WriteCloser, error) {
	config, err := s.privateStreamConfig(key)
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(dst, privateStreamMagic); err != nil {
		return nil, err
	}
	return sio.EncryptWriter(dst, config)
}

// OpenPrivatePlain supports authenticated random access for new files. The
// legacy GCM format authenticates an entire file in one operation.
func (s *LocalStore) OpenPrivatePlain(src io.ReaderAt, key string, size, storedSize int64) (*io.SectionReader, error) {
	if size < 0 || storedSize < int64(len(privateStreamMagic)) {
		return nil, errInvalidObject
	}
	var header [len(privateStreamMagic)]byte
	if _, err := src.ReadAt(header[:], 0); err != nil {
		return nil, err
	}
	switch string(header[:]) {
	case fileMagic:
		if s.aead == nil {
			return nil, errInvalidMediaKey
		}
		if storedSize != size+int64(len(fileMagic)+s.aead.NonceSize()+s.aead.Overhead()) {
			return nil, errInvalidObject
		}
		encoded := make([]byte, storedSize)
		if _, err := src.ReadAt(encoded, 0); err != nil {
			return nil, err
		}
		plain, err := s.DecodeStored(encoded)
		if err != nil {
			return nil, err
		}
		return io.NewSectionReader(bytes.NewReader(plain), 0, size), nil
	case privateStreamMagic:
		expected, err := sio.EncryptedSize(uint64(max(size, 1)))
		if err != nil || storedSize-int64(len(header)) != int64(expected) {
			return nil, errInvalidObject
		}
		config, err := s.privateStreamConfig(key)
		if err != nil {
			return nil, err
		}
		reader, err := sio.DecryptReaderAt(io.NewSectionReader(src, int64(len(header)), int64(expected)), config)
		if err != nil {
			return nil, err
		}
		if size == 0 {
			// SIO emits no authenticated package for an empty input.
			var sentinel [1]byte
			if _, err := reader.ReadAt(sentinel[:], 0); err != nil || sentinel[0] != 0 {
				return nil, errInvalidObject
			}
		}
		return io.NewSectionReader(reader, 0, size), nil
	default:
		return nil, errInvalidObject
	}
}

// The file contains only ciphertext. On Unix the open descriptor keeps the
// inode alive after unlink, so a process crash also removes the staging file.
func OpenPrivateTemp() (*os.File, func(), error) {
	file, err := os.CreateTemp("", "oss-gateway-private-*")
	if err != nil {
		return nil, nil, err
	}
	name := file.Name()
	if os.Remove(name) == nil {
		return file, func() { _ = file.Close() }, nil
	}
	return file, func() {
		_ = file.Close()
		_ = os.Remove(name)
	}, nil
}

// StagePrivate collects an encrypted upload before committing its metadata.
func StagePrivate(store interface {
	EncryptPrivate(io.Writer, string) (io.WriteCloser, error)
},
	key string, receive func(io.Writer) (int64, error)) (*os.File, func(), int64, error) {
	temp, discard, err := OpenPrivateTemp()
	if err != nil {
		return nil, nil, 0, err
	}
	success := false
	defer func() {
		if !success {
			discard()
		}
	}()
	// Hiding Close lets the encryptor finalize independently of the file.
	writer, err := store.EncryptPrivate(struct{ io.Writer }{temp}, key)
	if err != nil {
		return nil, nil, 0, err
	}
	size, receiveErr := receive(writer)
	if receiveErr == nil && size == 0 {
		// DARE has no authenticated representation for an empty stream.
		_, receiveErr = writer.Write([]byte{0})
	}
	if err := errors.Join(receiveErr, writer.Close()); err != nil {
		return nil, nil, 0, err
	}
	storedSize, err := temp.Seek(0, io.SeekCurrent)
	if err == nil {
		_, err = temp.Seek(0, io.SeekStart)
	}
	if err != nil {
		return nil, nil, 0, err
	}
	success = true
	return temp, discard, storedSize, nil
}

func IsPrivateEncryptedStored(data []byte) bool {
	return IsEncryptedStored(data) || bytes.HasPrefix(data, []byte(privateStreamMagic))
}
