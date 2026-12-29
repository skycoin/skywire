package cx

import (
	"flag"
	"fmt"
	"strconv"
)

// heapFreeRatioAllowedText says what the heap free flags take.
const heapFreeRatioAllowedText = "want a fraction from 0.0 to 1.0"

// heapFreeRatioFlagsCheck returns what is wrong with the first of --min-heap-free
// and --max-heap-free given to flags with a value outside 0 to 1, or "".
func heapFreeRatioFlagsCheck(flags *flag.FlagSet) (problem string) {
	flags.Visit(func(given *flag.Flag) {
		if problem != "" || given.Name != "min-heap-free" && given.Name != "max-heap-free" {
			return
		}
		ratio, err := strconv.ParseFloat(given.Value.String(), 64)
		// A NaN fails both comparisons.
		if err != nil || !(ratio >= 0 && ratio <= 1) {
			problem = fmt.Sprintf("invalid value %q for flag -%s: %s", given.Value.String(), given.Name, heapFreeRatioAllowedText)
		}
	})
	return problem
}
