package mcp

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"oneimg/internal/ai/harbor"
)

func NewServer(client *harbor.Client, artifactDir string) (*sdk.Server, func(), error) {
	server := sdk.NewServer(&sdk.Implementation{Name: "objectharbor", Version: "1"}, &sdk.ServerOptions{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	registerReadTools(server, client)
	if artifactDir == "" {
		return server, func() {}, nil
	}
	root, err := os.OpenRoot(artifactDir)
	if err != nil {
		return nil, nil, harbor.ErrLocal
	}
	registerTransferTools(server, client, root)
	return server, func() { _ = root.Close() }, nil
}

func Serve(ctx context.Context, client *harbor.Client, artifactDir string, in io.ReadCloser, out io.Writer) error {
	server, closeServer, err := NewServer(client, artifactDir)
	if err != nil {
		return err
	}
	defer closeServer()
	transport := &sdk.IOTransport{Reader: in, Writer: protocolWriter{out}, MaxLineLength: 64 << 10}
	if err := server.Run(ctx, transport); err != nil && !errors.Is(err, context.Canceled) {
		return harbor.ErrLocal
	}
	return nil
}

type protocolWriter struct{ io.Writer }

func (protocolWriter) Close() error { return nil }
