package visorconfig

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A server chosen in the UI's flag panel is written as "--srv=old". Changing
// the server through SetAppPK must replace it, not add a second --srv.
func TestAppArgsSetEveryForm(t *testing.T) {
	const oldPK, newPK = "020338c4d39c9f3de34f93ec51281c89f3e5d780ba7dafb28064500d197e670b0e", "02aa66ae6a3750691cbbaf3cf260ff1f25fdac6739de5217f5fc0981182e191515"
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"equals form", []string{"--dns=1.1.1.1", "--srv=" + oldPK, "--killswitch"}, []string{"--dns=1.1.1.1", "--srv", newPK, "--killswitch"}},
		{"separate form", []string{"--srv", oldPK, "--killswitch"}, []string{"--srv", newPK, "--killswitch"}},
		{"single dash", []string{"-srv", oldPK}, []string{"--srv", newPK}},
		{"absent", []string{"--killswitch"}, []string{"--killswitch", "--srv", newPK}},
		// The config of the visor that reported the bug.
		{"duplicates", []string{"--dns=1.1.1.1", "--srv=" + oldPK, "--srv", "0" + oldPK[1:], "--killswitch", "--dns", "1.1.1.1"},
			[]string{"--dns=1.1.1.1", "--srv", newPK, "--killswitch", "--dns", "1.1.1.1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := appArgsSet(tc.args, "--srv", newPK)
			require.Equal(t, tc.want, got)
			require.Equal(t, newPK, AppArgValue(got, "srv"))
		})
	}
	require.Equal(t, []string{"--killswitch"}, appArgsSet([]string{"--srv=" + oldPK, "--killswitch", "--srv", oldPK}, "--srv", ""))
}

func TestAppArgValue(t *testing.T) {
	require.Equal(t, "b", AppArgValue([]string{"--srv=a", "--killswitch", "-srv", "b"}, "srv"))
	require.Equal(t, "a", AppArgValue([]string{"--dns", "1.1.1.1", "--srv=a"}, "--srv"))
	require.Equal(t, "", AppArgValue([]string{"--killswitch", "--srv"}, "srv"))
	require.Equal(t, "", AppArgValue([]string{"srv", "a"}, "srv"))
}

func TestAppArgBool(t *testing.T) {
	for _, c := range []struct {
		args []string
		name string
		want bool
	}{
		{nil, "--killswitch", false},
		{nil, "--secure", true},
		{[]string{"--killswitch"}, "--killswitch", true},
		{[]string{"--killswitch", "--killswitch=false"}, "--killswitch", false},
		{[]string{"--secure=false"}, "secure", false},
		{[]string{"-secure"}, "--secure", true},
	} {
		if got := AppArgBool(c.args, c.name); got != c.want {
			t.Errorf("AppArgBool(%v, %s) = %v", c.args, c.name, got)
		}
	}
}
