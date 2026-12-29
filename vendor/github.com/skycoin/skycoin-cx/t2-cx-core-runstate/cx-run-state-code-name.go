package runstate

// CxRunStateCodeName is the name of a CxRunStateCode in docs/RunState.md.
type CxRunStateCodeName string

// cxRunStateCodeNames is the name of each code, "" for a planned one. Read only.
var cxRunStateCodeNames = [CxRunStateCodeCount]CxRunStateCodeName{
	CxRunStateCodeNotStarted:            "not-started",
	CxRunStateCodeInstructionsExecute:   "instructions-execute",
	CxRunStateCodeHostCommandExecute:    "host-command-execute",
	CxRunStateCodeHeapCollect:           "heap-collect",
	CxRunStateCodeImageCompile:          "image-compile",
	CxRunStateCodeHostAnswerWait:        "host-answer-wait",
	CxRunStateCodeTimeWait:              "time-wait",
	CxRunStateCodeInputWait:             "input-wait",
	CxRunStateCodeScreenFrameWait:       "screen-frame-wait",
	CxRunStateCodeOutputRoomWait:        "output-room-wait",
	CxRunStateCodeOutputWrittenWait:     "output-written-wait",
	CxRunStateCodeTurnWait:              "turn-wait",
	CxRunStateCodeImageEndWait:          "image-end-wait",
	CxRunStateCodeLibraryTurnWait:       "library-turn-wait",
	CxRunStateCodeTestFailureReport:     "test-failure-report",
	CxRunStateCodeEndedReturn:           "ended-return",
	CxRunStateCodeEndedExit:             "ended-exit",
	CxRunStateCodeEndedFault:            "ended-fault",
	CxRunStateCodeEndedAssert:           "ended-assert",
	CxRunStateCodeEndedStopRequest:      "ended-stop-request",
	CxRunStateCodeEndedLimit:            "ended-limit",
	CxRunStateCodeEndedReplayDifference: "ended-replay-difference",
	CxRunStateCodeEndedOpcodeRefused:    "ended-opcode-refused",
}

// CxRunStateCodeNameOf returns the name of code, "" for a code without one.
func CxRunStateCodeNameOf(code CxRunStateCode) CxRunStateCodeName {
	if code >= CxRunStateCodeCount {
		return ""
	}
	return cxRunStateCodeNames[code]
}
