package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
)

// pathTier describes one resolved XDG storage tier and its provenance.
type pathTier struct {
	Path   string `json:"path"`
	Tier   string `json:"tier"`
	Source string `json:"source"`
	Exists bool   `json:"exists"`
}

// pathsStores lists concrete TokenBadger files and directories under each tier.
type pathsStores struct {
	ConfigFile      string `json:"config_file"`
	ProfileFile     string `json:"profile_file"`
	DataDir         string `json:"data_dir"`
	StateDir        string `json:"state_dir"`
	LedgerDB        string `json:"ledger_db"`
	CacheDir        string `json:"cache_dir"`
	AccountingCache string `json:"accounting_cache"`
	QuotaCache      string `json:"quota_cache"`
	TagsFile        string `json:"tags_file"`
}

// pathsReport is the single-source projection for `tokenbadger paths`.
type pathsReport struct {
	Config pathTier    `json:"config"`
	Data   pathTier    `json:"data"`
	State  pathTier    `json:"state"`
	Cache  pathTier    `json:"cache"`
	Stores pathsStores `json:"stores"`
}

func runPaths(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("paths", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	jsonOut := fs.Bool("json", false, "emit machine-readable JSON")
	durableFlag := fs.String("durable-dir", "", "override canonical data directory")
	cacheFlag := fs.String("cache-dir", "", "override cache directory")
	profileSpec := fs.String("profile", "", "profile name or path")
	help := fs.Bool("help", false, "show usage")
	fs.BoolVar(help, "h", false, "show usage")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			writePathsHelp(out)
			return 0
		}
		fmt.Fprintf(diag, "paths flag error: %v\n", err)
		return 2
	}
	if *help {
		writePathsHelp(out)
		return 0
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(diag, "usage: tokenbadger paths [--json] [--durable-dir DIR] [--cache-dir DIR] [--profile NAME|PATH]")
		return 2
	}

	report, err := resolvePathsReport(*durableFlag, *cacheFlag, *profileSpec)
	if err != nil {
		fmt.Fprintf(diag, "paths error: %v\n", err)
		return 1
	}

	if *jsonOut {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(diag, "paths encode error: %v\n", err)
			return 1
		}
		return 0
	}

	writePathsHuman(out, report)
	return 0
}

func writePathsHelp(w io.Writer) {
	fmt.Fprintln(w, "tokenbadger paths — report resolved XDG storage tiers and store paths (read-only)")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  tokenbadger paths [--json] [--durable-dir DIR] [--cache-dir DIR] [--profile NAME|PATH]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Examples:")
	fmt.Fprintln(w, "  tokenbadger paths --json")
	fmt.Fprintln(w, "  tokenbadger paths --durable-dir /srv/tokenbadger --json")
}

func resolvePathsReport(durableFlag, cacheFlag, profileSpec string) (pathsReport, error) {
	var cfg *config.UserConfig
	cfgFile, cfgErr := config.DefaultConfigPath()
	cfgSource := "xdg"
	if strings.TrimSpace(os.Getenv("TOKENBADGER_CONFIG")) != "" {
		cfgSource = "TOKENBADGER_CONFIG"
	}
	if cfgErr == nil && cfgFile != "" {
		if loaded, err := config.LoadUserConfig(cfgFile); err == nil {
			cfg = loaded
		}
	}
	cfgDir := ""
	if cfgFile != "" {
		cfgDir = filepath.Dir(cfgFile)
	}

	dataDir, dataSource := config.ResolveDurableDir(durableFlag, cfg)
	cacheDir, cacheSource := config.ResolveCacheDir(cacheFlag)

	resolved, err := config.ResolveProfile(profileSpec)
	if err != nil {
		return pathsReport{}, err
	}
	profileFile := resolved.Path
	stateDir := resolved.DefaultDir
	stateSource := "xdg"
	prof, loadErr := config.Load(profileSpec)
	if loadErr != nil {
		return pathsReport{}, loadErr
	}
	if prof.StateDir != "" {
		stateDir = prof.StateDir
		if prof.StateDir != resolved.DefaultDir {
			stateSource = "profile"
		}
	}

	configuredTags := ""
	if cfg != nil && strings.TrimSpace(cfg.Tags.Path) != "" {
		configuredTags = config.ExpandHome(strings.TrimSpace(cfg.Tags.Path))
	}
	tagsFile := ""
	if configuredTags != "" || dataDir != "" {
		tagsFile = tags.Resolve("", configuredTags, dataDir)
	}

	ledgerDB := ""
	if stateDir != "" {
		ledgerDB = filepath.Join(stateDir, ledger.FileName)
	}

	return pathsReport{
		Config: pathTier{
			Path:   cfgDir,
			Tier:   "config",
			Source: cfgSource,
			Exists: dirExists(cfgDir),
		},
		Data: pathTier{
			Path:   dataDir,
			Tier:   "data",
			Source: dataSource,
			Exists: dirExists(dataDir),
		},
		State: pathTier{
			Path:   stateDir,
			Tier:   "state",
			Source: stateSource,
			Exists: dirExists(stateDir),
		},
		Cache: pathTier{
			Path:   cacheDir,
			Tier:   "cache",
			Source: cacheSource,
			Exists: dirExists(cacheDir),
		},
		Stores: pathsStores{
			ConfigFile:      cfgFile,
			ProfileFile:     profileFile,
			DataDir:         dataDir,
			StateDir:        stateDir,
			LedgerDB:        ledgerDB,
			CacheDir:        cacheDir,
			AccountingCache: filepath.Join(cacheDir, "accounting-cache"),
			QuotaCache:      filepath.Join(cacheDir, "quota-cache"),
			TagsFile:        tagsFile,
		},
	}, nil
}

func dirExists(p string) bool {
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func writePathsHuman(w io.Writer, r pathsReport) {
	fmt.Fprintf(w, "config: %s (source: %s)\n", r.Config.Path, r.Config.Source)
	fmt.Fprintf(w, "data:   %s (source: %s)\n", r.Data.Path, r.Data.Source)
	fmt.Fprintf(w, "state:  %s (source: %s)\n", r.State.Path, r.State.Source)
	fmt.Fprintf(w, "cache:  %s (source: %s)\n", r.Cache.Path, r.Cache.Source)
	fmt.Fprintf(w, "  config-file:      %s\n", r.Stores.ConfigFile)
	fmt.Fprintf(w, "  profile-file:     %s\n", r.Stores.ProfileFile)
	fmt.Fprintf(w, "  ledger-db:        %s\n", r.Stores.LedgerDB)
	fmt.Fprintf(w, "  accounting-cache: %s\n", r.Stores.AccountingCache)
	fmt.Fprintf(w, "  quota-cache:      %s\n", r.Stores.QuotaCache)
	fmt.Fprintf(w, "  tags-file:        %s\n", r.Stores.TagsFile)
}
