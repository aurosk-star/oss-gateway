package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"oneimg/internal/ai/harbor"
)

type failure struct {
	Code    string `json:"error"`
	Message string `json:"message"`
}

func writeJSON(w io.Writer, value any) error {
	if err := json.NewEncoder(w).Encode(value); err != nil {
		return harbor.ErrLocal
	}
	return nil
}

func (c *commandConfig) result(cmd *cobra.Command, value any) error {
	out := cmd.OutOrStdout()
	if c.json {
		return writeJSON(out, value)
	}
	var err error
	switch data := value.(type) {
	case string:
		_, err = fmt.Fprintln(out, data)
	case harbor.Text:
		if data.Truncated {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Text truncated")
		}
		_, err = fmt.Fprint(out, data.Text)
	default:
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		err = encoder.Encode(value)
	}
	if err != nil {
		return harbor.ErrLocal
	}
	return nil
}

func exitCode(err error) int {
	switch {
	case errors.Is(err, harbor.ErrInput), errors.Is(err, harbor.ErrConfig):
		return 2
	case errors.Is(err, harbor.ErrAuth):
		return 3
	case errors.Is(err, harbor.ErrLocal), errors.Is(err, harbor.ErrExists):
		return 5
	default:
		return 4
	}
}
