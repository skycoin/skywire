package sandbox

// VIOLATION: state outside State. Owner: t1-cx-runtime-sandbox; moves to ConfigMng in phase 2 with the flag of t0-cx-runtime-filelog.
var fileLogEnabled bool

// FileLogEnable turns the file log of the sandbox calls on or off. The cx
// command sets it with filelog.Enable, by cx --log-file or os.LogFile.
func FileLogEnable(enable bool) {
	fileLogEnabled = enable
}

// FileLogEnabled reports whether the sandbox calls are logged.
func FileLogEnabled() bool {
	return fileLogEnabled
}
