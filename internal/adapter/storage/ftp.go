package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jlaffaye/ftp"
)

type ftpDriver struct {
	address, username, password string
	dialControl                 func(context.Context, string, string) (net.Conn, error)
}

func NewFTP(cfg Config) (Driver, error) {
	return newFTP(cfg, (&net.Dialer{Timeout: 15 * time.Second}).DialContext)
}

func newFTP(cfg Config, dialControl func(context.Context, string, string) (net.Conn, error)) (Driver, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	address := cfg.Endpoint
	if !strings.Contains(address, ":") {
		address = net.JoinHostPort(address, "21")
	}
	return &ftpDriver{address: address, username: cfg.Username, password: cfg.Password, dialControl: dialControl}, nil
}
func (d *ftpDriver) connect(ctx context.Context) (*ftp.ServerConn, error) {
	var peer *net.TCPAddr
	dataDialer := &net.Dialer{Timeout: 15 * time.Second}
	deadline, _ := ctx.Deadline()
	c, err := ftp.Dial(d.address, ftp.DialWithDialFunc(func(network, address string) (net.Conn, error) {
		var conn net.Conn
		var err error
		if peer == nil {
			conn, err = d.dialControl(ctx, network, address)
		} else {
			// Only the passive port is authoritative. Keep data transfers on
			// the same server as the validated control connection.
			_, port, splitErr := net.SplitHostPort(address)
			if splitErr != nil {
				return nil, splitErr
			}
			conn, err = dataDialer.DialContext(ctx, network, net.JoinHostPort(peer.AddrPort().Addr().String(), port))
		}
		if err != nil {
			return nil, err
		}
		if err := conn.SetDeadline(deadline); err != nil {
			_ = conn.Close()
			return nil, err
		}
		if peer == nil {
			peer = conn.RemoteAddr().(*net.TCPAddr)
		}
		stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
		return &ftpContextConn{Conn: conn, stop: stop}, nil
	}))
	if err != nil {
		return nil, err
	}
	if err := c.Login(d.username, d.password); err != nil {
		return nil, errors.Join(err, c.Quit())
	}
	return c, nil
}

func (d *ftpDriver) Put(ctx context.Context, ref Ref, r io.Reader, o PutOptions) (Info, error) {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return Info{}, err
	}
	if o.Size < 0 {
		return Info{}, io.ErrUnexpectedEOF
	}
	conn, err := d.connect(ctx)
	if err != nil {
		return Info{}, err
	}
	defer conn.Quit()
	parent := path.Dir(key)
	if parent != "." {
		cur := ""
		for _, part := range strings.Split(parent, "/") {
			cur = path.Join(cur, part)
			if err = conn.MakeDir(cur); err != nil {
				if _, e := conn.List(cur); e != nil {
					return Info{}, err
				}
			}
		}
	}
	reader := &countingReader{reader: contextReader{ctx, io.LimitReader(r, o.Size+1)}}
	if err := conn.Stor(key, reader); err != nil {
		return Info{}, err
	}
	if reader.n != o.Size {
		return Info{}, io.ErrShortWrite
	}
	return Info{Size: reader.n, ContentType: o.ContentType}, nil
}
func (d *ftpDriver) Get(ctx context.Context, ref Ref) (io.ReadCloser, error) {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return nil, err
	}
	conn, err := d.connect(ctx)
	if err != nil {
		return nil, err
	}
	reader, err := conn.Retr(key)
	if err != nil {
		conn.Quit()
		return nil, ftpError(err)
	}
	return &ftpReadCloser{Response: reader, conn: conn}, nil
}
func (d *ftpDriver) Stat(ctx context.Context, ref Ref) (Info, error) {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return Info{}, err
	}
	conn, err := d.connect(ctx)
	if err != nil {
		return Info{}, err
	}
	defer conn.Quit()
	size, err := conn.FileSize(key)
	return Info{Size: size}, ftpError(err)
}
func (d *ftpDriver) Delete(ctx context.Context, ref Ref) error {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return err
	}
	conn, err := d.connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Quit()
	err = ftpError(conn.Delete(key))
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
func (d *ftpDriver) Probe(ctx context.Context) (probeErr error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, err := d.connect(ctx)
	if err != nil {
		return err
	}
	key := "oss-gateway-probe-" + uuid.NewString() + ".txt"
	payload := "OSS Gateway storage test " + key
	defer func() {
		removeErr := ftpError(conn.Delete(key))
		quitErr := conn.Quit()
		if removeErr != nil && !errors.Is(removeErr, ErrNotFound) && !errors.Is(removeErr, ErrAccessDenied) {
			// A failed transfer can leave the control connection unusable.
			removeErr = d.removeProbeObject(ctx, key)
		}
		if removeErr != nil && !errors.Is(removeErr, ErrNotFound) {
			probeErr = errors.Join(probeErr, fmt.Errorf("remove FTP probe object: %w", removeErr))
		}
		if probeErr == nil {
			probeErr = quitErr
		}
	}()
	if err := conn.Stor(key, strings.NewReader(payload)); err != nil {
		return fmt.Errorf("write FTP probe object: %w", ftpError(err))
	}
	reader, err := conn.Retr(key)
	if err != nil {
		return fmt.Errorf("read FTP probe object: %w", ftpError(err))
	}
	if err := verifyProbeReadback(reader, payload); err != nil {
		return fmt.Errorf("verify FTP probe object: %w", err)
	}
	return nil
}

func (d *ftpDriver) removeProbeObject(ctx context.Context, key string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeCleanupTimeout)
	defer cancel()
	conn, err := d.connect(cleanup)
	if err != nil {
		return err
	}
	defer conn.Quit()
	return ftpError(conn.Delete(key))
}

type ftpContextConn struct {
	net.Conn
	stop func() bool
}

func (c *ftpContextConn) Close() error {
	c.stop()
	return c.Conn.Close()
}

type ftpReadCloser struct {
	*ftp.Response
	conn *ftp.ServerConn
}

func (r *ftpReadCloser) Close() error { return errors.Join(r.Response.Close(), r.conn.Quit()) }
func ftpError(err error) error {
	var e *textproto.Error
	if errors.As(err, &e) && e.Code == 550 {
		msg := strings.ToLower(e.Msg)
		if strings.Contains(msg, "not found") || strings.Contains(msg, "no such file") || strings.Contains(msg, "does not exist") {
			return ErrNotFound
		}
		if strings.Contains(msg, "permission") || strings.Contains(msg, "denied") {
			return ErrAccessDenied
		}
	}
	return err
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

type countingReader struct {
	reader io.Reader
	n      int64
}

func (r *countingReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.n += int64(n)
	return n, err
}
