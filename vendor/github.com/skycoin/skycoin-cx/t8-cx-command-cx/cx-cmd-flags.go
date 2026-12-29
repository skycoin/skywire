package cx

type cxCmdFlags struct {
	baseOutput       bool
	lexerOutput      string
	replMode         bool
	printVersion     bool
	printEnv         bool
	printAST         bool
	tokenizeMode     bool
	initialHeap      string
	maxHeap          string
	stackSizeText    string
	minHeapFreeRatio float64
	maxHeapFreeRatio float64
	cxpath           string
	sandbox          string
	fileSystem       string
	executor         string
	enable           string
	disable          string
	outputMode       string
	netRecord        string
	netReplay        string
	hostAbiRecord    string
	hostAbiReplay    string
	trace            string

	// Debug flags for the CX developers
	debugFileAccess bool
	debugProfile    int
	debugGoStack    bool
}
