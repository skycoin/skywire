package modelstub

import (
	"bytes"
	"strconv"
	"strings"
	"sync"
)

// attemptSeparator splits a step into attempts. The stub answers the first
// request of the step with attempt 1, the same request sent again with
// attempt 2, and every request after the last attempt with the last one.
const attemptSeparator = "[[next attempt]]"

// RequestAttemptCounter counts how often the same request came, so a test can
// make the stub fail a request and answer its repeat. The zero value is ready.
type RequestAttemptCounter struct {
	mutex         sync.Mutex
	attemptCounts map[string]int
}

// AttemptCountNext is 1 for the first request with body in scope, 2 for the
// second, and so on. Only a request that names attempts is counted.
func (counter *RequestAttemptCounter) AttemptCountNext(scope string, body []byte) int {
	if !bytes.Contains(body, []byte(attemptSeparator)) {
		return 1
	}
	counter.mutex.Lock()
	defer counter.mutex.Unlock()
	if counter.attemptCounts == nil {
		counter.attemptCounts = map[string]int{}
	}
	key := scope + "\n" + RequestHash(body)
	counter.attemptCounts[key]++
	return counter.attemptCounts[key]
}

// attemptDirectives are the directives of attempt attemptIndex, from 1.
func attemptDirectives(directives string, attemptIndex int) string {
	attempts := strings.Split(directives, attemptSeparator)
	return attempts[min(max(attemptIndex, 1), len(attempts))-1]
}

// connectionDropDirective finds "[[drop connection]]". The stub then closes
// the connection without a reply.
func connectionDropDirective(directives string) bool {
	return strings.Contains(directives, "[[drop connection]]")
}

// retryAfterDirective is the Retry-After header of "[[status N retry-after
// SECONDS]]", empty without one.
func retryAfterDirective(directives string) string {
	_, rest, found := strings.Cut(directives, "[[status ")
	if !found {
		return ""
	}
	inside, _, found := strings.Cut(rest, "]]")
	if !found {
		return ""
	}
	_, seconds, _ := strings.Cut(inside, " retry-after ")
	if _, err := strconv.Atoi(seconds); err != nil {
		return ""
	}
	return seconds
}
