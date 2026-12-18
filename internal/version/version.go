package version

import (
	"fmt"
	"runtime/debug"
	"strings"
)

var Version = "dev"

var Commit = "unknown"

func String() string {
	v := strings.TrimSpace(Version)
	if v == "" {
		v = "dev"
	}
	c := strings.TrimSpace(Commit)
	if c == "" || c == "unknown" {
		if info, ok := debug.ReadBuildInfo(); ok {
			for _, setting := range info.Settings {
				if setting.Key == "vcs.revision" && setting.Value != "" {
					c = setting.Value
					break
				}
			}
		}
	}
	if c == "" || c == "unknown" {
		return v
	}
	if len(c) > 12 {
		c = c[:12]
	}
	return fmt.Sprintf("%s (%s)", v, c)
}
