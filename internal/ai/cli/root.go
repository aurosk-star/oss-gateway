package cli

import (
	"context"
	"errors"
	"io"

	"github.com/spf13/cobra"
	"oneimg/internal/ai/harbor"
)

type commandConfig struct {
	env                      []string
	home                     string
	endpoint, bucket, region string
	json                     bool
}

func (c *commandConfig) load(cmd *cobra.Command) (harbor.Config, error) {
	cfg, err := harbor.LoadConfig(c.env, c.home)
	if err != nil {
		return harbor.Config{}, err
	}
	if cmd.Flags().Changed("endpoint") {
		cfg.Endpoint = c.endpoint
	}
	if cmd.Flags().Changed("bucket") {
		cfg.Bucket = c.bucket
	}
	if cmd.Flags().Changed("region") {
		cfg.Region = c.region
	}
	return cfg, nil
}

func Run(ctx context.Context, args, env []string, home string, in io.Reader, out, stderr io.Writer) int {
	cfg := commandConfig{env: env, home: home}
	root := &cobra.Command{
		Use: "objectharbor", Short: "Client for an Object Harbor S3 bucket",
		SilenceUsage: true, SilenceErrors: true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
	}
	root.SetArgs(args)
	root.SetIn(in)
	root.SetOut(out)
	root.SetErr(stderr)
	flags := root.PersistentFlags()
	flags.StringVar(&cfg.endpoint, "endpoint", "", "S3 endpoint")
	flags.StringVar(&cfg.bucket, "bucket", "", "S3 bucket")
	flags.StringVar(&cfg.region, "region", "", "S3 region (us-east-1)")
	flags.BoolVar(&cfg.json, "json", false, "Print a JSON result or error")
	root.AddCommand(cfg.configure(), cfg.mcp())
	root.AddCommand(cfg.objects()...)
	executed, err := root.ExecuteContextC(ctx)
	if err == nil {
		return 0
	}
	if harbor.ErrorCode(err) == "remote_error" && !errors.Is(err, harbor.ErrRemote) {
		err = harbor.ErrInput
	}
	if cfg.json && (executed == nil || executed.Name() != "serve") {
		_ = writeJSON(out, failure{Code: harbor.ErrorCode(err), Message: err.Error()})
	} else {
		_, _ = io.WriteString(stderr, err.Error()+"\n")
	}
	return exitCode(err)
}
