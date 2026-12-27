// Package cliconfig tests that applyFlagsToConf uncomments the template lines for boolean,
// single string and bash array flags.
package cliconfig

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// makeApplyFlagsCmd builds a command with the flags applyFlagsToConf inspects, avoiding the
// side effects of genConfigCmd's PreRun.
func makeApplyFlagsCmd() *cobra.Command {
	c := &cobra.Command{Use: "fake"}
	// Booleans
	for _, name := range []string{"pkg", "ishv", "dmsghttp", "public", "servevpn", "autoconn", "publicip"} {
		c.Flags().Bool(name, false, "")
	}
	// Single-value strings
	for _, name := range []string{"cliaddr", "hvaddr", "timeout", "reward"} {
		c.Flags().String(name, "", "")
	}
	// Array-shaped (comma-separated)
	for _, name := range []string{"hvpks", "dmsgpty", "survey", "url", "tpsetup", "routesetup", "vpnwl", "proxywl", "skycoinwebnodes", "stun"} {
		c.Flags().String(name, "", "")
	}
	return c
}

func TestApplyFlagsToConf_ArrayFlag_HypervisorPKs_SinglePK(t *testing.T) {
	// The bug case the operator reported: `-qpij PK` should
	// uncomment HYPERVISORPKS in the rendered template.
	cmd := makeApplyFlagsCmd()
	if err := cmd.Flags().Set("hvpks", "0323272a60895f56aad82cb767fb5c413807adcf7c9fb0578b1b1c5807c7f29d4c"); err != nil {
		t.Fatalf("flag set: %v", err)
	}

	in := "#--	Set remote hypervisor public keys\n#HYPERVISORPKS=('')\n"
	got := applyFlagsToConf(in, cmd)

	want := "HYPERVISORPKS=('0323272a60895f56aad82cb767fb5c413807adcf7c9fb0578b1b1c5807c7f29d4c')"
	if !strings.Contains(got, want) {
		t.Fatalf("expected to contain %q; got:\n%s", want, got)
	}
	if strings.Contains(got, "#HYPERVISORPKS=") {
		t.Fatalf("expected the original commented line to be replaced; got:\n%s", got)
	}
}

func TestApplyFlagsToConf_ArrayFlag_HypervisorPKs_MultiplePKs(t *testing.T) {
	cmd := makeApplyFlagsCmd()
	if err := cmd.Flags().Set("hvpks", "AAA,BBB,CCC"); err != nil {
		t.Fatalf("flag set: %v", err)
	}
	in := "#HYPERVISORPKS=('')\n"
	got := applyFlagsToConf(in, cmd)
	want := "HYPERVISORPKS=('AAA' 'BBB' 'CCC')"
	if !strings.Contains(got, want) {
		t.Fatalf("expected %q; got %q", want, got)
	}
}

func TestApplyFlagsToConf_ArrayFlag_TrimsAndDropsEmptyEntries(t *testing.T) {
	// User typed extra commas or whitespace — should be normalized,
	// not produce empty array entries.
	cmd := makeApplyFlagsCmd()
	if err := cmd.Flags().Set("survey", " AAA , , BBB , "); err != nil {
		t.Fatalf("flag set: %v", err)
	}
	in := "#SURVEYPKS=('')\n"
	got := applyFlagsToConf(in, cmd)
	want := "SURVEYPKS=('AAA' 'BBB')"
	if !strings.Contains(got, want) {
		t.Fatalf("expected %q; got %q", want, got)
	}
}

func TestApplyFlagsToConf_ArrayFlag_EmptyValueIsNoOp(t *testing.T) {
	// An empty or blank value means no keys, so the line must stay commented.
	cmd := makeApplyFlagsCmd()
	if err := cmd.Flags().Set("dmsgpty", ""); err != nil {
		t.Fatalf("flag set: %v", err)
	}
	in := "#DMSGPTYPKS=('')\n"
	got := applyFlagsToConf(in, cmd)
	if !strings.Contains(got, "#DMSGPTYPKS=('')") {
		t.Fatalf("expected commented template to be preserved; got:\n%s", got)
	}
}

func TestApplyFlagsToConf_ArrayFlag_UnsetFlagIsNoOp(t *testing.T) {
	// An unset flag must not change the line, even if it carries a default value.
	cmd := makeApplyFlagsCmd()
	in := "#HYPERVISORPKS=('')\n#DMSGPTYPKS=('')\n"
	got := applyFlagsToConf(in, cmd)
	if got != in {
		t.Fatalf("expected no changes when no array flags set; got:\n%s", got)
	}
}

func TestApplyFlagsToConf_ArrayFlag_AllTenFlagsCovered(t *testing.T) {
	// Every array variable must answer to its flag. This catches a map entry with no template
	// line, but not a new template line with no map entry.
	cases := []struct {
		flag, envKey string
	}{
		{"hvpks", "HYPERVISORPKS"},
		{"dmsgpty", "DMSGPTYPKS"},
		{"survey", "SURVEYPKS"},
		{"url", "SVCCONFADDR"},
		{"tpsetup", "TPSETUPPKS"},
		{"routesetup", "ROUTESETUPPKS"},
		{"vpnwl", "VPNSERVERWL"},
		{"proxywl", "PROXYSERVERWL"},
		{"skycoinwebnodes", "SKYCOINWEBNODES"},
		{"stun", "STUNSERVERS"},
	}
	for _, c := range cases {
		t.Run(c.flag, func(t *testing.T) {
			cmd := makeApplyFlagsCmd()
			if err := cmd.Flags().Set(c.flag, "X,Y"); err != nil {
				t.Fatalf("flag set: %v", err)
			}
			in := "#" + c.envKey + "=('')\n"
			got := applyFlagsToConf(in, cmd)
			want := c.envKey + "=('X' 'Y')"
			if !strings.Contains(got, want) {
				t.Fatalf("expected %q; got %q", want, got)
			}
		})
	}
}

func TestApplyFlagsToConf_BooleanFlag_StillWorks(t *testing.T) {
	// The array handler shares the line loop with the boolean one, so check booleans still work.
	cmd := makeApplyFlagsCmd()
	if err := cmd.Flags().Set("pkg", "true"); err != nil {
		t.Fatalf("flag set: %v", err)
	}
	in := "#PKGENV=true\n"
	got := applyFlagsToConf(in, cmd)
	if !strings.Contains(got, "\nPKGENV=true") && !strings.HasPrefix(got, "PKGENV=true") {
		t.Fatalf("expected PKGENV=true uncommented; got %q", got)
	}
}

func TestApplyFlagsToConf_ValueFlag_StillWorks(t *testing.T) {
	cmd := makeApplyFlagsCmd()
	if err := cmd.Flags().Set("cliaddr", "0.0.0.0:3435"); err != nil {
		t.Fatalf("flag set: %v", err)
	}
	in := "#CLIADDR=''\n"
	got := applyFlagsToConf(in, cmd)
	want := "CLIADDR='0.0.0.0:3435'"
	if !strings.Contains(got, want) {
		t.Fatalf("expected %q; got %q", want, got)
	}
}

func TestApplyFlagsToConf_MixedFlags(t *testing.T) {
	// Operator's actual repro: -qpij PK ⇒ -p (pkg, bool),
	// -i (ishv, bool), -j PK (hvpks, array).
	cmd := makeApplyFlagsCmd()
	if err := cmd.Flags().Set("pkg", "true"); err != nil {
		t.Fatalf("flag set: %v", err)
	}
	if err := cmd.Flags().Set("ishv", "true"); err != nil {
		t.Fatalf("flag set: %v", err)
	}
	if err := cmd.Flags().Set("hvpks", "PKa,PKb"); err != nil {
		t.Fatalf("flag set: %v", err)
	}

	in := strings.Join([]string{
		"#PKGENV=true",
		"#ISHYPERVISOR=true",
		"#HYPERVISORPKS=('')",
		"",
	}, "\n")
	got := applyFlagsToConf(in, cmd)

	for _, want := range []string{
		"PKGENV=true",
		"ISHYPERVISOR=true",
		"HYPERVISORPKS=('PKa' 'PKb')",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("expected %q in output; got:\n%s", want, got)
		}
	}
	// Negative: none of the original commented forms should survive.
	for _, gone := range []string{
		"#PKGENV=true",
		"#ISHYPERVISOR=true",
		"#HYPERVISORPKS=",
	} {
		if strings.Contains(got, gone) {
			t.Errorf("expected commented form %q to be replaced; got:\n%s", gone, got)
		}
	}
}
