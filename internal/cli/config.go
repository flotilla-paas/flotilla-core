package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	APIURL    string
	Token     string
	TokenID   TokenID
	TokenName string
	CAFile    string
}

func configPath(override string) (string, error) {
	if override != "" {
		return override, nil
	}
	if env := strings.TrimSpace(os.Getenv("FLOTILLA_CONFIG")); env != "" {
		return env, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", errors.New("cannot determine configuration directory")
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "flotilla", "config.toml"), nil
}

func LoadConfig(path string) (Config, error) {
	var cfg Config
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("read config: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		value = unquoteConfigValue(value)
		switch key {
		case "api_url":
			cfg.APIURL = value
		case "token":
			cfg.Token = value
		case "token_id":
			cfg.TokenID = TokenID(value)
		case "token_name":
			cfg.TokenName = value
		case "ca_file":
			cfg.CAFile = value
		}
	}
	return cfg, nil
}

func unquoteConfigValue(value string) string {
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		if parsed, err := strconv.Unquote(value); err == nil {
			return parsed
		}
		return value[1 : len(value)-1]
	}
	if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
		return value[1 : len(value)-1]
	}
	return value
}

func quoteConfigValue(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range value {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				escaped := fmt.Sprintf(`\u%04x`, r)
				b.WriteString(escaped)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func SaveConfig(path string, cfg Config) error {
	dir := filepath.Dir(path)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create config directory: %w", err)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("set config directory permissions: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("stat config directory: %w", err)
	}
	var b strings.Builder
	writeConfigField := func(key, value string) {
		if value == "" {
			return
		}
		b.WriteString(key)
		b.WriteString(" = ")
		b.WriteString(quoteConfigValue(value))
		b.WriteString("\n")
	}
	writeConfigField("api_url", cfg.APIURL)
	writeConfigField("token", cfg.Token)
	writeConfigField("token_id", string(cfg.TokenID))
	writeConfigField("token_name", cfg.TokenName)
	writeConfigField("ca_file", cfg.CAFile)
	tmp, err := os.CreateTemp(dir, ".config-*")
	if err != nil {
		return fmt.Errorf("create config file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func(cause error) error {
		if cerr := tmp.Close(); cerr != nil && cause == nil {
			cause = cerr
		}
		if rerr := os.Remove(tmpName); rerr != nil && !errors.Is(rerr, os.ErrNotExist) && cause == nil {
			cause = rerr
		}
		return cause
	}
	if err := tmp.Chmod(0o600); err != nil {
		return cleanup(fmt.Errorf("set config permissions: %w", err))
	}
	if _, err := tmp.WriteString(b.String()); err != nil {
		return cleanup(fmt.Errorf("write config: %w", err))
	}
	if err := tmp.Close(); err != nil {
		removeErr := os.Remove(tmpName)
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return errors.Join(fmt.Errorf("close config: %w", err), removeErr)
		}
		return fmt.Errorf("close config: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		removeErr := os.Remove(tmpName)
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return errors.Join(fmt.Errorf("install config: %w", err), removeErr)
		}
		return fmt.Errorf("install config: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("set config permissions: %w", err)
	}
	return nil
}

func RemoveConfig(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove config: %w", err)
	}
	return nil
}
