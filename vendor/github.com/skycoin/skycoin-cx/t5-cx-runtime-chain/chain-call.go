package chain

import (
	"fmt"
	"strconv"
	"strings"
)

// Call is one call of a chain: a function already in the state, named
// package.function or function alone for one of main, and its arguments
// as text.
type Call struct {
	CallFunction  CallFunctionReferenceText
	CallArguments []CallArgumentText
}

// CallText returns call as one line, the function and then each
// argument quoted as a Go string. CallParse reads it back.
func CallText(call Call) CallLineText {
	text := CallLineText(call.CallFunction)
	for _, argument := range call.CallArguments {
		text += CallLineText(fmt.Sprintf(" %q", argument))
	}
	return text
}

// CallParse reads the line CallText writes. An argument may also
// be written without quotes when it holds no space or quote.
func CallParse(text CallLineText) (Call, *Refusal) {
	var call Call
	rest := strings.TrimSpace(string(text))
	function, rest, _ := strings.Cut(rest, " ")
	if function == "" {
		return call, refusalNew(RefusalCodeCall, "call %q names no function", text)
	}
	call.CallFunction = CallFunctionReferenceText(function)
	for rest = strings.TrimLeft(rest, " "); rest != ""; rest = strings.TrimLeft(rest, " ") {
		if rest[0] != '"' {
			argument, after, _ := strings.Cut(rest, " ")
			call.CallArguments = append(call.CallArguments, CallArgumentText(argument))
			rest = after
			continue
		}
		quoted, err := strconv.QuotedPrefix(rest)
		if err != nil {
			return call, refusalNew(RefusalCodeCall, "call %q: an argument with a bad quote", text)
		}
		argument, err := strconv.Unquote(quoted)
		if err != nil {
			return call, refusalNew(RefusalCodeCall, "call %q: an argument with a bad quote", text)
		}
		call.CallArguments = append(call.CallArguments, CallArgumentText(argument))
		rest = rest[len(quoted):]
	}
	return call, nil
}
