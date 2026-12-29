package cx

import (
	"fmt"
	"os"

	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-hostpath"
	hostabilive "github.com/skycoin/skycoin-cx/t2-cx-host-hostabilive"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	hostabirecord "github.com/skycoin/skycoin-cx/t3-cx-library-hostabirecord"
)

// hostAbiRecordStart records or replays the host ABI commands of prgrm by
// --host-abi-record and --host-abi-replay. end follows the run and returns what
// went wrong. problem is why the run cannot start.
func hostAbiRecordStart(prgrm *ast.CXProgram, options cxCmdFlags) (end func() string, problem string) {
	flagName, recordPathText := "--host-abi-record", options.hostAbiRecord
	switch {
	case options.hostAbiRecord != "" && options.hostAbiReplay != "":
		return nil, "--host-abi-record and --host-abi-replay cannot both be given"
	case options.hostAbiReplay != "":
		flagName, recordPathText = "--host-abi-replay", options.hostAbiReplay
	case options.hostAbiRecord == "":
		return func() string { return "" }, ""
	}
	recordPath, err := hostpath.PathFileNew(recordPathText)
	if err != nil {
		return nil, fmt.Sprintf("%s: %v", flagName, err)
	}
	if options.hostAbiReplay != "" {
		return hostAbiReplayStart(prgrm, flagName, recordPath)
	}
	file, err := os.OpenFile(recordPath.Text(), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Sprintf("%s: %v", flagName, err)
	}
	host := hostabirecord.RecordHostMake(hostabilive.LiveHostMake(prgrm.ProgramHostProviderOf, nil), file)
	prgrm.ProgramHostAbiHost = host
	return func() string {
		err := host.RecordHostEnd()
		if closeError := file.Close(); err == nil {
			err = closeError
		}
		if err != nil {
			return fmt.Sprintf("%s: %v", flagName, err)
		}
		return ""
	}, ""
}

// hostAbiReplayStart answers prgrm from the record at recordPath. Its live host
// has no files, so the replay cannot reach one.
func hostAbiReplayStart(prgrm *ast.CXProgram, flagName string, recordPath hostpath.PathFile) (end func() string, problem string) {
	record, err := os.ReadFile(recordPath.Text())
	if err != nil {
		return nil, fmt.Sprintf("%s: %v", flagName, err)
	}
	host, err := hostabirecord.ReplayHostMake(hostabilive.LiveHostMake(nil, nil), record)
	if err != nil {
		return nil, fmt.Sprintf("%s: %s: %v", flagName, recordPath.Text(), err)
	}
	prgrm.ProgramHostAbiHost = host
	return func() string {
		if err := host.ReplayHostEnd(); err != nil {
			return fmt.Sprintf("%s: %v", flagName, err)
		}
		return ""
	}, ""
}
