// Package clidmsg cmd/skywire-cli/commands/dmsg/chat.go c4-vis-cli
//
// dmsg-only chat for when the local visor is down. It uses its own key and dmsg client, with
// the framed JSON wire of the visor-app skychat (#2504).
package clidmsg

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
)

const (
	// chatDmsgPort is the default listen port, clear of the visor's reserved ports and app port
	// range so both can coexist. --port overrides it.
	chatDmsgPort = uint16(9001)
	// chatMaxFrameSize bounds the claimed frame length, matching visor-app skychat's limit.
	chatMaxFrameSize = 64 * 1024
)

var (
	chatTo   string
	chatPort uint16
)

func init() {
	chatCmd.Flags().SortFlags = false
	chatCmd.Flags().VarP(&sk, "sk", "s",
		"secret key for the standalone dmsg client (a random one is generated if unset; required for stable identity across sessions)")
	chatCmd.Flags().StringVarP(&chatTo, "to", "t", "",
		"recipient public key (optional; TUI prompts if omitted)")
	chatCmd.Flags().Uint16VarP(&chatPort, "port", "p", chatDmsgPort,
		"local dmsg port to listen on for inbound chat")
	chatCmd.Flags().StringVarP(&logLvl, "loglvl", "l", "fatal",
		"[ debug | warn | error | fatal | panic | trace | info ]")
	if env := os.Getenv("DMSG_SK"); env != "" {
		sk.Set(env) //nolint:errcheck,gosec
	}
}

var chatCmd = &cobra.Command{
	Use:   "chat",
	Short: "Interactive chat over dmsg (standalone, no visor required)",
	Long: `DMSG chat — interactive 1:1 messaging directly over the dmsg network.

Standalone tool: stands up its own dmsg.Client using --sk (or a
randomly-generated key if --sk is omitted), listens on --port for
inbound, dials peers over dmsg for outbound. Use this when the local
visor is down or absent and you still need to reach a peer.

Identity note: --sk gives the standalone client a stable public key.
Without --sk, every invocation gets a fresh PK and any peer trying to
reach you needs to be re-told the new PK. Set DMSG_SK env or pass
--sk to keep an identity across sessions.

Recipient: pass --to <pk> to pin the conversation, or run without
--to to drop into pick-a-peer mode (the TUI prompts).

Ctrl+C / Esc to quit.`,
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	RunE: func(cmd *cobra.Command, _ []string) error {
		log := logging.MustGetLogger("dmsg-chat")
		if logLvl != "" {
			if lvl, err := logging.LevelFromString(logLvl); err == nil {
				logging.SetLevel(lvl)
			}
		}

		// Without --sk the PK is new on each run.
		myPK, mySK := resolveChatIdentity(sk)
		if !cmd.Flags().Changed("sk") && os.Getenv("DMSG_SK") == "" {
			cmdutil.Eprintf("WARN: ephemeral identity. Your PK is %s — peers can't reach you across sessions. Use --sk or DMSG_SK= for a stable identity.\n\n",
				myPK)
		}

		// Validate --to up front if provided. Empty value drops the
		// TUI into pick-a-peer mode.
		recipient := ""
		if chatTo != "" {
			var rpk cipher.PubKey
			if err := rpk.Set(chatTo); err != nil {
				return fmt.Errorf("invalid --to public key %q: %w", chatTo, err)
			}
			recipient = rpk.String()
		}

		ctx, cancel := cmdutil.SignalContext(context.Background(), log)
		defer cancel()

		dmsgC, closeDmsg, err := startDmsgClient(ctx, log, myPK, mySK)
		if err != nil {
			return fmt.Errorf("dmsg client: %w", err)
		}
		defer closeDmsg()

		// Each stream has its own reader, feeding inCh, which the TUI drains through tea.Cmd.
		listener, err := dmsgC.Listen(chatPort)
		if err != nil {
			return fmt.Errorf("dmsg listen :%d: %w", chatPort, err)
		}
		defer listener.Close() //nolint:errcheck
		log.WithField("port", chatPort).Info("dmsg chat listening")

		inCh := make(chan incomingChatMsg, 64)
		errCh := make(chan error, 1)
		go acceptInbound(ctx, listener, log, inCh, errCh)

		cmdutil.Eprintf("Your PK: %s\nListening on :%d\n\n", myPK, chatPort)

		return runChatTUI(ctx, log, dmsgC, myPK, recipient, inCh, errCh)
	},
}

// resolveChatIdentity returns the pair of skFlag if it is valid, else a fresh one.
func resolveChatIdentity(skFlag cipher.SecKey) (cipher.PubKey, cipher.SecKey) {
	pk, err := skFlag.PubKey()
	if err == nil {
		return pk, skFlag
	}
	gpk, gsk := cipher.GenerateKeyPair()
	return gpk, gsk
}

// incomingChatMsg is one inbound message after framing + JSON decode.
type incomingChatMsg struct {
	SenderPK string    `json:"sender"`
	Message  string    `json:"message"`
	TS       time.Time `json:"ts"`
	Network  string    `json:"network"`
}

// outgoingChatMsg is what we marshal + send on the wire.
type outgoingChatMsg = incomingChatMsg

func acceptInbound(ctx context.Context, l net.Listener, log *logging.Logger,
	out chan<- incomingChatMsg, errs chan<- error) {
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() == nil {
				select {
				case errs <- err:
				default:
				}
			}
			return
		}
		go readInbound(ctx, c, log, out)
	}
}

func readInbound(ctx context.Context, c net.Conn, log *logging.Logger, out chan<- incomingChatMsg) {
	defer c.Close() //nolint:errcheck
	for {
		payload, err := readFrame(c)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				log.WithError(err).Debug("inbound read")
			}
			return
		}
		var msg incomingChatMsg
		if err := json.Unmarshal(payload, &msg); err != nil {
			log.WithError(err).Debug("inbound unmarshal")
			continue
		}
		if addr, ok := c.RemoteAddr().(dmsg.Addr); ok {
			// The connection proves the key. The message can name any.
			msg.SenderPK = addr.PK.String()
		}
		select {
		case <-ctx.Done():
			return
		case out <- msg:
		}
	}
}

// readFrame reads one length-prefixed message in the visor-app skychat wire format (#2504).
func readFrame(c net.Conn) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(hdr[:])
	if length == 0 {
		return nil, errors.New("chat: zero-length frame")
	}
	if length > chatMaxFrameSize {
		return nil, fmt.Errorf("chat: frame %d > max %d (peer running old unframed skychat?)", length, chatMaxFrameSize)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(c, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func writeFrame(c net.Conn, payload []byte) error {
	if len(payload) == 0 {
		return errors.New("chat: empty payload")
	}
	if len(payload) > chatMaxFrameSize {
		return fmt.Errorf("chat: payload %d > max %d", len(payload), chatMaxFrameSize)
	}
	// One Write, so that two messages sent at once cannot mix.
	frame := binary.BigEndian.AppendUint32(make([]byte, 0, 4+len(payload)), uint32(len(payload))) //nolint:gosec
	_, err := c.Write(append(frame, payload...))
	return err
}

// The TUI is like skychat's chat.go but uses DialStream, not a local HTTP server.

type chatRow struct {
	When   time.Time
	Sender string
	Body   string
	Err    string // when set, this is a send-failure row (red)
	Self   bool   // true for messages we sent
}
