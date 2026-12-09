package shell

import (
	"go/scanner"
	"go/token"
	"go/types"
	"slices"
	"strings"
	"unicode"
)

type suggestion struct {
	suffix []rune
	label  string
}

// Do returns completion suffixes and optional menu labels using rune offsets.
func (e *catalog) Do(line []rune, pos int) ([]suggestion, int) {
	return e.complete(nil, "", line, pos)
}

func (e *catalog) complete(worker *shellWorker, pending string, line []rune, pos int) ([]suggestion, int) {
	if pos < 0 || pos > len(line) {
		return nil, 0
	}
	text := pending + string(line[:pos])
	if prefix, ok := importPrefix(text); ok {
		return itemSuggestions(worker.complete(CompletionInput{Prefix: prefix, Import: true}).Items, prefix), len([]rune(prefix))
	}
	if !completionAllowed(text) {
		return nil, 0
	}
	start := pos
	for start > 0 && isCompletionRune(line[start-1]) {
		start--
	}
	prefix := string(line[start:pos])
	before := pending + string(line[:start])
	if strings.HasPrefix(prefix, ":") {
		return suffixMatches([]string{":quit", ":reset", ":type"}, prefix, ""), len([]rune(prefix))
	}
	help := strings.TrimSpace(before) == "h("
	var matches []suggestion
	base, suffix, selector := splitSelector(prefix)
	query := CompletionInput{Base: base, Prefix: suffix}
	if strings.TrimSpace(before) != "" {
		query.Before = closeInput(before + "__goremoteCompletion")
	}
	local := worker.complete(query)
	if selector {
		if pkg := e.packages[base]; pkg != nil && (help || !local.Resolved) {
			return pkg.catalogMatches("", suffix, help), len([]rune(suffix))
		}
		if alias, owner, ok := strings.Cut(base, "."); ok && help {
			if pkg := e.packages[alias]; pkg != nil {
				return pkg.catalogMatches(owner, suffix, true), len([]rune(suffix))
			}
		}
	} else {
		matches = append(matches, suffixMatches(e.aliases, suffix, ".")...)
		matches = append(matches, suffixMatches(helpers, suffix, "(")...)
		for _, name := range prefixMatches(types.Universe.Names(), suffix) {
			// Universe names are already sorted. Only built-ins get an opening parenthesis.
			ending := ""
			if _, ok := types.Universe.Lookup(name).(*types.Builtin); ok {
				ending = "("
			}
			matches = append(matches, suggestion{suffix: []rune(strings.TrimPrefix(name, suffix) + ending)})
		}
	}
	matches = append(matches, itemSuggestions(local.Items, suffix)...)
	return matches, len([]rune(suffix))
}

func itemSuggestions(items []CompletionItem, prefix string) []suggestion {
	slices.SortFunc(items, func(a, b CompletionItem) int { return strings.Compare(a.Name, b.Name) })
	var matches []suggestion
	for _, item := range items {
		ending := ""
		if item.Call {
			ending = "("
			if signature, ok := strings.CutPrefix(item.Label, " func("); ok {
				item.Label = signature
			}
		}
		matches = append(matches, suggestion{
			suffix: []rune(strings.TrimPrefix(item.Name, prefix) + ending), label: item.Label,
		})
	}
	return matches
}

func importPrefix(source string) (string, bool) {
	if first, _, _ := strings.Cut(strings.TrimSpace(source), "import"); first != "" {
		return "", false
	}
	var scan scanner.Scanner
	file := token.NewFileSet().AddFile("", -1, len(source))
	var start int
	scan.Init(file, []byte(source), func(pos token.Position, message string) {
		if message == "string literal not terminated" {
			start = pos.Offset + 1
		}
	}, 0)
	_, first, _ := scan.Scan()
	if first != token.IMPORT {
		return "", false
	}
	for {
		_, tok, _ := scan.Scan()
		if tok == token.EOF {
			return source[start:], start > 0
		}
	}
}

func (p *packageInfo) catalogMatches(owner, prefix string, help bool) []suggestion {
	names := p.top
	if owner != "" {
		names = p.members[owner]
	}
	var matches []suggestion
	for _, name := range prefixMatches(names, prefix) {
		key := name
		if owner != "" {
			key = owner + "." + name
		}
		symbol := p.symbols[key]
		suffix := strings.TrimPrefix(name, prefix)
		kind := symbol.Kind
		switch kind {
		case "function":
			if !help {
				if symbol.Call == nil {
					continue
				}
				suffix += "("
				kind = ""
			} else if symbol.Call == nil {
				kind = "unavailable"
			} else {
				kind = "func"
			}
		case "constant":
			kind = "const"
		case "variable":
			kind = "var"
		}
		var label string
		if kind != "" {
			label = " [" + kind + "]"
		} else if signature, ok := strings.CutPrefix(safeLabel(symbol.Type), "func("); ok {
			label = signature
		}
		matches = append(matches, suggestion{suffix: []rune(suffix), label: label})
	}
	return matches
}

func isCompletionRune(r rune) bool {
	return r == '_' || r == '.' || r == ':' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func splitSelector(prefix string) (string, string, bool) {
	index := strings.LastIndexByte(prefix, '.')
	if index < 0 {
		return "", prefix, false
	}
	return prefix[:index], prefix[index+1:], true
}

func prefixMatches(names []string, prefix string) []string {
	index, _ := slices.BinarySearch(names, prefix)
	end := index
	for end < len(names) && strings.HasPrefix(names[end], prefix) {
		end++
	}
	return names[index:end]
}

func suffixMatches(names []string, prefix, ending string) []suggestion {
	var matches []suggestion
	for _, name := range prefixMatches(names, prefix) {
		matches = append(matches, suggestion{suffix: []rune(strings.TrimPrefix(name, prefix) + ending)})
	}
	return matches
}

func completionAllowed(line string) bool {
	var scan scanner.Scanner
	valid := true
	source := token.NewFileSet().AddFile("", -1, len(line))
	scan.Init(source, []byte(line), func(_ token.Position, message string) {
		if strings.Contains(message, "not terminated") {
			valid = false
		}
	}, scanner.ScanComments)
	for {
		pos, tok, lit := scan.Scan()
		if tok == token.EOF {
			return valid
		}
		if tok == token.COMMENT && strings.HasPrefix(lit, "//") && source.Offset(pos)+len(lit) == len(line) {
			return false
		}
	}
}

func incomplete(line string) bool {
	closers, raw, last := unmatchedInput(line)
	if raw || len(closers) != 0 {
		return true
	}
	switch last {
	case token.ADD, token.SUB, token.MUL, token.QUO, token.REM,
		token.AND, token.OR, token.XOR, token.SHL, token.SHR, token.AND_NOT,
		token.LAND, token.LOR, token.ARROW, token.EQL, token.NEQ, token.LSS, token.LEQ,
		token.GTR, token.GEQ, token.ASSIGN, token.DEFINE, token.NOT, token.PERIOD,
		token.COMMA, token.IMPORT, token.VAR, token.TYPE, token.CONST:
		return true
	default:
		return false
	}
}

func closeInput(line string) string {
	closers, _, _ := unmatchedInput(line)
	for _, closer := range slices.Backward(closers) {
		line += closer.String()
	}
	return line
}

func unmatchedInput(line string) ([]token.Token, bool, token.Token) {
	var scan scanner.Scanner
	raw := false
	scan.Init(token.NewFileSet().AddFile("", -1, len(line)), []byte(line), func(_ token.Position, message string) {
		raw = message == "raw string literal not terminated" || message == "comment not terminated"
	}, 0)
	var closers []token.Token
	var last token.Token
	for {
		_, tok, _ := scan.Scan()
		switch tok {
		case token.EOF:
			return closers, raw, last
		case token.LPAREN:
			closers = append(closers, token.RPAREN)
		case token.LBRACK:
			closers = append(closers, token.RBRACK)
		case token.LBRACE:
			closers = append(closers, token.RBRACE)
		case token.RPAREN, token.RBRACK, token.RBRACE:
			if len(closers) == 0 || closers[len(closers)-1] != tok {
				return nil, false, token.ILLEGAL
			}
			closers = closers[:len(closers)-1]
		}
		last = tok
	}
}
