package activitycli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/mschulkind-oss/tokenbadger/internal/buildinfo"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func deployCommand(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("deploy", flag.ContinueOnError)
	flags.SetOutput(out)
	var options quota.ActivityDeployOptions
	flags.StringVar(&options.Profile, "profile", "", "Persistent profile for the user service")
	flags.BoolVar(&options.QuotaDisabled, "quota-disabled", false, "Run service without provider quota sampling")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected deploy arguments")
	}
	fmt.Fprintln(out, "deploying tokenbadger "+buildinfo.Read().String())
	return quota.RunActivityDeploy(ctx, options, out)
}
