package cx

import (
	"flag"
	"fmt"
	"io"
	"math"
	"strconv"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
)

// memorySizeAllowedText says what the memory size flags take.
const memorySizeAllowedText = "want a number of bytes from 0, or a number with the suffix K, M or G, such as 64M"

// memorySizeFlagNames are the flags that take a memory size.
var memorySizeFlagNames = [...]string{"heap-initial", "heap-max", "stack-size"}

// memorySizeParse returns the bytes of a size such as 4096 or 1.5M, and false
// for text that is no size, a negative size and one of 2^64 bytes or more.
func memorySizeParse(memorySizeText string) (sizeBytes uint64, valid bool) {
	if memorySizeText == "" {
		return 0, false
	}
	last := len(memorySizeText) - 1
	unitBytes := float64(0)
	switch memorySizeText[last] {
	case 'G', 'g':
		unitBytes = 1 << 30
	case 'M', 'm':
		unitBytes = 1 << 20
	case 'K', 'k':
		unitBytes = 1 << 10
	default:
		sizeBytes, err := strconv.ParseUint(memorySizeText, 10, 64)
		return sizeBytes, err == nil
	}
	unitCount, err := strconv.ParseFloat(memorySizeText[:last], 64)
	totalBytes := unitCount * unitBytes
	// A NaN fails both comparisons.
	if err != nil || !(totalBytes >= 0 && totalBytes < math.MaxUint64) {
		return 0, false
	}
	return uint64(totalBytes), true
}

// memorySizeFlagsCheck returns what is wrong with the first malformed memory
// size given to flags, naming the flag as it was typed, or "".
func memorySizeFlagsCheck(flags *flag.FlagSet) (problem string) {
	flags.Visit(func(given *flag.Flag) {
		for _, flagName := range memorySizeFlagNames {
			// An alias shares the value of its flag.
			if problem != "" || flags.Lookup(flagName).Value != given.Value {
				continue
			}
			if _, valid := memorySizeParse(given.Value.String()); !valid {
				problem = fmt.Sprintf("invalid value %q for flag -%s: %s", given.Value.String(), given.Name, memorySizeAllowedText)
			}
		}
	})
	return problem
}

// memorySizeLimit returns an accepted size, at most limitBytes, and says on stderr
// when it lowers one. Every limit is below 4 GiB, so the size fits 32 bits.
func memorySizeLimit(stderr io.Writer, flagName string, memorySizeText string, limitBytes valuetypes.Pointer) valuetypes.Pointer {
	sizeBytes, _ := memorySizeParse(memorySizeText)
	if sizeBytes <= math.MaxUint32 && sizeBytes <= uint64(limitBytes) {
		return valuetypes.Pointer(sizeBytes)
	}
	fmt.Fprintf(stderr, "cx: --%s %s is more than this run can use, it is limited to %d bytes\n", flagName, memorySizeText, limitBytes) //nolint:errcheck // a lost warning does not stop the run
	return limitBytes
}
