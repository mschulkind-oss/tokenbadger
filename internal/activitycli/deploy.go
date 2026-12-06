package activitycli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/mschulkind-oss/tokenbadger/internal/buildinfo"
	"github.com/mschulkind-oss/tokenbadger/internal/deploy"
)

func deployCommand(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("deploy", flag.ContinueOnError)
	flags.SetOutput(out)
	var options deploy.Options
	flags.StringVar(&options.Profile, "profile", "", "Persistent profile for the user service")
	flags.BoolVar(&options.QuotaDisabled, "quota-disabled", false, "Run service without provider quota sampling")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected deploy arguments")
	}
	fmt.Fprintln(out, "deploying agent-activity "+buildinfo.Read().String())
	return deploy.Run(ctx, options, out)
}
