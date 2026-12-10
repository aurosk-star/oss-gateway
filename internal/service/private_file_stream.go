package service

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"oneimg/internal/adapter/media"
	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
)

func (s *PrivateFiles) stage(ctx context.Context, bucketID int, filename string, limit int64, receive func(io.Writer) error) (domain.PrivateFile, string, *os.File, func(), error) {
	key := "private-files/" + uuid.NewString()
	probe := &privateUploadProbe{ctx: ctx, limit: limit}
	switch strings.ToLower(path.Ext(filename)) {
	case ".md", ".markdown":
		probe.markdown = true
	}
	digest := md5.New()
	temp, discard, storedSize, err := media.StagePrivate(s.local, key, func(encrypted io.Writer) (int64, error) {
		err := receive(io.MultiWriter(probe, digest, encrypted))
		return probe.size, err
	})
	if err != nil {
		return domain.PrivateFile{}, "", nil, nil, err
	}
	mime := detectPrivateFileMIME(probe.prefix)
	if mime == "text/plain" && probe.markdown && !probe.invalidUTF8 && probe.trailingLen == 0 {
		mime = domain.MarkdownMIME
	}
	file := domain.PrivateFile{
		BucketID: bucketID, Key: key, Filename: filename, MIME: mime,
		Size: probe.size, StoredSize: storedSize, CreatedAt: s.now().UTC().Truncate(time.Microsecond),
	}
	return file, hex.EncodeToString(digest.Sum(nil)), temp, discard, nil
}

type privateUploadProbe struct {
	ctx                   context.Context
	prefix                []byte
	size, limit           int64
	markdown, invalidUTF8 bool
	trailing              [utf8.UTFMax]byte
	trailingLen           int
}

func (p *privateUploadProbe) Write(data []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(data)) > p.limit-p.size {
		return 0, domain.Wrap(domain.KindValidation, "文件体积超过上传限制", media.ErrFileTooLarge)
	}
	p.size += int64(len(data))
	p.prefix = append(p.prefix, data[:min(len(data), 3072-len(p.prefix))]...)
	if p.markdown && !p.invalidUTF8 {
		p.checkUTF8(data)
	}
	return len(data), nil
}

func (p *privateUploadProbe) checkUTF8(data []byte) {
	for p.trailingLen > 0 && len(data) > 0 {
		p.trailing[p.trailingLen] = data[0]
		p.trailingLen++
		data = data[1:]
		if utf8.FullRune(p.trailing[:p.trailingLen]) {
			r, n := utf8.DecodeRune(p.trailing[:p.trailingLen])
			p.invalidUTF8 = r == utf8.RuneError && n == 1
			p.trailingLen = 0
			break
		}
	}
	for len(data) > 0 && !p.invalidUTF8 {
		if !utf8.FullRune(data) {
			p.trailingLen = copy(p.trailing[:], data)
			break
		}
		r, n := utf8.DecodeRune(data)
		p.invalidUTF8 = r == utf8.RuneError && n == 1
		data = data[n:]
	}
}

func copyFileExact(dst io.Writer, src io.Reader, size int64) error {
	n, err := io.Copy(dst, io.LimitReader(src, size+1))
	if err != nil {
		return err
	}
	if n != size {
		return io.ErrUnexpectedEOF
	}
	return nil
}

type PrivateFileContent struct {
	*io.SectionReader
	close func()
}

func (r *PrivateFileContent) Close() error {
	r.close()
	return nil
}

func (s *PrivateFiles) open(ctx context.Context, file domain.PrivateFile) (*PrivateFileContent, error) {
	ctx, cancel := context.WithTimeout(ctx, fileOperationTimeout)
	encoded, cleanup, err := s.openStored(ctx, file)
	if err != nil {
		cancel()
		return nil, domain.Wrap(domain.KindUnavailable, "文件暂时无法读取", err)
	}
	closeContent := func() { cleanup(); cancel() }
	data, err := s.local.OpenPrivatePlain(encoded, file.Key, file.Size, file.StoredSize)
	if err != nil {
		closeContent()
		return nil, domain.Wrap(domain.KindUnavailable, "存储对象已损坏", err)
	}
	return &PrivateFileContent{data, closeContent}, nil
}

func (s *PrivateFiles) openStored(ctx context.Context, file domain.PrivateFile) (io.ReaderAt, func(), error) {
	if file.BucketID == domain.LocalBucketID {
		handle, err := s.local.OpenPrivate(file.Key)
		if err != nil {
			return nil, nil, err
		}
		info, err := handle.Stat()
		if err == nil && info.Size() == file.StoredSize {
			return handle, func() { _ = handle.Close() }, nil
		}
		_ = handle.Close()
		return nil, nil, errors.Join(io.ErrUnexpectedEOF, err)
	}
	driver, err := s.drivers.Resolve(ctx, file.BucketID)
	if err != nil {
		return nil, nil, err
	}
	var body io.ReadCloser
	if len(file.StorageParts) > 0 {
		body, err = openPrivateParts(ctx, driver, file)
	} else {
		body, err = driver.Get(ctx, storage.Ref{Key: file.Key})
	}
	if err != nil {
		return nil, nil, err
	}
	temp, cleanup, err := media.OpenPrivateTemp()
	if err != nil {
		_ = body.Close()
		return nil, nil, err
	}
	return &remoteCiphertext{body: body, cache: temp, size: file.StoredSize}, func() {
		_ = body.Close()
		cleanup()
	}, nil
}

// Drivers expose sequential reads. Cache only the ciphertext traversed so far
// so reading the header or a prefix need not fetch the entire object.
type remoteCiphertext struct {
	body         io.Reader
	cache        *os.File
	size, cached int64
}

func (r *remoteCiphertext) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= r.size {
		return 0, io.EOF
	}
	end := min(r.size, off+int64(len(p)))
	if end > r.cached {
		n, err := io.CopyN(r.cache, r.body, end-r.cached)
		r.cached += n
		if err != nil {
			return 0, io.ErrUnexpectedEOF
		}
		if end == r.size {
			var extra [1]byte
			if _, err := io.ReadFull(r.body, extra[:]); err != io.EOF {
				return 0, io.ErrUnexpectedEOF
			}
		}
	}
	return r.cache.ReadAt(p, off)
}

func (s *PrivateFiles) putReader(ctx context.Context, file *domain.PrivateFile, encoded io.Reader) error {
	if file.BucketID == domain.LocalBucketID {
		_, err := s.local.PutPrivateReader(ctx, file.Key, encoded, file.StoredSize)
		return err
	}
	driver, err := s.drivers.Resolve(ctx, file.BucketID)
	if err != nil {
		return err
	}
	if requiresDeleteMetadata(driver) {
		return s.putPrivateParts(ctx, driver, file, encoded)
	}
	_, err = driver.Put(ctx, storage.Ref{Key: file.Key}, encoded,
		storage.PutOptions{Size: file.StoredSize, ContentType: "application/octet-stream"})
	return err
}

func (s *PrivateFiles) read(ctx context.Context, file domain.PrivateFile) (domain.PrivateFile, []byte, error) {
	reader, err := s.open(ctx, file)
	if err != nil {
		return domain.PrivateFile{}, nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil || int64(len(data)) != file.Size {
		return domain.PrivateFile{}, nil, domain.Wrap(domain.KindUnavailable, "存储对象已损坏", err)
	}
	return file, data, nil
}

func (s *PrivateFiles) put(ctx context.Context, file domain.PrivateFile, encoded []byte) error {
	return s.putReader(ctx, &file, bytes.NewReader(encoded))
}
