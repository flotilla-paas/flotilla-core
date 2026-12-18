package cli

import (
	"fmt"
	"strconv"
	"strings"
)

type UsageError struct {
	Message string
}

func (e *UsageError) Error() string {
	return e.Message
}

func usagef(format string, args ...any) error {
	return &UsageError{Message: fmt.Sprintf(format, args...)}
}

type globalOptions struct {
	JSON           bool
	APIURL         string
	APIURLSet      bool
	Token          string
	CAFile         string
	ConfigOverride string
	IdempotencyKey string
}

type flagDef struct {
	Canonical  string
	TakesValue bool
}

type parseResult struct {
	values  map[string]string
	present map[string]bool
	args    []string
	help    bool
}

func extractGlobals(args []string) (globalOptions, []string, error) {
	var opts globalOptions
	remaining := make([]string, 0, len(args))
	defs := map[string]flagDef{
		"json":            {Canonical: "json"},
		"j":               {Canonical: "json"},
		"api-url":         {Canonical: "api-url", TakesValue: true},
		"url":             {Canonical: "api-url", TakesValue: true},
		"u":               {Canonical: "api-url", TakesValue: true},
		"token":           {Canonical: "token", TakesValue: true},
		"ca-file":         {Canonical: "ca-file", TakesValue: true},
		"cacert":          {Canonical: "ca-file", TakesValue: true},
		"ca":              {Canonical: "ca-file", TakesValue: true},
		"config":          {Canonical: "config", TakesValue: true},
		"idempotency-key": {Canonical: "idempotency-key", TakesValue: true},
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			remaining = append(remaining, args[i:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			remaining = append(remaining, arg)
			continue
		}
		name, value, hasValue, ok := splitFlag(arg)
		if !ok {
			remaining = append(remaining, arg)
			continue
		}
		def, found := defs[name]
		if !found {
			remaining = append(remaining, arg)
			continue
		}
		if !def.TakesValue {
			if hasValue {
				parsed, err := strconv.ParseBool(value)
				if err != nil {
					return opts, nil, usagef("invalid value for --%s: %q", name, value)
				}
				opts.JSON = parsed
			} else {
				opts.JSON = true
			}
			continue
		}
		if !hasValue {
			if i+1 >= len(args) {
				return opts, nil, usagef("flag --%s requires a value", name)
			}
			i++
			value = args[i]
		}
		switch def.Canonical {
		case "api-url":
			opts.APIURL = value
			opts.APIURLSet = true
		case "token":
			opts.Token = value
		case "ca-file":
			opts.CAFile = value
		case "config":
			opts.ConfigOverride = value
		case "idempotency-key":
			opts.IdempotencyKey = value
		}
	}
	return opts, remaining, nil
}

func splitFlag(arg string) (string, string, bool, bool) {
	if !strings.HasPrefix(arg, "-") || arg == "-" || arg == "--" {
		return "", "", false, false
	}
	trimmed := strings.TrimLeft(arg, "-")
	if trimmed == "" {
		return "", "", false, false
	}
	name, value, hasValue := strings.Cut(trimmed, "=")
	if name == "" {
		return "", "", false, false
	}
	return name, value, hasValue, true
}

func parseCommandArgs(args []string, defs map[string]flagDef) (parseResult, error) {
	res := parseResult{values: map[string]string{}, present: map[string]bool{}}
	canonical := map[string]flagDef{}
	for name, def := range defs {
		if def.Canonical == "" {
			def.Canonical = name
		}
		canonical[name] = def
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			res.args = append(res.args, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			res.args = append(res.args, arg)
			continue
		}
		name, value, hasValue, ok := splitFlag(arg)
		if !ok {
			res.args = append(res.args, arg)
			continue
		}
		if name == "help" || name == "h" {
			res.help = true
			continue
		}
		def, found := canonical[name]
		if !found {
			return res, usagef("unknown flag --%s", name)
		}
		if !def.TakesValue {
			if hasValue {
				parsed, err := strconv.ParseBool(value)
				if err != nil {
					return res, usagef("invalid value for --%s: %q", name, value)
				}
				res.values[def.Canonical] = strconv.FormatBool(parsed)
			} else {
				res.values[def.Canonical] = "true"
			}
			res.present[def.Canonical] = true
			continue
		}
		if !hasValue {
			if i+1 >= len(args) {
				return res, usagef("flag --%s requires a value", name)
			}
			i++
			value = args[i]
		}
		res.values[def.Canonical] = value
		res.present[def.Canonical] = true
	}
	return res, nil
}

func (r parseResult) get(name string) string {
	return r.values[name]
}

func (r parseResult) has(name string) bool {
	return r.present[name]
}

func (r parseResult) boolValue(name string) bool {
	v, err := strconv.ParseBool(r.values[name])
	if err != nil {
		return false
	}
	return v
}

func (r parseResult) intValue(name string) (int, error) {
	raw := r.values[name]
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, usagef("invalid integer for --%s: %q", name, raw)
	}
	return n, nil
}

func requirePositional(res parseResult, index int, label string) (string, error) {
	if index >= len(res.args) || strings.TrimSpace(res.args[index]) == "" {
		return "", usagef("%s is required", label)
	}
	return res.args[index], nil
}

func extraArgs(res parseResult, count int) error {
	if len(res.args) > count {
		return usagef("unexpected argument %q", res.args[count])
	}
	return nil
}
