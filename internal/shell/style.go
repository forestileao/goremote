package shell

import (
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode"
)

type palette bool

const (
	red     = "31"
	green   = "32"
	yellow  = "33"
	magenta = "35"
	cyan    = "36"
)

func colorsFor(output io.Writer) palette {
	return palette(os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" && isTerminal(output))
}

func (p palette) paint(color, value string) string {
	if !p {
		return value
	}
	return "\x1b[" + color + "m" + value + "\x1b[0m"
}

var jsonToken = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?|\b(?:true|false|null)\b`)

func (p palette) format(value any) (string, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return "", err
	}
	return jsonToken.ReplaceAllStringFunc(string(data), func(token string) string {
		switch token {
		case "null":
			return p.paint(yellow, "nil")
		case "true", "false":
			return p.paint(yellow, token)
		default:
			if token[0] == '"' {
				return p.paint(green, token)
			}
			return p.paint(magenta, token)
		}
	}), nil
}

func safeLabel(text string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsGraphic(r) {
			return '?'
		}
		return r
	}, text)
}
