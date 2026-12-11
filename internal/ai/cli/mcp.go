package cli

import (
	"io"
	"strings"

	"github.com/spf13/cobra"
	"oneimg/internal/ai/harbor"
	harbormcp "oneimg/internal/ai/mcp"
)

func (c *commandConfig) mcp() *cobra.Command {
	command := &cobra.Command{Use: "mcp", Short: "Serve Object Harbor tools to a local MCP client"}
	var dir string
	serve := &cobra.Command{
		Use: "serve", Short: "Serve MCP over stdio", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if c.json || (cmd.Flags().Changed("artifact-dir") && strings.TrimSpace(dir) == "") {
				return harbor.ErrInput
			}
			cfg, err := c.load(cmd)
			if err != nil {
				return err
			}
			client, err := harbor.NewClient(cfg)
			if err != nil {
				return err
			}
			in, ok := cmd.InOrStdin().(io.ReadCloser)
			if !ok {
				in = io.NopCloser(cmd.InOrStdin())
			}
			return harbormcp.Serve(cmd.Context(), client, dir, in, cmd.OutOrStdout())
		},
	}
	serve.Flags().StringVar(&dir, "artifact-dir", "", "Enable transfers within this local directory")
	command.AddCommand(serve)
	return command
}
