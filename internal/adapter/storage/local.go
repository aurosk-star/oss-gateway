package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/google/uuid"
	"oneimg/internal/adapter/media"
)

type localDriver struct{ store *media.LocalStore }

func NewLocal(root, secret string) (Driver, error) {
	s, err := media.NewLocalStore(root, secret)
	if err != nil {
		return nil, err
	}
	return &localDriver{store: s}, nil
}
func (d *localDriver) Put(ctx context.Context, ref Ref, r io.Reader, o PutOptions) (Info, error) {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return Info{}, err
	}
	b, err := io.ReadAll(io.LimitReader(r, o.Size+1))
	if err != nil {
		return Info{}, err
	}
	if int64(len(b)) != o.Size {
		return Info{}, io.ErrShortBuffer
	}
	_, err = d.store.Put(ctx, key, b, o.Encrypted)
	return Info{Size: int64(len(b)), ContentType: o.ContentType}, err
}
func (d *localDriver) Get(ctx context.Context, ref Ref) (io.ReadCloser, error) {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return nil, err
	}
	b, err := d.store.Read(ctx, key)
	if os.IsNotExist(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (d *localDriver) GetStored(ctx context.Context, ref Ref) (io.ReadCloser, Info, error) {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return nil, Info{}, err
	}
	data, err := d.store.ReadStored(ctx, key)
	if os.IsNotExist(err) {
		return nil, Info{}, ErrNotFound
	}
	if err != nil {
		return nil, Info{}, err
	}
	info := Info{Size: int64(len(data))}
	if media.IsEncryptedStored(data) {
		info.Metadata = map[string]string{MetadataEncrypted: "true"}
	}
	return io.NopCloser(bytes.NewReader(data)), info, nil
}
func (d *localDriver) Stat(ctx context.Context, ref Ref) (Info, error) {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return Info{}, err
	}
	b, err := d.store.Read(ctx, key)
	if os.IsNotExist(err) {
		return Info{}, ErrNotFound
	}
	return Info{Size: int64(len(b))}, err
}
func (d *localDriver) Delete(ctx context.Context, ref Ref) error {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return err
	}
	return d.store.Delete(ctx, key)
}
func (d *localDriver) Probe(ctx context.Context) (err error) {
	key := ".storage-probes/" + uuid.NewString()
	payload := []byte("OSS Gateway storage check")
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		err = errors.Join(err, d.store.Delete(cleanup, key))
	}()
	if _, err := d.store.Put(ctx, key, payload, false); err != nil {
		return err
	}
	data, err := d.store.Read(ctx, key)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, payload) {
		return errors.New("storage check data mismatch")
	}
	return nil
}

func (d *localDriver) Close() error { return d.store.Close() }
