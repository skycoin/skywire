package clivisor

import (
	"bytes"
	"context"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cmdutil"
)

// The fields of a line come in one order, and a byte count as a whole number.
func TestLogEntryFieldsReadable(t *testing.T) {
	cmd := &cobra.Command{Use: "log", Run: func(*cobra.Command, []string) {
		printLogEntry(`{"time":"T","level":"info","_module":"forward_access","msg":"connection","port":8080,"bytes_out":5242880,"peer":"p"}`, &logFilter{}, false)
	}}
	var out bytes.Buffer
	cmdutil.Run(context.Background(), cmd, []string{}, nil, &out, &out)
	require.Equal(t, "  T  INFO   [forward_access]  connection  bytes_out=5242880 peer=p port=8080\n", out.String())
}
