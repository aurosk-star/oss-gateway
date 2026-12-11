package cli

import (
	"time"

	"github.com/spf13/cobra"
	"oneimg/internal/ai/harbor"
)

type operation func(*cobra.Command, *harbor.Client, harbor.Config, []string) (any, error)

func (c *commandConfig) command(use, help string, argc int, run operation) *cobra.Command {
	return &cobra.Command{
		Use: use, Short: help, Args: cobra.ExactArgs(argc),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := c.load(cmd)
			if err != nil {
				return err
			}
			client, err := harbor.NewClient(cfg)
			if err != nil {
				return err
			}
			result, err := run(cmd, client, cfg, args)
			if err != nil {
				return err
			}
			return c.result(cmd, result)
		},
	}
}

func (c *commandConfig) objects() []*cobra.Command {
	doctor := c.command("doctor", "Verify access to the configured bucket", 0, func(cmd *cobra.Command, client *harbor.Client, cfg harbor.Config, _ []string) (any, error) {
		_, err := client.List(cmd.Context(), "", "", 1)
		return map[string]any{"endpoint": cfg.Endpoint, "bucket": cfg.Bucket, "region": cfg.Region, "authenticated": true}, err
	})

	var prefix, token string
	var limit int
	list := c.command("ls", "List one page of objects", 0, func(cmd *cobra.Command, client *harbor.Client, _ harbor.Config, _ []string) (any, error) {
		return client.List(cmd.Context(), prefix, token, limit)
	})
	list.Flags().StringVar(&prefix, "prefix", "", "Filter objects by key prefix")
	list.Flags().StringVar(&token, "token", "", "Continuation token from the previous page")
	list.Flags().IntVar(&limit, "limit", harbor.MaxPageSize, "Maximum objects per page")

	stat := c.command("stat KEY", "Read object metadata", 1, func(cmd *cobra.Command, client *harbor.Client, _ harbor.Config, args []string) (any, error) {
		return client.Stat(cmd.Context(), args[0])
	})

	var maxBytes int
	read := c.command("read-text KEY", "Read a bounded UTF-8 text prefix", 1, func(cmd *cobra.Command, client *harbor.Client, _ harbor.Config, args []string) (any, error) {
		if maxBytes < 1 {
			return nil, harbor.ErrInput
		}
		return client.ReadText(cmd.Context(), args[0], maxBytes)
	})
	read.Flags().IntVar(&maxBytes, "max-bytes", harbor.MaxTextBytes, "Maximum UTF-8 bytes to return")

	var overwrite bool
	put := c.command("put FILE KEY", "Upload a file", 2, func(cmd *cobra.Command, client *harbor.Client, _ harbor.Config, args []string) (any, error) {
		return client.PutFile(cmd.Context(), args[1], args[0], overwrite)
	})
	put.Flags().BoolVar(&overwrite, "overwrite", false, "Allow replacing an existing object")

	get := c.command("get KEY FILE", "Download to a new local file", 2, func(cmd *cobra.Command, client *harbor.Client, _ harbor.Config, args []string) (any, error) {
		return client.GetFile(cmd.Context(), args[0], args[1])
	})

	var share bool
	var expires time.Duration
	presign := c.command("presign KEY", "Create a temporary download link", 1, func(cmd *cobra.Command, client *harbor.Client, _ harbor.Config, args []string) (any, error) {
		if !share {
			return nil, harbor.ErrInput
		}
		link, err := client.PresignGet(cmd.Context(), args[0], expires)
		if c.json {
			return map[string]any{"url": link, "expires_in": int64(expires / time.Second)}, err
		}
		return link, err
	})
	presign.Flags().BoolVar(&share, "allow-share", false, "Authorize creation of a bearer download link")
	presign.Flags().DurationVar(&expires, "expires", 5*time.Minute, "Link lifetime (1s to 168h)")

	return []*cobra.Command{doctor, list, stat, read, put, get, presign}
}
