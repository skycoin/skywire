// Package cliskychat cmd/skywire-cli/commands/skychat/pin.go c4-vis-cli
package cliskychat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
)

var pinCmd = &cobra.Command{
	Use:   "pin [chat]",
	Short: "Pin a chat to the top of the chat list, or list the pinned chats",
	Long: `Pin a chat to the top of the chat list the hypervisor UI shows. A chat is a
peer's public key, alias or contact name, or a group ID. The newest pin goes
on top. With no chat, list the pinned chats, top first.`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		if len(args) == 0 {
			pinsPrint(cmd, pinsCall(cmd, nil))
			return
		}
		pinsPrint(cmd, pinsCall(cmd, map[string]any{"key": pinKey(args[0]), "pinned": true}))
	},
}

var unpinCmd = &cobra.Command{
	Use:   "unpin <chat>",
	Short: "Unpin a chat from the top of the chat list",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		pinsPrint(cmd, pinsCall(cmd, map[string]any{"key": pinKey(args[0]), "pinned": false}))
	},
}

// pinKey is the thread key of a chat argument: the key of a peer named by
// key, alias or contact, else the argument itself as a group ID.
func pinKey(arg string) string {
	if pk, err := resolveTarget(arg); err == nil {
		return pk.Hex()
	}
	return arg
}

// pinsCall reads the pinned list, or changes it when body is set, through
// skychat's /pins.
func pinsCall(cmd *cobra.Command, body map[string]any) []string {
	method, rd := http.MethodGet, io.Reader(nil)
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		method, rd = http.MethodPost, bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, fmt.Sprintf("http://%s/pins", httpAddr), rd)
	if err != nil {
		internal.PrintFatalError(cmd.Flags(), err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := chatClient.Do(req)
	if err != nil {
		internal.PrintFatalError(cmd.Flags(), fmt.Errorf("chat app unreachable at %s: %w", httpAddr, err))
	}
	defer resp.Body.Close()         //nolint:errcheck
	out, _ := io.ReadAll(resp.Body) //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		internal.PrintFatalError(cmd.Flags(), fmt.Errorf("pins: server %d: %s", resp.StatusCode, strings.TrimSpace(string(out))))
	}
	var st struct {
		Pinned []string `json:"pinned"`
	}
	if err := json.Unmarshal(out, &st); err != nil {
		internal.PrintFatalError(cmd.Flags(), fmt.Errorf("decode pins: %w", err))
	}
	return st.Pinned
}

func pinsPrint(cmd *cobra.Command, keys []string) {
	var b strings.Builder
	for _, k := range keys {
		if a := lookupAlias(k); a != "" {
			fmt.Fprintf(&b, "%s  %s\n", k, a)
		} else {
			fmt.Fprintln(&b, k)
		}
	}
	if len(keys) == 0 {
		b.WriteString("no pinned chats\n")
	}
	if keys == nil {
		keys = []string{}
	}
	internal.PrintOutput(cmd.Flags(), keys, b.String())
}
