package appcommon

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

// TestProcConfigEnvsLongList is a vpn-client of a public visor with thousands
// of transports: PROC_CONFIG stays small and a process can still be started.
func TestProcConfigEnvsLongList(t *testing.T) {
	var envs []string
	for i := range 5000 {
		envs = append(envs, fmt.Sprintf("ADDR_TP_REMOTE_%d=[2001:db8::%x]:%d", i, i, 40000+i))
	}
	conf := ProcConfig{AppName: "vpn-client", ProcEnvs: envs}
	got := conf.Envs()
	if len(got) != len(envs)+1 || len(conf.ProcEnvs) != len(envs) {
		t.Fatalf("got %d envs, ProcEnvs now %d", len(got), len(conf.ProcEnvs))
	}
	procConfig := got[len(got)-1]
	if !strings.HasPrefix(procConfig, EnvProcConfig+"=") || len(procConfig) > 4096 {
		t.Fatalf("PROC_CONFIG is %d bytes", len(procConfig))
	}
	cmd := exec.Command("true")
	cmd.Env = got
	if err := cmd.Run(); err != nil {
		t.Fatalf("a process with these envs: %v", err)
	}
}
