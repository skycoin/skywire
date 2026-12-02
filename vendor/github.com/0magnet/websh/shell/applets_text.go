package shell

// The text applets head, tail, grep, sort, uniq, tr, find, wc, basename,
// date and xargs, with the options of their POSIX and GNU forms that
// scripts use most. They came from cxshell in skycoin-cx, which runs websh as
// the shell of its executor and needs them to behave as on a real system.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/0magnet/afero"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/syntax"
)

// command is one run of a text applet: its name, arguments and streams.
type command struct {
	commandName      string
	commandArguments []string
	commandRun       context.Context
	commandContext   *interp.HandlerContext
	commandShell     *Shell
	commandStdin     io.Reader
	commandStdout    io.Writer
	commandStderr    io.Writer
}

// textApplet adapts a text applet to the applet signature.
func textApplet(name string, run func(cmd *command) int) func(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
	return func(ctx context.Context, s *Shell, hc *interp.HandlerContext, args []string) int {
		stdin := hc.Stdin
		if stdin == nil {
			stdin = strings.NewReader("")
		}
		return run(&command{commandName: name, commandArguments: args, commandRun: ctx, commandContext: hc, commandShell: s, commandStdin: stdin, commandStdout: hc.Stdout, commandStderr: hc.Stderr})
	}
}

// The kinds of a path.
const (
	kindMissing = iota
	kindFile
	kindDirectory
)

func (cmd *command) commandOutput(content []byte) {
	fprint(cmd.commandStdout, string(content))
}

func (cmd *command) commandOutputf(format string, arguments ...any) {
	fprintf(cmd.commandStdout, format, arguments...)
}

func (cmd *command) commandDiagnosticf(format string, arguments ...any) {
	fprintf(cmd.commandStderr, format, arguments...)
}

// commandFailure writes a failure of cmd and returns exit code 1.
func (cmd *command) commandFailure(format string, arguments ...any) int {
	cmd.commandDiagnosticf(cmd.commandName+": "+format+"\n", arguments...)
	return 1
}

// commandPath resolves a path argument against the shell directory.
func (cmd *command) commandPath(name string) string {
	return resolveArg(cmd.commandContext, name)
}

// commandKind reports what the resolved path is.
func (cmd *command) commandKind(resolved string) int {
	status, err := cmd.commandShell.FS.Stat(resolved)
	switch {
	case err != nil:
		return kindMissing
	case status.IsDir():
		return kindDirectory
	}
	return kindFile
}

// commandEntries lists the resolved directory, sorted by name.
func (cmd *command) commandEntries(resolved string) ([]os.FileInfo, error) {
	return afero.ReadDir(cmd.commandShell.FS, resolved)
}

// commandInputRead returns the content of the file argument name, standard
// input for "-".
func (cmd *command) commandInputRead(name string) ([]byte, error) {
	if name == "-" {
		return io.ReadAll(cmd.commandStdin)
	}
	content, err := afero.ReadFile(cmd.commandShell.FS, resolveArg(cmd.commandContext, name))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, errorBare(err))
	}
	return content, nil
}

// commandInputsRead returns the files named joined, standard input when
// none is named, and 1 when one could not be read.
func (cmd *command) commandInputsRead(names []string) ([]byte, int) {
	if len(names) == 0 {
		names = []string{"-"}
	}
	var joined []byte
	code := 0
	for _, name := range names {
		content, err := cmd.commandInputRead(name)
		if err != nil {
			code = cmd.commandFailure("%v", err)
			continue
		}
		joined = append(joined, content...)
	}
	return joined, code
}

// linesWrite writes each line and a line end.
func (cmd *command) linesWrite(lines []string) {
	var buffer bytes.Buffer
	for _, line := range lines {
		buffer.WriteString(line)
		buffer.WriteByte('\n')
	}
	cmd.commandOutput(buffer.Bytes())
}

// regexpBasicConvert turns a POSIX basic regular expression into the
// extended form Go reads: \( \) \{ \} \| \+ \? are the operators and the
// bare characters are literal.
func regexpBasicConvert(pattern string) string {
	var converted strings.Builder
	for i := 0; i < len(pattern); i++ {
		character := pattern[i]
		if character == '\\' && i+1 < len(pattern) {
			next := pattern[i+1]
			i++
			if strings.IndexByte("(){}|+?", next) >= 0 {
				converted.WriteByte(next)
			} else {
				converted.WriteByte('\\')
				converted.WriteByte(next)
			}
			continue
		}
		if strings.IndexByte("(){}|+?", character) >= 0 {
			converted.WriteByte('\\')
		}
		converted.WriteByte(character)
	}
	return converted.String()
}

// regexpCompile compiles pattern as grep and sed read it: basic unless
// extended, a fixed string when fixed, and case folded when folded.
func regexpCompile(pattern string, extended bool, fixed bool, folded bool) (*regexp.Regexp, error) {
	switch {
	case fixed:
		pattern = regexp.QuoteMeta(pattern)
	case !extended:
		pattern = regexpBasicConvert(pattern)
	}
	if folded {
		pattern = "(?i)" + pattern
	}
	return regexp.Compile(pattern)
}

func commandGrep(cmd *command) int {
	flags, operands, err := flagsSplit(cmd.commandArguments, "e")
	if err != nil {
		cmd.commandDiagnosticf("grep: %v\n", err)
		return 2
	}
	patterns := []string{}
	if value, found := flags['e']; found {
		patterns = append(patterns, value)
	} else {
		if len(operands) == 0 {
			cmd.commandDiagnosticf("grep: missing pattern\n")
			return 2
		}
		patterns, operands = strings.Split(operands[0], "\n"), operands[1:]
	}
	has := func(letter byte) bool { _, found := flags[letter]; return found }
	for i, pattern := range patterns {
		if has('w') {
			pattern = `\b(?:` + regexpQuoteIf(pattern, has('F'), has('E')) + `)\b`
		}
		if has('x') {
			pattern = `^(?:` + regexpQuoteIf(pattern, has('F'), has('E')) + `)$`
		}
		patterns[i] = pattern
	}
	extended := has('E') || has('w') || has('x')
	fixed := has('F') && !has('w') && !has('x')
	var expressions []*regexp.Regexp
	for _, pattern := range patterns {
		expression, err := regexpCompile(pattern, extended, fixed, has('i'))
		if err != nil {
			cmd.commandDiagnosticf("grep: %v\n", err)
			return 2
		}
		expressions = append(expressions, expression)
	}
	if has('r') || has('R') {
		operands = grepRecursiveFiles(cmd, operands)
	}
	if len(operands) == 0 {
		operands = []string{"-"}
	}
	named := (len(operands) > 1 || has('r') || has('R') || has('H')) && !has('h')
	matchedAny, code := false, 0
	var output bytes.Buffer
	for _, operand := range operands {
		content, err := cmd.commandInputRead(operand)
		if err != nil {
			cmd.commandDiagnosticf("grep: %v\n", err)
			code = 2
			continue
		}
		shown := operand
		if operand == "-" {
			shown = "(standard input)"
		}
		count := 0
		for number, line := range linesSplit(content) {
			var matches [][]int
			for _, expression := range expressions {
				matches = append(matches, expression.FindAllStringIndex(line, -1)...)
			}
			if (len(matches) > 0) == has('v') {
				continue
			}
			count++
			matchedAny = true
			if has('q') || has('l') || has('c') {
				continue
			}
			prefix := ""
			if named {
				prefix = shown + ":"
			}
			if has('n') {
				prefix += strconv.Itoa(number+1) + ":"
			}
			if has('o') && !has('v') {
				slices.SortFunc(matches, func(left, right []int) int { return left[0] - right[0] })
				for _, match := range matches {
					if match[1] > match[0] {
						output.WriteString(prefix + line[match[0]:match[1]] + "\n")
					}
				}
				continue
			}
			output.WriteString(prefix + line + "\n")
		}
		switch {
		case has('q'):
		case has('l') && count > 0:
			output.WriteString(shown + "\n")
		case has('c'):
			if named {
				output.WriteString(shown + ":")
			}
			output.WriteString(strconv.Itoa(count) + "\n")
		}
	}
	cmd.commandOutput(output.Bytes())
	switch {
	case code != 0 && !(has('q') && matchedAny):
		return code
	case matchedAny:
		return 0
	}
	return 1
}

// regexpQuoteIf quotes pattern when it is a fixed string and converts it
// when it is basic, so it can sit inside an extended expression.
func regexpQuoteIf(pattern string, fixed bool, extended bool) string {
	switch {
	case fixed:
		return regexp.QuoteMeta(pattern)
	case !extended:
		return regexpBasicConvert(pattern)
	}
	return pattern
}

// grepRecursiveFiles lists the files below the operands of grep -r, sorted.
func grepRecursiveFiles(cmd *command, operands []string) []string {
	if len(operands) == 0 {
		operands = []string{"."}
	}
	var files []string
	var walk func(shown string)
	walk = func(shown string) {
		resolved := cmd.commandPath(shown)
		if cmd.commandKind(resolved) != kindDirectory {
			files = append(files, shown)
			return
		}
		entries, err := cmd.commandEntries(resolved)
		if err != nil {
			files = append(files, shown)
			return
		}
		for _, entry := range entries {
			walk(strings.TrimSuffix(shown, "/") + "/" + entry.Name())
		}
	}
	for _, operand := range operands {
		walk(operand)
	}
	return files
}

func commandSort(cmd *command) int {
	flags, names, err := flagsSplit(cmd.commandArguments, "ktoT")
	if err != nil {
		return cmd.commandFailure("%v", err)
	}
	has := func(letter byte) bool { _, found := flags[letter]; return found }
	content, code := cmd.commandInputsRead(names)
	lines := linesSplit(content)
	separator, separated := flags['t']
	fieldFirst, fieldLast := 0, 0
	if key, found := flags['k']; found {
		first, last, ranged := strings.Cut(key, ",")
		fieldFirst, err = strconv.Atoi(strings.TrimRight(first, "bdfginr"))
		if err == nil && ranged {
			fieldLast, err = strconv.Atoi(strings.TrimRight(last, "bdfginr"))
		}
		if err != nil || fieldFirst < 1 {
			return cmd.commandFailure("invalid key %q", key)
		}
		if strings.ContainsAny(first, "n") {
			flags['n'] = ""
		}
		if strings.ContainsAny(first, "r") {
			flags['r'] = ""
		}
	}
	keyOf := func(line string) string {
		if fieldFirst == 0 {
			return line
		}
		var fields []string
		if separated {
			fields = strings.Split(line, separator)
		} else {
			fields = strings.Fields(line)
		}
		if fieldFirst > len(fields) {
			return ""
		}
		end := len(fields)
		if fieldLast > 0 {
			end = min(fieldLast, len(fields))
		}
		joiner := " "
		if separated {
			joiner = separator
		}
		return strings.Join(fields[fieldFirst-1:max(end, fieldFirst)], joiner)
	}
	compare := func(left, right string) int {
		leftKey, rightKey := keyOf(left), keyOf(right)
		if has('f') {
			leftKey, rightKey = strings.ToUpper(leftKey), strings.ToUpper(rightKey)
		}
		if has('n') {
			leftNumber, rightNumber := numberLeading(leftKey), numberLeading(rightKey)
			if leftNumber != rightNumber {
				if leftNumber < rightNumber {
					return -1
				}
				return 1
			}
			return 0
		}
		return strings.Compare(leftKey, rightKey)
	}
	ordered := func(left, right string) int {
		result := compare(left, right)
		if result == 0 && !has('u') && !has('s') {
			result = strings.Compare(left, right)
		}
		if has('r') {
			result = -result
		}
		return result
	}
	slices.SortStableFunc(lines, ordered)
	if has('u') {
		lines = slices.CompactFunc(lines, func(left, right string) bool { return compare(left, right) == 0 })
	}
	cmd.linesWrite(lines)
	return code
}

// numberLeading reads the number at the start of text, after blanks, as
// sort -n does, 0 when there is none.
func numberLeading(text string) float64 {
	text = strings.TrimLeft(text, " \t")
	end := 0
	for end < len(text) && (text[end] >= '0' && text[end] <= '9' || text[end] == '.' || end == 0 && text[end] == '-') {
		end++
	}
	number, err := strconv.ParseFloat(text[:end], 64)
	if err != nil {
		return 0
	}
	return number
}

func commandUnique(cmd *command) int {
	flags, names, err := flagsSplit(cmd.commandArguments, "")
	if err != nil {
		return cmd.commandFailure("%v", err)
	}
	has := func(letter byte) bool { _, found := flags[letter]; return found }
	if len(names) > 1 {
		return cmd.commandFailure("writing to an output file is not available, use >")
	}
	content, code := cmd.commandInputsRead(names)
	lines := linesSplit(content)
	same := func(left, right string) bool {
		if has('i') {
			return strings.EqualFold(left, right)
		}
		return left == right
	}
	var output []string
	for start := 0; start < len(lines); {
		end := start + 1
		for end < len(lines) && same(lines[start], lines[end]) {
			end++
		}
		count := end - start
		if !(has('d') && count == 1) && !(has('u') && count > 1) {
			line := lines[start]
			if has('c') {
				line = fmt.Sprintf("%7d %s", count, line)
			}
			output = append(output, line)
		}
		start = end
	}
	cmd.linesWrite(output)
	return code
}

// characterSetExpand expands a set of tr into its characters, in order:
// ranges a-z, escapes \n \t \\ and the classes [:name:] over ASCII.
func characterSetExpand(set string) ([]rune, error) {
	var characters []rune
	runes := []rune(set)
	for i := 0; i < len(runes); i++ {
		if runes[i] == '[' && i+1 < len(runes) && runes[i+1] == ':' {
			rest := string(runes[i+2:])
			if end := strings.Index(rest, ":]"); end >= 0 {
				name := rest[:end]
				class, found := characterClasses[name]
				if !found {
					return nil, fmt.Errorf("invalid character class %q", name)
				}
				for character := rune(0); character < 128; character++ {
					if class(character) {
						characters = append(characters, character)
					}
				}
				i += 3 + len([]rune(name))
				continue
			}
		}
		character := runes[i]
		if character == '\\' && i+1 < len(runes) {
			i++
			switch runes[i] {
			case 'n':
				character = '\n'
			case 't':
				character = '\t'
			case 'r':
				character = '\r'
			default:
				character = runes[i]
			}
		}
		if i+2 < len(runes) && runes[i+1] == '-' {
			last := runes[i+2]
			if last < character {
				return nil, fmt.Errorf("range %c-%c is in reverse order", character, last)
			}
			for ranged := character; ranged <= last; ranged++ {
				characters = append(characters, ranged)
			}
			i += 2
			continue
		}
		characters = append(characters, character)
	}
	return characters, nil
}

func commandTranslate(cmd *command) int {
	flags, sets, err := flagsSplit(cmd.commandArguments, "")
	if err != nil {
		return cmd.commandFailure("%v", err)
	}
	has := func(letter byte) bool { _, found := flags[letter]; return found }
	if len(sets) == 0 || len(sets) > 2 || (!has('d') && !has('s') && len(sets) != 2) {
		return cmd.commandFailure("takes SET1 [SET2] with -d, -s or both sets")
	}
	from, err := characterSetExpand(sets[0])
	if err != nil {
		return cmd.commandFailure("%v", err)
	}
	var to []rune
	if len(sets) == 2 {
		if to, err = characterSetExpand(sets[1]); err != nil {
			return cmd.commandFailure("%v", err)
		}
	}
	content, err := io.ReadAll(cmd.commandStdin)
	if err != nil {
		return cmd.commandFailure("%v", err)
	}
	inFrom := func(character rune) int {
		index := slices.Index(from, character)
		if has('c') {
			if index >= 0 {
				return -1
			}
			return len(from)
		}
		return index
	}
	squeezeSet := from
	if len(to) > 0 && !has('d') {
		squeezeSet = to
	}
	var output []rune
	for _, character := range string(content) {
		index := inFrom(character)
		switch {
		case index >= 0 && has('d'):
			continue
		case index >= 0 && len(to) > 0:
			character = to[min(index, len(to)-1)]
		}
		if has('s') && len(output) > 0 && output[len(output)-1] == character && slices.Contains(squeezeSet, character) {
			continue
		}
		output = append(output, character)
	}
	cmd.commandOutput([]byte(string(output)))
	return 0
}

// commandArguments is xargs: it runs a builtin with the words of standard
// input appended, all at once or -n at a time.
func commandArguments(cmd *command) int {
	flags, arguments, err := flagsSplit(cmd.commandArguments, "nI")
	if err != nil {
		return cmd.commandFailure("%v", err)
	}
	if len(arguments) == 0 {
		arguments = []string{"echo"}
	}
	content, err := io.ReadAll(cmd.commandStdin)
	if err != nil {
		return cmd.commandFailure("%v", err)
	}
	words := strings.Fields(string(content))
	if replace, found := flags['I']; found {
		words = linesSplit(content)
		code := 0
		for _, word := range words {
			replaced := make([]string, len(arguments))
			for i, argument := range arguments {
				replaced[i] = strings.ReplaceAll(argument, replace, word)
			}
			if result := argumentsRun(cmd, replaced); result != 0 {
				code = result
			}
		}
		return code
	}
	batch := len(words)
	if value, found := flags['n']; found {
		if batch, err = strconv.Atoi(value); err != nil || batch < 1 {
			return cmd.commandFailure("invalid number %q", value)
		}
	}
	if len(words) == 0 {
		return argumentsRun(cmd, arguments)
	}
	code := 0
	for start := 0; start < len(words); start += batch {
		if result := argumentsRun(cmd, append(slices.Clone(arguments), words[start:min(start+batch, len(words))]...)); result != 0 {
			code = result
		}
	}
	return code
}

// argumentsRun runs one command line of xargs as a nested shell, so the
// mvdan.cc/sh builtins such as echo run too.
func argumentsRun(cmd *command, arguments []string) int {
	quoted := make([]string, len(arguments))
	for i, argument := range arguments {
		text, err := syntax.Quote(argument, syntax.LangBash)
		if err != nil {
			return cmd.commandFailure("%v", err)
		}
		quoted[i] = text
	}
	nested := *cmd.commandContext
	nested.Stdin = strings.NewReader("")
	return runSh(cmd.commandRun, cmd.commandShell, &nested, []string{"-c", strings.Join(quoted, " ")})
}

var characterClasses = map[string]func(rune) bool{
	"lower": unicode.IsLower, "upper": unicode.IsUpper, "digit": unicode.IsDigit,
	"alpha": unicode.IsLetter, "space": unicode.IsSpace, "punct": unicode.IsPunct,
	"alnum": func(character rune) bool { return unicode.IsLetter(character) || unicode.IsDigit(character) },
	"blank": func(character rune) bool { return character == ' ' || character == '\t' },
}

// flagsSplit splits the leading flags of arguments, each "-abc" into its
// letters, until "--" or the first operand. Letters in valued take the next
// argument, or the rest of their own, as their value.
func flagsSplit(arguments []string, valued string) (map[byte]string, []string, error) {
	flags := map[byte]string{}
	for len(arguments) > 0 {
		arg := arguments[0]
		if arg == "--" {
			return flags, arguments[1:], nil
		}
		if len(arg) < 2 || arg[0] != '-' {
			break
		}
		arguments = arguments[1:]
		for i := 1; i < len(arg); i++ {
			letter := arg[i]
			if strings.IndexByte(valued, letter) < 0 {
				flags[letter] = ""
				continue
			}
			value := arg[i+1:]
			if value == "" {
				if len(arguments) == 0 {
					return nil, nil, fmt.Errorf("option -%c needs a value", letter)
				}
				value, arguments = arguments[0], arguments[1:]
			}
			flags[letter] = value
			break
		}
	}
	return flags, arguments, nil
}

// linesSplit splits content into lines without their line ends. A last line
// without one is a line too.
func linesSplit(content []byte) []string {
	text := string(content)
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// countParse reads the count of head and tail, "N", "+N" or "-N", and
// whether it had a sign.
func countParse(text string) (int, byte, error) {
	sign := byte(0)
	if text != "" && (text[0] == '+' || text[0] == '-') {
		sign, text = text[0], text[1:]
	}
	count, err := strconv.Atoi(text)
	if err != nil || count < 0 {
		return 0, 0, fmt.Errorf("invalid number %q", text)
	}
	return count, sign, nil
}

// headOrTail runs head, or tail when tail is true.
func headOrTail(cmd *command, tail bool) int {
	arguments := slices.Clone(cmd.commandArguments)
	if len(arguments) > 0 && len(arguments[0]) > 1 && arguments[0][0] == '-' && arguments[0][1] >= '0' && arguments[0][1] <= '9' {
		arguments[0] = "-n" + arguments[0][1:]
	}
	flags, names, err := flagsSplit(arguments, "nc")
	if err != nil {
		return cmd.commandFailure("%v", err)
	}
	countText, bytesCounted := "10", false
	if value, found := flags['n']; found {
		countText = value
	}
	if value, found := flags['c']; found {
		countText, bytesCounted = value, true
	}
	count, sign, err := countParse(countText)
	if err != nil {
		return cmd.commandFailure("%v", err)
	}
	if len(names) == 0 {
		names = []string{"-"}
	}
	code := 0
	for i, name := range names {
		content, err := cmd.commandInputRead(name)
		if err != nil {
			code = cmd.commandFailure("%v", err)
			continue
		}
		if len(names) > 1 {
			if i > 0 {
				cmd.commandOutput([]byte("\n"))
			}
			cmd.commandOutputf("==> %s <==\n", name)
		}
		if bytesCounted {
			cmd.commandOutput(sliceSelect(content, count, sign, tail))
			continue
		}
		lines := bytes.SplitAfter(content, []byte("\n"))
		if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
			lines = lines[:len(lines)-1]
		}
		cmd.commandOutput(bytes.Join(sliceSelect(lines, count, sign, tail), nil))
	}
	return code
}

// sliceSelect returns the part of elements head or tail shows for count and
// its sign: head -N leaves out the last N, tail +N starts at the Nth.
func sliceSelect[Element any](elements []Element, count int, sign byte, tail bool) []Element {
	length := len(elements)
	switch {
	case !tail && sign == '-':
		return elements[:max(length-count, 0)]
	case !tail:
		return elements[:min(count, length)]
	case sign == '+':
		return elements[min(max(count-1, 0), length):]
	}
	return elements[max(length-count, 0):]
}

func commandHead(cmd *command) int { return headOrTail(cmd, false) }

func commandTail(cmd *command) int { return headOrTail(cmd, true) }

func commandWordCount(cmd *command) int {
	flags, names, err := flagsSplit(cmd.commandArguments, "")
	if err != nil {
		return cmd.commandFailure("%v", err)
	}
	_, lines := flags['l']
	_, words := flags['w']
	_, characters := flags['c']
	if _, found := flags['m']; found {
		characters = true
	}
	if !lines && !words && !characters {
		lines, words, characters = true, true, true
	}
	counted := func(content []byte, name string) string {
		var fields []string
		if lines {
			fields = append(fields, strconv.Itoa(bytes.Count(content, []byte("\n"))))
		}
		if words {
			fields = append(fields, strconv.Itoa(len(bytes.Fields(content))))
		}
		if characters {
			fields = append(fields, strconv.Itoa(len(content)))
		}
		if name != "" {
			fields = append(fields, name)
		}
		return strings.Join(fields, " ")
	}
	if len(names) == 0 {
		content, err := io.ReadAll(cmd.commandStdin)
		if err != nil {
			return cmd.commandFailure("%v", err)
		}
		cmd.linesWrite([]string{counted(content, "")})
		return 0
	}
	var output []string
	var total []byte
	code := 0
	for _, name := range names {
		content, err := cmd.commandInputRead(name)
		if err != nil {
			code = cmd.commandFailure("%v", err)
			continue
		}
		total = append(total, content...)
		output = append(output, counted(content, name))
	}
	if len(names) > 1 {
		output = append(output, counted(total, "total"))
	}
	cmd.linesWrite(output)
	return code
}
func commandBasename(cmd *command) int {
	if len(cmd.commandArguments) == 0 {
		return cmd.commandFailure("missing operand")
	}
	name := cmd.commandArguments[0]
	base := path.Base(name)
	if len(cmd.commandArguments) > 1 && base != cmd.commandArguments[1] {
		base = strings.TrimSuffix(base, cmd.commandArguments[1])
	}
	cmd.linesWrite([]string{base})
	return 0
}

// commandDate prints the clock of the run, never the host time. It takes
// -u, which changes nothing as the clock is UTC, and +%s.
func commandDate(cmd *command) int {
	clock := cmd.commandShell.now()
	for _, arg := range cmd.commandArguments {
		switch {
		case arg == "-u":
			clock = clock.UTC()
		case arg == "+%s":
			cmd.linesWrite([]string{strconv.FormatInt(clock.Unix(), 10)})
			return 0
		case strings.HasPrefix(arg, "+"):
			cmd.linesWrite([]string{clock.Format(dateFormatConvert(arg[1:]))})
			return 0
		default:
			return cmd.commandFailure("%s: date takes -u and +FORMAT", arg)
		}
	}
	cmd.linesWrite([]string{clock.Format("Mon Jan _2 15:04:05 MST 2006")})
	return 0
}

// dateFormatConvert turns the strftime fields date takes into a Go layout.
func dateFormatConvert(format string) string {
	replacer := strings.NewReplacer("%Y", "2006", "%m", "01", "%d", "02", "%H", "15", "%M", "04", "%S", "05", "%F", "2006-01-02", "%T", "15:04:05", "%%", "%")
	return replacer.Replace(format)
}

func commandFind(cmd *command) int {
	arguments := cmd.commandArguments
	var roots []string
	for len(arguments) > 0 && !strings.HasPrefix(arguments[0], "-") && arguments[0] != "!" && arguments[0] != "(" {
		roots, arguments = append(roots, arguments[0]), arguments[1:]
	}
	if len(roots) == 0 {
		roots = []string{"."}
	}
	namePattern, pathPattern, kind := "", "", ""
	depthMaximum, depthMinimum := -1, 0
	for len(arguments) > 0 {
		option := arguments[0]
		if option == "-print" {
			arguments = arguments[1:]
			continue
		}
		if len(arguments) < 2 {
			return cmd.commandFailure("%s: needs a value", option)
		}
		value := arguments[1]
		arguments = arguments[2:]
		switch option {
		case "-name":
			namePattern = value
		case "-path", "-wholename":
			pathPattern = value
		case "-type":
			kind = value
		case "-maxdepth", "-mindepth":
			depth, err := strconv.Atoi(value)
			if err != nil || depth < 0 {
				return cmd.commandFailure("%s: bad depth %q", option, value)
			}
			if option == "-maxdepth" {
				depthMaximum = depth
			} else {
				depthMinimum = depth
			}
		default:
			return cmd.commandFailure("%s: find takes -name, -path, -type f|d, -maxdepth, -mindepth and -print", option)
		}
	}
	var lines []string
	code := 0
	var walk func(shown string, resolved string, directory bool, depth int)
	walk = func(shown string, resolved string, directory bool, depth int) {
		matched := depth >= depthMinimum
		if namePattern != "" {
			found, err := path.Match(namePattern, path.Base(shown))
			matched = matched && found && err == nil
		}
		if pathPattern != "" {
			found, err := path.Match(pathPattern, shown)
			matched = matched && found && err == nil
		}
		if kind == "f" && directory || kind == "d" && !directory {
			matched = false
		}
		if matched {
			lines = append(lines, shown)
		}
		if !directory || depth == depthMaximum {
			return
		}
		entries, err := cmd.commandEntries(resolved)
		if err != nil {
			code = cmd.commandFailure("%s: %v", shown, errorBare(err))
			return
		}
		for _, entry := range entries {
			walk(strings.TrimSuffix(shown, "/")+"/"+entry.Name(), path.Join(resolved, entry.Name()), entry.IsDir(), depth+1)
		}
	}
	for _, root := range roots {
		resolved := cmd.commandPath(root)
		rootKind := cmd.commandKind(resolved)
		if rootKind == kindMissing {
			code = cmd.commandFailure("%s: no such file or directory", root)
			continue
		}
		walk(root, resolved, rootKind == kindDirectory, 0)
	}
	cmd.linesWrite(lines)
	return code
}

// errorBare returns the reason of a path error without its operation and
// backing path, which differ between backings.
func errorBare(err error) error {
	for {
		unwrapped, found := err.(interface{ Unwrap() error })
		if !found || unwrapped.Unwrap() == nil {
			break
		}
		err = unwrapped.Unwrap()
	}
	text := err.Error()
	switch {
	case strings.Contains(text, "no such file"), strings.Contains(text, "does not exist"), strings.Contains(text, "cannot find"):
		return fmt.Errorf("no such file or directory")
	case strings.Contains(text, "not a directory"):
		return fmt.Errorf("not a directory")
	case strings.Contains(text, "is a directory"):
		return fmt.Errorf("is a directory")
	case strings.Contains(text, "not empty"):
		return fmt.Errorf("directory not empty")
	case strings.Contains(text, "exists"):
		return fmt.Errorf("file exists")
	case strings.Contains(text, "invalid argument"), strings.Contains(text, "escapes"), strings.Contains(text, "outside"):
		return fmt.Errorf("path outside the sandbox")
	}
	return fmt.Errorf("%s", text)
}
