package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

func runConfig(args []string, out, diag io.Writer) int {
	subcmd := "show"
	if len(args) > 0 {
		subcmd = args[0]
	}

	switch subcmd {
	case "help", "--help", "-h":
		fmt.Fprintln(out, "tokenbadger config — manage user-level configuration")
		fmt.Fprintln(out, "")
		fmt.Fprintln(out, "Usage:")
		fmt.Fprintln(out, "  tokenbadger config [show]         Display active configuration and path")
		fmt.Fprintln(out, "  tokenbadger config path           Print path to configuration file")
		fmt.Fprintln(out, "  tokenbadger config get <key>      Retrieve value for key (e.g. web.port)")
		fmt.Fprintln(out, "  tokenbadger config set <key> <val> Update and save key (e.g. web.port 8088)")
		fmt.Fprintln(out, "  tokenbadger config init           Ensure configuration file exists with defaults")
		return 0

	case "path":
		path, err := config.DefaultConfigPath()
		if err != nil {
			fmt.Fprintf(diag, "error resolving user config: %v\n", err)
			return 1
		}
		fmt.Fprintln(out, path)
		return 0
	}

	path, cfg, err := config.EnsureUserConfig()
	if err != nil {
		fmt.Fprintf(diag, "error resolving user config: %v\n", err)
		return 1
	}

	switch subcmd {

	case "show", "view", "cat":
		redacted := *cfg
		if redacted.OpenRouter.APIKey != "" {
			redacted.OpenRouter.APIKey = "[redacted]"
		}
		if redacted.OpenRouter.ManagementKey != "" {
			redacted.OpenRouter.ManagementKey = "[redacted]"
		}
		data, err := json.MarshalIndent(&redacted, "", "  ")
		if err != nil {
			fmt.Fprintf(diag, "error formatting config: %v\n", err)
			return 1
		}
		durableDir, durableSource := config.ResolveDurableDir("", cfg)
		fmt.Fprintf(out, "# Configuration file: %s\n# Durable dir: %s (source: %s)\n%s\n", path, durableDir, durableSource, string(data))
		return 0

	case "durable-dir":
		durableDir, durableSource := config.ResolveDurableDir("", cfg)
		fmt.Fprintf(out, "%s (source: %s)\n", durableDir, durableSource)
		return 0

	case "init":
		if err := config.SaveUserConfig(path, cfg); err != nil {
			fmt.Fprintf(diag, "error initializing config: %v\n", err)
			return 1
		}
		fmt.Fprintf(out, "Initialized configuration at %s\n", path)
		return 0

	case "get":
		if len(args) < 2 {
			fmt.Fprintln(diag, "usage: tokenbadger config get <key>")
			fmt.Fprintln(diag, "examples: tokenbadger config get web.port, tokenbadger config get openrouter.auto_sync")
			return 1
		}
		val, err := cfg.GetField(args[1])
		if err != nil {
			fmt.Fprintf(diag, "error: %v\n", err)
			return 1
		}
		fmt.Fprintln(out, val)
		return 0

	case "set":
		if len(args) < 3 {
			fmt.Fprintln(diag, "usage: tokenbadger config set <key> <value>")
			fmt.Fprintln(diag, "examples: tokenbadger config set web.port 8088, tokenbadger config set openrouter.sync_interval_minutes 10")
			return 1
		}
		key := args[1]
		val := strings.Join(args[2:], " ")
		if err := cfg.SetField(key, val); err != nil {
			fmt.Fprintf(diag, "error setting %s: %v\n", key, err)
			return 1
		}
		if err := config.SaveUserConfig(path, cfg); err != nil {
			fmt.Fprintf(diag, "error saving config: %v\n", err)
			return 1
		}
		fmt.Fprintf(out, "Updated %s = %s in %s\n", key, val, path)
		return 0

	default:
		fmt.Fprintf(diag, "unknown config subcommand %q. Run 'tokenbadger config help' for usage.\n", subcmd)
		return 1
	}
}
