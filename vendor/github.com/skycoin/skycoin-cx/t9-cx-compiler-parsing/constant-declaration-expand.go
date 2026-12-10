package parsing

import (
	"strconv"
	"strings"
)

// constToken is one token of a source, as constDeclarationsExpand reads it.
type constToken struct {
	constTokenText  string
	constTokenStart int
	constTokenEnd   int
	// constTokenNewline is set on a newline, which may end a spec.
	constTokenNewline bool
}

// constSpecLast is the type and the value of the last spec of a const group
// with a value, which a spec of names alone repeats, as in Go
// (https://go.dev/ref/spec#Constant_declarations).
type constSpecLast struct {
	constSpecLastType  string
	constSpecLastValue []constToken
	constSpecLastSet   bool
}

// constLiteralSuffixes gives the suffix that makes an untyped integer literal
// a literal of the type of its const.
var constLiteralSuffixes = map[string]string{
	"i8": "B", "i16": "H", "i32": "", "i64": "L",
	"ui8": "UB", "ui16": "UH", "ui32": "U", "ui64": "UL",
	"f32": ".0", "f64": ".0D",
}

// constDeclarationsExpand writes the const declarations at package level of
// source in the form the grammar reads. Each iota is the index of its spec
// in the group, a spec of names alone repeats the type and value of the spec
// before it, and an integer literal without a suffix takes the type of its
// const. Lines stay where they are, so positions in errors hold.
func constDeclarationsExpand(source string) string {
	tokens := constTokensRead(source)
	var out strings.Builder
	written := 0
	depth := 0
	for i := 0; i < len(tokens); i++ {
		switch tokens[i].constTokenText {
		case "{", "(", "[":
			depth++
			continue
		case "}", ")", "]":
			depth--
			continue
		}
		if depth != 0 || tokens[i].constTokenText != "const" {
			continue
		}
		end, specs := constDeclarationSpecs(tokens, i+1)
		var last constSpecLast
		for index, spec := range specs {
			text, changed := constSpecExpand(tokens, spec, index, &last)
			if !changed {
				continue
			}
			out.WriteString(source[written:tokens[spec[0]].constTokenStart])
			out.WriteString(text)
			written = tokens[spec[1]-1].constTokenEnd
		}
		i = end - 1
	}
	if written == 0 {
		return source
	}
	out.WriteString(source[written:])
	return out.String()
}

// constDeclarationSpecs returns the index after the const declaration whose
// specs start at from, and the token range of each spec.
func constDeclarationSpecs(tokens []constToken, from int) (int, [][2]int) {
	grouped := from < len(tokens) && tokens[from].constTokenText == "("
	if grouped {
		from++
	}
	var specs [][2]int
	start := -1
	depth := 0
	i := from
	for ; i < len(tokens); i++ {
		text := tokens[i].constTokenText
		ends := false
		switch {
		case text == "(" || text == "[" || text == "{":
			depth++
		case (text == ")" || text == "]" || text == "}") && depth > 0:
			depth--
		case text == ")" && grouped:
			if start >= 0 {
				specs = append(specs, [2]int{start, constSpecEnd(tokens, start, i)})
			}
			return i + 1, specs
		case depth == 0 && (text == ";" || tokens[i].constTokenNewline && constSpecEnds(tokens, start, i)):
			ends = true
		}
		if ends {
			if start >= 0 {
				specs = append(specs, [2]int{start, constSpecEnd(tokens, start, i)})
				start = -1
			}
			if !grouped {
				return i, specs
			}
			continue
		}
		if start < 0 && !tokens[i].constTokenNewline {
			start = i
		}
	}
	if start >= 0 {
		specs = append(specs, [2]int{start, constSpecEnd(tokens, start, i)})
	}
	return i, specs
}

// constSpecEnd is the end of the spec that starts at start and ends before
// end, without the newlines before end.
func constSpecEnd(tokens []constToken, start int, end int) int {
	for end > start && tokens[end-1].constTokenNewline {
		end--
	}
	return end
}

// constSpecEnds says whether the newline at i ends the spec that starts at
// start, which it does unless the last token asks for more, as an operator.
func constSpecEnds(tokens []constToken, start int, i int) bool {
	if start < 0 {
		return false
	}
	last := constSpecEnd(tokens, start, i)
	if last == start {
		return false
	}
	switch tokens[last-1].constTokenText {
	case "=", ",", "+", "-", "*", "/", "%", "&", "|", "^", "&^", "<<", ">>", "&&", "||", "==", "!=", "<", ">", "<=", ">=", "!":
		return false
	}
	return true
}

// constSpecExpand returns the text of the spec of tokens at index in its
// group, and whether it differs from the source.
func constSpecExpand(tokens []constToken, spec [2]int, index int, last *constSpecLast) (string, bool) {
	names := spec[0]
	for names < spec[1] && (constIdentifier(tokens[names].constTokenText) || tokens[names].constTokenText == ",") {
		if names > spec[0] && constIdentifier(tokens[names].constTokenText) && tokens[names-1].constTokenText != "," {
			break
		}
		names++
	}
	assign := names
	for assign < spec[1] && tokens[assign].constTokenText != "=" {
		assign++
	}
	if assign == spec[1] {
		// A spec of names alone repeats the last spec with a value.
		if names != spec[1] || !last.constSpecLastSet {
			return "", false
		}
		var text strings.Builder
		text.WriteString(constTokensText(tokens, spec[0], names))
		if last.constSpecLastType != "" {
			text.WriteString(" " + last.constSpecLastType)
		}
		text.WriteString(" = ")
		text.WriteString(strings.ReplaceAll(constValueText(last.constSpecLastValue, index, last.constSpecLastType), "\n", " "))
		return text.String(), true
	}
	typeName := ""
	if assign > names {
		typeName = constTokensText(tokens, names, assign)
	}
	last.constSpecLastType = typeName
	last.constSpecLastValue = tokens[assign+1 : spec[1]]
	last.constSpecLastSet = true
	changed := false
	for _, token := range last.constSpecLastValue {
		literal := constIntegerUntyped(token.constTokenText) && constLiteralTyped(token.constTokenText, typeName) != token.constTokenText
		changed = changed || token.constTokenText == "iota" || literal
	}
	if !changed {
		return "", false
	}
	return constTokensText(tokens, spec[0], assign+1) + " " + constValueText(last.constSpecLastValue, index, typeName), true
}

// constValueText writes the tokens of a value with iota as index and each
// integer literal without a suffix as a literal of typeName.
func constValueText(tokens []constToken, index int, typeName string) string {
	var text strings.Builder
	for i, token := range tokens {
		if i > 0 {
			text.WriteString(constTokenSpace(tokens[i-1], token))
		}
		switch {
		case token.constTokenText == "iota":
			text.WriteString(constLiteralTyped(strconv.Itoa(index), typeName))
		case constIntegerUntyped(token.constTokenText):
			text.WriteString(constLiteralTyped(token.constTokenText, typeName))
		default:
			text.WriteString(token.constTokenText)
		}
	}
	return text.String()
}

// constLiteralTyped returns the integer literal with the suffix of typeName.
func constLiteralTyped(literal string, typeName string) string {
	suffix, found := constLiteralSuffixes[typeName]
	if !found {
		return literal
	}
	if strings.HasPrefix(suffix, ".") {
		parsedInt, err := strconv.ParseInt(literal, 0, 64)
		if err != nil {
			return literal
		}
		return strconv.FormatInt(parsedInt, 10) + suffix
	}
	return literal + suffix
}

// constIntegerUntyped says whether text is an integer literal without a suffix.
func constIntegerUntyped(text string) bool {
	if text == "" || text[0] < '0' || text[0] > '9' {
		return false
	}
	if strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X") {
		for _, c := range text[2:] {
			if !strings.ContainsRune("0123456789abcdefABCDEF_", c) {
				return false
			}
		}
		return len(text) > 2
	}
	for _, c := range text {
		if !strings.ContainsRune("0123456789_bBoO", c) {
			return false
		}
	}
	return true
}

// constTokenSpace is the space between two tokens of a value: the source
// text between them when it is blank, or one space.
func constTokenSpace(before constToken, after constToken) string {
	if after.constTokenStart == before.constTokenEnd {
		return ""
	}
	return " "
}

// constTokensText joins the tokens from start to end with single spaces
// where the source has space between them.
func constTokensText(tokens []constToken, start int, end int) string {
	var text strings.Builder
	for i := start; i < end; i++ {
		if tokens[i].constTokenNewline {
			text.WriteString("\n")
			continue
		}
		if i > start && !tokens[i-1].constTokenNewline {
			text.WriteString(constTokenSpace(tokens[i-1], tokens[i]))
		}
		text.WriteString(tokens[i].constTokenText)
	}
	return text.String()
}

// constIdentifier says whether text is an identifier.
func constIdentifier(text string) bool {
	if text == "" {
		return false
	}
	for i, c := range text {
		letter := c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
		if !letter && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// constTokensRead splits source into tokens, skipping comments and keeping
// newlines, and keeps each string and character literal whole.
func constTokensRead(source string) []constToken {
	var tokens []constToken
	i := 0
	for i < len(source) {
		c := source[i]
		switch {
		case c == '\n':
			tokens = append(tokens, constToken{constTokenText: "\n", constTokenStart: i, constTokenEnd: i + 1, constTokenNewline: true})
			i++
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case strings.HasPrefix(source[i:], "//"):
			for i < len(source) && source[i] != '\n' {
				i++
			}
		case strings.HasPrefix(source[i:], "/*"):
			end := strings.Index(source[i+2:], "*/")
			if end < 0 {
				return tokens
			}
			if strings.Contains(source[i:i+2+end], "\n") {
				tokens = append(tokens, constToken{constTokenText: "\n", constTokenStart: i, constTokenEnd: i, constTokenNewline: true})
			}
			i += end + 4
		case c == '"' || c == '\'' || c == '`':
			end := i + 1
			for end < len(source) && source[end] != c && (c == '`' || source[end] != '\n') {
				if source[end] == '\\' && c != '`' {
					end++
				}
				end++
			}
			end = min(end+1, len(source))
			tokens = append(tokens, constToken{constTokenText: source[i:end], constTokenStart: i, constTokenEnd: end})
			i = end
		case constIdentifier(string(c)) || c >= '0' && c <= '9' || c == '.' && i+1 < len(source) && source[i+1] >= '0' && source[i+1] <= '9':
			end := i + 1
			for end < len(source) && (constIdentifier(source[i:end+1]) || constNumberByte(source, i, end)) {
				end++
			}
			tokens = append(tokens, constToken{constTokenText: source[i:end], constTokenStart: i, constTokenEnd: end})
			i = end
		default:
			end := i + 1
			for _, operator := range []string{"&^=", "<<=", ">>=", "&^", "<<", ">>", "&&", "||", "==", "!=", "<=", ">=", ":="} {
				if strings.HasPrefix(source[i:], operator) {
					end = i + len(operator)
					break
				}
			}
			tokens = append(tokens, constToken{constTokenText: source[i:end], constTokenStart: i, constTokenEnd: end})
			i = end
		}
	}
	return tokens
}

// constNumberByte says whether the byte at end continues the number that
// starts at start, with its fraction, exponent and suffix.
func constNumberByte(source string, start int, end int) bool {
	if source[start] < '0' || source[start] > '9' && source[start] != '.' {
		return false
	}
	c := source[end]
	if c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '.' {
		return true
	}
	previous := source[end-1]
	return (c == '+' || c == '-') && (previous == 'e' || previous == 'E' || previous == 'p' || previous == 'P')
}
