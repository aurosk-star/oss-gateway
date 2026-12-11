package cli

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
	"oneimg/internal/ai/harbor"
)

func (c *commandConfig) configure() *cobra.Command {
	return &cobra.Command{
		Use: "configure", Short: "Save a protected local profile", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := c.load(cmd)
			if err != nil {
				return err
			}
			input, interactive := cmd.InOrStdin().(*os.File)
			if interactive && term.IsTerminal(int(input.Fd())) {
				if err := promptConfig(cmd, input, &cfg); err != nil {
					return err
				}
			}
			if err := harbor.SaveConfig(c.env, c.home, cfg); err != nil {
				return err
			}
			return c.result(cmd, map[string]bool{"configured": true})
		},
	}
}

func promptConfig(cmd *cobra.Command, input *os.File, cfg *harbor.Config) error {
	fields := []struct {
		label string
		value *string
	}{
		{"Endpoint", &cfg.Endpoint},
		{"Bucket", &cfg.Bucket},
	}
	reader := bufio.NewReader(input)
	for _, field := range fields {
		if *field.value != "" {
			continue
		}
		_, _ = fmt.Fprint(cmd.ErrOrStderr(), field.label+": ")
		line, err := reader.ReadString('\n')
		if err != nil {
			return harbor.ErrLocal
		}
		*field.value = strings.TrimSpace(line)
	}
	for _, field := range []struct {
		label string
		value *string
	}{
		{"Access key", &cfg.AccessKey},
		{"Secret key", &cfg.SecretKey},
	} {
		if *field.value != "" {
			continue
		}
		_, _ = fmt.Fprint(cmd.ErrOrStderr(), field.label+": ")
		key, err := term.ReadPassword(int(input.Fd()))
		_, _ = fmt.Fprintln(cmd.ErrOrStderr())
		if err != nil {
			return harbor.ErrLocal
		}
		*field.value = string(key)
		clear(key)
	}
	return nil
}
