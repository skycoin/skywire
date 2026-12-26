// Package logserver pkg/visor/logserver/visorlog_filter.go c3-vis-core
// Server-side filtering for /visor.log, since the wire is often slower than a regex per line.
// With no query params the raw file is served.
package logserver

import (
	"bufio"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// logLevelRE captures the level and [module] of a logrus line. Other lines follow the strict
// filter rule in streamFilteredVisorLog.
var logLevelRE = regexp.MustCompile(`^\[[^\]]+\]\s+(TRACE|DEBUG|INFO|WARN|WARNING|ERROR|FATAL|PANIC)\s+\[([^\]]+)\]`)

// levelOrder ranks severity for --min-level. WARN and WARNING share a rank.
var levelOrder = map[string]int{
	"TRACE":   0,
	"DEBUG":   1,
	"INFO":    2,
	"WARN":    3,
	"WARNING": 3,
	"ERROR":   4,
	"FATAL":   5,
	"PANIC":   6,
}

// streamFilteredVisorLog writes matching lines to w until the writer closes, the limit is
// hit, the file ends (unless follow=1) or ctx fires.
func streamFilteredVisorLog(w http.ResponseWriter, req *http.Request, logFile string, q map[string][]string) {
	getOne := func(k string) string {
		v := q[k]
		if len(v) == 0 {
			return ""
		}
		return v[0]
	}

	minLevel := strings.ToUpper(strings.TrimSpace(getOne("min-level")))
	minRank, minLevelSet := levelOrder[minLevel]
	if minLevel != "" && !minLevelSet {
		writeString(w, http.StatusBadRequest,
			"invalid min-level %q; expected one of trace, debug, info, warn, error, fatal, panic",
			minLevel)
		return
	}

	var modRE, grepRE *regexp.Regexp
	if s := getOne("module"); s != "" {
		re, err := regexp.Compile(s)
		if err != nil {
			writeString(w, http.StatusBadRequest, "invalid module regex: %v", err)
			return
		}
		modRE = re
	}
	if s := getOne("grep"); s != "" {
		re, err := regexp.Compile(s)
		if err != nil {
			writeString(w, http.StatusBadRequest, "invalid grep regex: %v", err)
			return
		}
		grepRE = re
	}

	sinceLine, _ := strconv.Atoi(getOne("since-line")) //nolint:errcheck
	if sinceLine < 0 {
		sinceLine = 0
	}
	limit, _ := strconv.Atoi(getOne("limit")) //nolint:errcheck
	follow := getOne("follow") == "1" || strings.EqualFold(getOne("follow"), "true")

	f, err := os.Open(logFile) //nolint:gosec // path comes from localPath config, not request
	if err != nil {
		writeString(w, http.StatusInternalServerError, "open visor.log: %v", err)
		return
	}
	defer f.Close() //nolint:errcheck

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	flush(w)

	r := bufio.NewReaderSize(f, 64*1024)
	ctx := req.Context()
	var lineNum, written int
	strictLevelMode := minLevelSet // when set, lines that don't parse get dropped, not passed through

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		line, err := r.ReadString('\n')
		if len(line) > 0 {
			lineNum++
			if lineNum > sinceLine && passesFilters(line, minRank, minLevelSet, modRE, grepRE, strictLevelMode) {
				if _, werr := io.WriteString(w, line); werr != nil {
					return
				}
				flush(w)
				written++
				if limit > 0 && written >= limit {
					return
				}
			}
		}
		if err == nil {
			continue
		}
		if err != io.EOF {
			return
		}
		// EOF — either we're done, or we follow and wait for more appends.
		if !follow {
			return
		}
		// Bounded poll. 250ms strikes a balance between latency and CPU.
		select {
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// passesFilters reports whether line passes every active filter. strictLevelMode drops
// non-standard lines when a min level is set.
func passesFilters(line string, minRank int, minLevelSet bool, modRE, grepRE *regexp.Regexp, strictLevelMode bool) bool {
	if grepRE != nil && !grepRE.MatchString(line) {
		return false
	}
	if !minLevelSet && modRE == nil {
		return true
	}
	m := logLevelRE.FindStringSubmatch(line)
	if m == nil {
		// Line didn't parse — drop on strict level filter, drop when caller
		// wanted a module match (no module = no match).
		if strictLevelMode || modRE != nil {
			return false
		}
		return true
	}
	if minLevelSet {
		rank, ok := levelOrder[m[1]]
		if !ok || rank < minRank {
			return false
		}
	}
	if modRE != nil && !modRE.MatchString(m[2]) {
		return false
	}
	return true
}
