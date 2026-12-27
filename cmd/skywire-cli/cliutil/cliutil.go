// Package cliutil cmd/skywire-cli/cliutil/cliutil.go c4-vis-cli
package cliutil

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/skycoin/skywire/pkg/cmdutil"

	rpc "github.com/0magnet/gobrpc"
	"github.com/bitfield/script"
	"github.com/google/uuid"
	"github.com/spf13/pflag"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/logging"
)

var log = logging.MustGetLogger("skywire-cli")

// JSONString is the name of the json flag
var JSONString = "json"

// Catch handles errors for skywire-cli commands packages
func Catch(cmdFlags *pflag.FlagSet, err error) {
	if err != nil {
		PrintFatalError(cmdFlags, err)
	}
}

// PrintFatalError prints an error and exits 1. In --json mode the JSON error goes to stderr,
// so success output on stdout stays parseable.
//
//nolint:errcheck
func PrintFatalError(cmdFlags *pflag.FlagSet, err error) {
	jsonOut, _ := cmdFlags.GetBool(JSONString)
	if jsonOut {
		writeJSONError(cmdutil.Stderr(), err)
		cmdutil.Exit(1)
	}
	log.Fatal(err)
}

// PrintFatalRPCError prints fatal RPC errors for skywire-cli commands packages
func PrintFatalRPCError(cmdFlags *pflag.FlagSet, err error) {
	PrintFatalError(cmdFlags, rpcError(err))
}

// rpcError keeps a refusal the visor sent as it is, and explains any other
// failure as the visor being unreachable or too old for the call.
func rpcError(err error) error {
	var se rpc.ServerError
	if errors.As(err, &se) && !strings.Contains(string(se), "can't find") {
		return err
	}
	return fmt.Errorf("Failed to connect to visor RPC or RPC method not found; is skywire running?: %v", err)
}

// PrintError prints an error, as JSON to stderr in --json mode and by the logger otherwise.
//
//nolint:errcheck
func PrintError(cmdFlags *pflag.FlagSet, err error) {
	jsonOut, _ := cmdFlags.GetBool(JSONString)
	if jsonOut {
		writeJSONError(cmdutil.Stderr(), err)
		return
	}
	log.Error(err)
}

// ParsePK parses a public key
func ParsePK(cmdFlags *pflag.FlagSet, name, v string) cipher.PubKey {
	var pk cipher.PubKey
	err := pk.Set(v)
	if err != nil {
		PrintFatalError(cmdFlags, fmt.Errorf("failed to parse <%s>: %v", name, err))
	}
	return pk
}

// ParseUUID parses a uuid
func ParseUUID(cmdFlags *pflag.FlagSet, name, v string) uuid.UUID {
	id, err := uuid.Parse(v)
	if err != nil {
		PrintFatalError(cmdFlags, fmt.Errorf("failed to parse <%s>: %v", name, err))
	}
	return id
}

// CLIOutput is the legacy success envelope, kept for external callers that import it. New
// code must not build it, since PrintOutput emits raw JSON values.
type CLIOutput struct {
	Output any    `json:"output,omitempty"`
	Err    string `json:"error,omitempty"`
}

// PrintOutput prints the value as raw JSON with no envelope in --json mode, or the human
// text. Errors go to stderr through PrintError, so a pipe sees only values.
//
//nolint:errcheck
func PrintOutput(cmdFlags *pflag.FlagSet, outputJSON, output any) {
	// cliout handles --shape and --jq so this helper and cliout.Print behave the same.
	if shape, _ := cmdFlags.GetBool(cliout.ShapeFlag); shape {
		if outputJSON == nil {
			return
		}
		b, err := json.MarshalIndent(cliout.Skeleton(outputJSON), "", "  ")
		if err != nil {
			cmdutil.Eprintln(err)
			cmdutil.Exit(1)
		}
		cmdutil.Print(string(b) + "\n")
		return
	}
	jqFilter, _ := cmdFlags.GetString(cliout.JQFlag)
	jsonOut, _ := cmdFlags.GetBool(JSONString)
	if jsonOut || jqFilter != "" {
		if outputJSON == nil {
			return
		}
		b, err := json.MarshalIndent(outputJSON, "", "  ")
		if err != nil {
			cmdutil.Eprintln(err)
			cmdutil.Exit(1)
		}
		if jqFilter != "" {
			filtered, err := cliout.ApplyJQ(b, jqFilter)
			if err != nil {
				cmdutil.Eprintln(err)
				cmdutil.Exit(1)
			}
			cmdutil.Print(filtered)
			return
		}
		cmdutil.Print(string(b) + "\n")
		return
	}
	if output != "" {
		cmdutil.Print(output)
	}
}

// writeJSONError writes `{"error": "..."}` and a newline to w.
//
//nolint:errcheck
func writeJSONError(w io.Writer, err error) {
	errJSON := struct {
		Err string `json:"error"`
	}{Err: err.Error()}
	b, mErr := json.MarshalIndent(errJSON, "", "  ")
	if mErr != nil {
		fmt.Fprintln(w, mErr)
		return
	}
	fmt.Fprint(w, string(b)+"\n")
}

// GetData was removed. Use clirpc.FetchCachedServiceURL, which tries visor RPC, then direct
// dmsg, then HTTP, and so honors the visor's configured transport.

// CheckDirectViaScheme rejects a dmsg:// or skynet:// visor target on commands whose local
// --via shadows the root one and means a direct dial, which would fail later and unclearly.
func CheckDirectViaScheme(cmdFlags *pflag.FlagSet, value, want string) {
	if value == "" {
		return
	}
	for _, scheme := range []string{"dmsg://", "skynet://", "tp://"} {
		if len(value) >= len(scheme) && value[:len(scheme)] == scheme {
			PrintFatalError(cmdFlags, fmt.Errorf(
				"--via on this command means %s, not a remote-visor target; %q is the root command's --via form, which this command's own --via shadows",
				want, value))
		}
	}
}

// PrintPipe runs a script pipeline through PrintOutput so --json, --jq and --shape apply.
// JSON is an array of non-empty lines, and human output is the pipeline text unchanged.
func PrintPipe(cmdFlags *pflag.FlagSet, p *script.Pipe) {
	out, err := p.String()
	if err != nil {
		PrintFatalError(cmdFlags, err)
	}
	lines := []string{}
	for l := range strings.SplitSeq(strings.TrimRight(out, "\n"), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	PrintOutput(cmdFlags, lines, out)
}

// PrintRawJSON renders a serialized JSON document through PrintOutput, so --jq and --shape
// address its structure and not its text.
func PrintRawJSON(cmdFlags *pflag.FlagSet, raw, human string) {
	if raw == "" {
		PrintOutput(cmdFlags, nil, human)
		return
	}
	PrintOutput(cmdFlags, json.RawMessage(raw), human)
}
