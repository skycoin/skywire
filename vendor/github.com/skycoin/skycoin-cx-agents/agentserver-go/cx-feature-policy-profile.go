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

// cxFlagPattern matches a flag line of the Go flag help (-trace) and of the
// cobra help cx prints today (--trace, or -t, --trace).
var cxFlagPattern = regexp.MustCompile(`(?m)^\s+(?:-\w, )?--?(record|policy|profile|trace)\b`)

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

// cxPolicyCheck refuses a policy, given or kept by the sandbox, that this cx
// cannot enforce, as it has no --policy. Without the check the policy would
// be recorded by its hash and the run would go on without it.
func (s *server) cxPolicyCheck(sandboxName, policyText string) error {
	if s.cxFeatures[cxFeaturePolicy] {
		return nil
	}
	if policyText == "" {
		if _, err := os.Stat(filepath.Join(s.sandboxDir(sandboxName), "policy.cxpolicy")); err != nil {
			return nil
		}
	}
	return api.ErrorMake(api.CodePolicyRefused, "sandbox %q has a policy, and this cx has no --policy to enforce it", sandboxName)
}

// cxProfileArguments are the cx flags of a sandbox's profile and policy.
// Without --profile in cx every profile gets --enable=file,net,osproc,clock, the
// libraries the agents need. A sandbox whose settings cannot be read gets
// no library, so its turn fails rather than run wider than asked.
func (s *server) cxProfileArguments(runRecord api.Run, liveDir string, n int) []string {
	settings, err := s.sandboxSettingsRead(runRecord.Sandbox)
	if err != nil {
		return nil
	}
	var args []string
	if s.cxFeatures[cxFeatureProfile] {
		args = append(args, "--profile="+settings.getText("profile"))
	}
	policy := filepath.Join(s.sandboxDir(runRecord.Sandbox), "policy.cxpolicy")
	if _, err := os.Stat(policy); err == nil && s.cxFeatures[cxFeaturePolicy] {
		args = append(args, "--policy="+policy)
	}
	if !s.cxFeatures[cxFeatureProfile] {
		args = append(args, "--enable=file,net,osproc,clock")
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
