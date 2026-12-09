package shell

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/width"

	"goremote/internal/transport"
)

var errInterrupted = errors.New("input interrupted")
var errInputLimit = errors.New("input exceeds 64 KiB")

const maxInputBytes = 64 << 10

const clearLine = "\r\x1b[2K"
const historyLimit = 200

type editor struct {
	input        io.Reader
	reader       *bufio.Reader
	out          io.Writer
	diagnostic   io.Writer
	history      []string
	complete     func([]rune, int) ([]suggestion, int)
	disconnected func() bool
}

func (e *editor) save(line string) {
	if n := len(e.history); n > 0 && e.history[n-1] == line {
		return
	}
	if len(e.history) == historyLimit {
		copy(e.history, e.history[1:])
		e.history = e.history[:historyLimit-1]
	}
	e.history = append(e.history, line)
}

func (e *editor) read(prompt string, style palette) (string, error) {
	restore, err := rawTerminal(e.input)
	if err != nil {
		return "", err
	}
	defer restore()

	columns := terminalWidth(e.out)
	var line, draft []rune
	pos, historyIndex := 0, len(e.history)
	var query []rune
	searchIndex := len(e.history)
	searching := false
	listed := false
	for {
		currentPrompt := prompt
		displayed, caret := line, pos
		if searching {
			currentPrompt = "(reverse search) "
			displayed = []rune(string(query) + " → " + string(line))
			caret = len(displayed)
		}
		if err := e.redraw(currentPrompt, style, displayed, caret, columns); err != nil {
			return "", err
		}
		key, _, err := e.readRune()
		if err != nil {
			fmt.Fprintln(e.out)
			return "", err
		}
		if key != '\t' {
			listed = false
		}
		if searching {
			switch key {
			case 0x12: // Ctrl+R
				searchIndex = e.search(query, searchIndex)
			case 0x08, 0x7f:
				if len(query) > 0 {
					query = query[:len(query)-1]
				}
				searchIndex = e.search(query, len(e.history))
			case 0x1b:
				e.escape()
				searching = false
			case '\r', '\n':
				if searchIndex < len(e.history) {
					e.redraw(prompt, style, line, len(line), columns)
					fmt.Fprintln(e.out)
					return string(line), nil
				}
				searching = false
			case 0x03:
				fmt.Fprintln(e.out, "^C")
				return "", errInterrupted
			case 0x04:
				fmt.Fprintln(e.out)
				return "", io.EOF
			default:
				if unicode.IsPrint(key) {
					query = append(query, key)
					searchIndex = e.search(query, len(e.history))
				}
			}
			line = nil
			if searchIndex < len(e.history) {
				line = []rune(e.history[searchIndex])
			}
			pos = len(line)
			continue
		}

		switch key {
		case '\r', '\n':
			fmt.Fprintln(e.out)
			return string(line), nil
		case 0x03:
			fmt.Fprintln(e.out, "^C")
			return "", errInterrupted
		case 0x04:
			if len(line) == 0 {
				fmt.Fprintln(e.out)
				return "", io.EOF
			}
			if pos < len(line) {
				line = slices.Delete(line, pos, pos+1)
			}
		case 0x12:
			searching = true
			query = slices.Clone(line)
			searchIndex = e.search(query, len(e.history))
			if searchIndex < len(e.history) {
				line = []rune(e.history[searchIndex])
			}
		case 0x08, 0x7f:
			if pos > 0 {
				line = slices.Delete(line, pos-1, pos)
				pos--
			}
		case 0x01:
			pos = 0
		case 0x05:
			pos = len(line)
		case '\t':
			if !listed {
				var matches []string
				line, pos, matches = e.tab(line, pos)
				if len(matches) > 0 {
					if err := e.showMatches(matches, columns); err != nil {
						return "", err
					}
					listed = true
				}
			}
		case 0x1b:
			code := e.escape()
			switch code {
			case "[200~":
				pasted, err := e.paste(maxInputBytes - len(string(line)))
				if err != nil {
					fmt.Fprintln(e.out)
					return "", err
				}
				line = slices.Insert(line, pos, pasted...)
				pos += len(pasted)
			case "[A", "[B":
				// Up and down recall whole accepted commands, including multiline input.
				if historyIndex == len(e.history) {
					draft = slices.Clone(line)
				}
				if code == "[A" {
					historyIndex = max(0, historyIndex-1)
				} else {
					historyIndex = min(len(e.history), historyIndex+1)
				}
				line = slices.Clone(draft)
				if historyIndex < len(e.history) {
					line = []rune(e.history[historyIndex])
				}
				pos = len(line)
			case "[C":
				pos = min(len(line), pos+1)
			case "[D":
				pos = max(0, pos-1)
			case "[H", "OH", "[1~", "[7~":
				pos = 0
			case "[F", "OF", "[4~", "[8~":
				pos = len(line)
			case "[3~":
				if pos < len(line) {
					line = slices.Delete(line, pos, pos+1)
				}
			}
		default:
			if unicode.IsPrint(key) && len(line) <= maxInputBytes {
				line = slices.Insert(line, pos, key)
				pos++
			}
		}
	}
}

func (e *editor) readRune() (rune, int, error) {
	if e.disconnected != nil {
		for {
			if e.disconnected() {
				return 0, 0, transport.ErrDisconnected
			}
			if e.reader.Buffered() > 0 || terminalInputReady(e.input) {
				break
			}
		}
	}
	return e.reader.ReadRune()
}

func (e *editor) escape() string {
	var code strings.Builder
	for code.Len() < 8 && (e.reader.Buffered() != 0 || terminalInputReady(e.input)) {
		next, err := e.reader.ReadByte()
		if err != nil {
			break
		}
		code.WriteByte(next)
		if code.Len() == 1 && next != '[' && next != 'O' ||
			code.Len() > 1 && next >= '@' && next <= '~' {
			break
		}
	}
	return code.String()
}

func (e *editor) paste(limit int) ([]rune, error) {
	const end = "\x1b[201~"
	var content []rune
	matched := 0
	appendRune := func(r rune) {
		if limit >= 0 {
			limit -= utf8.RuneLen(r)
			if limit >= 0 && (unicode.IsPrint(r) || r == '\r' || r == '\n' || r == '\t') {
				content = append(content, r)
			}
		}
	}
	for {
		key, _, err := e.readRune()
		if err != nil {
			return nil, err
		}
		if key == rune(end[matched]) {
			matched++
			if matched == len(end) {
				if limit < 0 {
					return nil, errInputLimit
				}
				text := strings.ReplaceAll(string(content), "\r\n", "\n")
				return []rune(strings.ReplaceAll(text, "\r", "\n")), nil
			}
			continue
		}
		for _, r := range end[:matched] {
			appendRune(r)
		}
		matched = 0
		if key == rune(end[0]) {
			matched = 1
			continue
		}
		appendRune(key)
	}
}

func (e *editor) search(query []rune, before int) int {
	for i := before - 1; i >= 0; i-- {
		if strings.Contains(e.history[i], string(query)) {
			return i
		}
	}
	return len(e.history)
}

func (e *editor) tab(line []rune, pos int) ([]rune, int, []string) {
	if e.complete == nil {
		return line, pos, nil
	}
	matches, matched := e.complete(line, pos)
	if len(matches) == 0 {
		return line, pos, nil
	}
	common := matches[0].suffix
	for _, match := range matches[1:] {
		for i, r := range common {
			if i >= len(match.suffix) || match.suffix[i] != r {
				common = common[:i]
				break
			}
		}
	}
	if len(common) == 0 && len(matches) > 1 {
		prefix := string(line[pos-matched : pos])
		names := make([]string, len(matches))
		for i, match := range matches {
			names[i] = prefix + string(match.suffix) + match.label
		}
		return line, pos, names
	}
	end := pos
	if len(matches) == 1 {
		for end < len(line) && isCompletionRune(line[end]) {
			end++
		}
		if end < len(line) && len(common) > 0 && line[end] == common[len(common)-1] && (line[end] == '(' || line[end] == '.') {
			common = common[:len(common)-1]
		}
	}
	return slices.Replace(line, pos, end, common...), pos + len(common), nil
}

func (e *editor) showMatches(matches []string, columns int) error {
	visible := matches[:min(50, len(matches))]
	widths := make([]int, len(visible))
	widest := 0
	for i, name := range visible {
		for _, r := range name {
			widths[i] += runeWidth(r)
		}
		widest = max(widest, widths[i])
	}
	perRow := max(1, (columns+2)/(widest+2))
	var menu strings.Builder
	menu.WriteByte('\n')
	for i, name := range visible {
		menu.WriteString(name)
		if (i+1)%perRow == 0 || i == len(visible)-1 {
			menu.WriteByte('\n')
		} else {
			menu.WriteString(strings.Repeat(" ", widest-widths[i]+2))
		}
	}
	if len(matches) > len(visible) {
		menu.WriteString("Type a longer prefix for more specific matches.\n")
	}
	_, err := io.WriteString(e.out, menu.String())
	return err
}

func (e *editor) redraw(prompt string, style palette, line []rune, pos, columns int) error {
	room := max(1, columns-len(prompt)-1)
	start, used := pos, 0
	for start > 0 && used+runeWidth(line[start-1]) <= room {
		start--
		used += runeWidth(line[start])
	}
	end, right := pos, 0
	for end < len(line) && used+right+runeWidth(line[end]) <= room {
		right += runeWidth(line[end])
		end++
	}
	display := strings.NewReplacer("\n", "↵", "\t", " ").Replace(string(line[start:end]))
	if _, err := fmt.Fprint(e.out, clearLine, style.paint(cyan, prompt), display); err != nil {
		return err
	}
	if right > 0 {
		_, err := fmt.Fprintf(e.out, "\x1b[%dD", right)
		return err
	}
	return nil
}

func runeWidth(r rune) int {
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	default:
		return 1
	}
}
