package agentserver

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
)

// The T55 seams (T58k). The server asks cx --help once which T55 flags it
// has, and uses each as it appears: --record per turn (T55c, the record
// head goes into run show and checks), --policy and --profile from the
// sandbox (T55d). Until then the profile maps onto --enable and the policy
// is recorded by its hash only, as design 2.3 says.

const (
	cxFeatureRecord  = "record"
	cxFeaturePolicy  = "policy"
	cxFeatureProfile = "profile"
	cxFeatureTrace   = "trace"
)

var cxFlagPattern = regexp.MustCompile(`(?m)^\s+-(record|policy|profile|trace)\b`)

// cxFeaturesRead lists the T55 and trace flags cx --help shows.
func cxFeaturesRead(cx string) map[string]bool {
	features := map[string]bool{}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	output, _ := exec.CommandContext(ctx, cx, "--help").CombinedOutput()
	for _, match := range cxFlagPattern.FindAllSubmatch(output, -1) {
		features[string(match[1])] = true
	}
	return features
}

func (s *server) cxFeatureList() []string {
	list := []string{}
	for feature := range s.cxFeatures {
		list = append(list, feature)
	}
	sort.Strings(list)
	return list
}

// cxProfileArguments are the cx flags of a sandbox's profile and policy.
func (s *server) cxProfileArguments(info api.Run, liveDir string, n int) []string {
	settings, err := s.sandboxSettingsRead(info.Sandbox)
	if err != nil {
		return []string{"--enable=file,net,osproc"}
	}
	var args []string
	if s.cxFeatures[cxFeatureProfile] {
		args = append(args, "--profile="+settings.get("profile"))
	}
	policy := filepath.Join(s.sandboxDir(info.Sandbox), "policy.cxpolicy")
	if _, err := os.Stat(policy); err == nil && s.cxFeatures[cxFeaturePolicy] {
		args = append(args, "--policy="+policy)
	}
	if !s.cxFeatures[cxFeatureProfile] {
		args = append(args, "--enable=file,net,osproc")
	}
	if s.cxFeatures[cxFeatureRecord] {
		args = append(args, fmt.Sprintf("--record=%s/turn-%d.cxrecord", liveDir, n))
	}
	return args
}

// recordHeadRead is the BLAKE3 chain head of a turn's cx record. The
// record format comes with T55c (claimed by an outside contributor);
// until cx writes one there is no head and checks compare the tape and the
// file op chain.
func recordHeadRead(path string) string {
	return ""
}
