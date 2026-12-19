package reconciler

import (
	"fmt"
	"strings"
)

func parseImageStartCmd(raw string) ([]string, error) {
	var args []string
	var word strings.Builder
	inWord := false
	var quote rune
	escaped := false
	flush := func() {
		if inWord {
			args = append(args, word.String())
			word.Reset()
			inWord = false
		}
	}
	for _, r := range raw {
		if escaped {
			word.WriteRune(r)
			inWord = true
			escaped = false
			continue
		}
		if quote != 0 {
			if r == '\\' && quote == '"' {
				escaped = true
				continue
			}
			if r == quote {
				quote = 0
				continue
			}
			word.WriteRune(r)
			inWord = true
			continue
		}
		switch r {
		case '\\':
			escaped = true
			inWord = true
		case '\'', '"':
			quote = r
			inWord = true
		case ' ', '\t', '\n', '\r':
			flush()
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if escaped {
		return nil, fmt.Errorf("trailing escape")
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated quote")
	}
	flush()
	if len(args) == 0 {
		return nil, fmt.Errorf("empty command")
	}
	return args, nil
}
