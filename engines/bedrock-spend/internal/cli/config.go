package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mschulkind-oss/bedrock-spend/internal/spend"
)

type fileConfig struct {
	WorkspaceRoots []string            `json:"workspace_roots"`
	NativeRoots    map[string][]string `json:"native_roots"`
	PathMaps       map[string]string   `json:"path_maps"`
	Assumptions    []spend.Assumption  `json:"assumptions"`
	Database       string              `json:"database"`
	Timezone       string              `json:"timezone"`
	Mode           string              `json:"mode"`
	Catalog        string              `json:"catalog"`
}

func expandPath(value string) string {
	value = os.ExpandEnv(value)
	if value == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
	}
	if strings.HasPrefix(value, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			value = filepath.Join(home, value[2:])
		}
	}
	return filepath.Clean(value)
}

func readConfig(path string) (fileConfig, error) {
	var cfg fileConfig
	data, err := os.ReadFile(expandPath(path))
	if os.IsNotExist(err) {
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("cannot read config %s: %w", path, err)
	}
	var raw map[string]json.RawMessage
	if err = json.Unmarshal(data, &raw); err != nil || raw == nil {
		return cfg, fmt.Errorf("cannot read JSON config %s: expected object", path)
	}
	for key, destination := range map[string]any{
		"workspace_roots": &cfg.WorkspaceRoots, "native_roots": &cfg.NativeRoots,
		"path_maps": &cfg.PathMaps, "assumptions": &cfg.Assumptions,
		"database": &cfg.Database, "timezone": &cfg.Timezone, "mode": &cfg.Mode, "catalog": &cfg.Catalog,
	} {
		value, exists := raw[key]
		if !exists {
			continue
		}
		if string(value) == "null" {
			return cfg, fmt.Errorf("config %s must not be null", key)
		}
		if key == "assumptions" {
			decoder := json.NewDecoder(strings.NewReader(string(value)))
			decoder.DisallowUnknownFields()
			if err = decoder.Decode(destination); err != nil {
				return cfg, fmt.Errorf("config assumptions must be a list of supported assumptions: %w", err)
			}
			continue
		}
		if err = json.Unmarshal(value, destination); err != nil {
			typeName := "string"
			switch key {
			case "workspace_roots", "assumptions":
				typeName = "list"
			case "native_roots", "path_maps":
				typeName = "object"
			}
			return cfg, fmt.Errorf("config %s must be %s", key, typeName)
		}
		if (key == "database" && cfg.Database == "") || (key == "timezone" && cfg.Timezone == "") || (key == "mode" && cfg.Mode == "") || (key == "catalog" && cfg.Catalog == "") {
			return cfg, fmt.Errorf("config %s must not be empty", key)
		}
	}
	if value, exists := raw["native_roots"]; exists {
		var configured map[string]json.RawMessage
		if err = json.Unmarshal(value, &configured); err != nil {
			return cfg, fmt.Errorf("config native_roots must be object")
		}
		for agent, rootList := range configured {
			if string(rootList) == "null" {
				return cfg, fmt.Errorf("config native_roots.%s must be list", agent)
			}
			var paths []string
			if err = json.Unmarshal(rootList, &paths); err != nil {
				return cfg, fmt.Errorf("config native_roots.%s must be list", agent)
			}
		}
	}
	return cfg, nil
}

func splitPair(value, flag string) (string, string, error) {
	left, right, ok := strings.Cut(value, "=")
	if !ok || left == "" || right == "" {
		return "", "", fmt.Errorf("%s expects nonempty NAME=VALUE", flag)
	}
	return left, right, nil
}

func defaultStatePath() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "bedrock-spend", "usage-go.sqlite")
}

func defaultConfigPath() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "bedrock-spend", "config.json")
}
