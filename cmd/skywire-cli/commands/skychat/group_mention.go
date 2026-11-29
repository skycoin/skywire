// Package cliskychat cmd/skywire-cli/commands/skychat/group_mention.go c4-vis-cli
package cliskychat

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

var (
	groupMembersNoFetch bool
	groupSendMentions   []string
)

// groupNameFetchMax is how many profile fetches run at once.
const groupNameFetchMax = 8

// groupMentionSetup adds the members command and the send --mention flag.
func groupMentionSetup() {
	groupMembersCmd.Flags().BoolVar(&groupMembersNoFetch, "no-fetch", false, "name members from the contact book only, without asking each member for its profile")
	groupSendCmd.Flags().StringArrayVar(&groupSendMentions, "mention", nil,
		"mention a member by PK, alias or contact name; @NAME in the text becomes the mention, else it goes first. Repeat for many")
	groupCmd.AddCommand(groupMembersCmd)
}

// groupNameBook names keys in group output: the contact book first, then the
// profile name the key published.
type groupNameBook struct {
	api      visorapi.API
	mu       sync.Mutex
	contacts map[cipher.PubKey]string
	profiles map[cipher.PubKey]string
	asked    map[cipher.PubKey]bool
}

func groupNameBookLoad(api visorapi.API) *groupNameBook {
	b := &groupNameBook{api: api, contacts: map[cipher.PubKey]string{}, profiles: map[cipher.PubKey]string{}, asked: map[cipher.PubKey]bool{}}
	if api == nil {
		return b
	}
	if list, err := api.ContactsList(); err == nil {
		for _, c := range list {
			for _, k := range c.Keys {
				if c.Name != "" {
					b.contacts[k] = c.Name
				}
			}
		}
	}
	return b
}

// groupNamesLoad opens the name book and this visor's key for listen and
// history. Without the visor RPC both stay empty.
func groupNamesLoad(cmd *cobra.Command) (*groupNameBook, cipher.PubKey) {
	api, err := clirpc.ClientQuiet(cmd.Flags())
	if err != nil {
		return groupNameBookLoad(nil), cipher.PubKey{}
	}
	return groupNameBookSelf(api)
}

// groupNameBookSelf opens the name book with this visor's own profile name
// in it, and returns this visor's key.
func groupNameBookSelf(api visorapi.API) (*groupNameBook, cipher.PubKey) {
	b := groupNameBookLoad(api)
	p, err := api.ProfileGet()
	if err != nil {
		return b, cipher.PubKey{}
	}
	if p.Name != "" {
		b.profiles[p.PK] = p.Name
	}
	return b, p.PK
}

// groupMessageOut is one message as listen and history print it: the
// --json object, or the line with each mention named.
func (b *groupNameBook) groupMessageOut(self cipher.PubKey, m groupMessageJSON, jsonMode, raw bool) string {
	if jsonMode {
		m.Mentions = b.mentionsJSON(m.Body)
		m.MentionsYou = !self.Null() && skychatgroup.MentionIncludes(m.Body, self)
		out, err := json.Marshal(m)
		if err != nil {
			return ""
		}
		return string(out)
	}
	body := b.MentionNamed(m.Body)
	if !raw {
		body = escapeForOneLine(body)
	}
	return fmt.Sprintf("[%s] [%s] %s: %s", m.TS.Format(time.RFC3339), m.GroupID, m.SenderPK, body)
}

// Name is pk's contact name, else its profile name, and where it came from.
func (b *groupNameBook) Name(pk cipher.PubKey) (string, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n := b.contacts[pk]; n != "" {
		return n, "contact"
	}
	if n := b.profiles[pk]; n != "" {
		return n, "profile"
	}
	return "", ""
}

// Fetch asks each key without a contact name for its profile, and waits.
func (b *groupNameBook) Fetch(pks []cipher.PubKey) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, groupNameFetchMax)
	for _, pk := range pks {
		if !b.claim(pk) {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			b.fetchOne(pk)
			<-slots
		}()
	}
	wg.Wait()
}

// FetchLater asks for the profiles in the background, for a stream.
func (b *groupNameBook) FetchLater(pks []cipher.PubKey) {
	for _, pk := range pks {
		if b.claim(pk) {
			go b.fetchOne(pk)
		}
	}
}

func (b *groupNameBook) claim(pk cipher.PubKey) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.api == nil || b.asked[pk] || b.contacts[pk] != "" {
		return false
	}
	b.asked[pk] = true
	return true
}

func (b *groupNameBook) fetchOne(pk cipher.PubKey) {
	p, err := b.api.ProfileFetch(pk)
	if err != nil || p.Name == "" {
		return
	}
	b.mu.Lock()
	b.profiles[pk] = p.Name
	b.mu.Unlock()
}

// MentionNamed writes each mention in body as @ and the name, where one is
// known. A key without a name stays whole.
func (b *groupNameBook) MentionNamed(body string) string {
	if !strings.Contains(body, skychatgroup.MentionPrefix) {
		return body
	}
	var out strings.Builder
	for _, p := range skychatgroup.MentionParts(body) {
		if n, _ := b.Name(p.PK); !p.PK.Null() && n != "" {
			out.WriteString(skychatgroup.MentionPrefix + n)
			continue
		}
		out.WriteString(p.Text)
	}
	return out.String()
}

// groupMentionJSON is one mention in listen and history --json output.
type groupMentionJSON struct {
	PK   cipher.PubKey `json:"pk"`
	Name string        `json:"name,omitempty"`
}

func (b *groupNameBook) mentionsJSON(body string) []groupMentionJSON {
	var out []groupMentionJSON
	for _, pk := range skychatgroup.MentionKeys(body) {
		n, _ := b.Name(pk)
		out = append(out, groupMentionJSON{PK: pk, Name: n})
	}
	return out
}

// groupMessageJSON is one message in listen and history --json output.
type groupMessageJSON struct {
	TS          time.Time          `json:"ts"`
	GroupID     string             `json:"group_id"`
	SenderPK    string             `json:"sender_pk"`
	Body        string             `json:"body"`
	Mentions    []groupMentionJSON `json:"mentions,omitempty"`
	MentionsYou bool               `json:"mentions_you,omitempty"`
}

// groupMentionBody applies send --mention: each target's @NAME in text
// becomes its mention, and a target the text does not name goes first.
func groupMentionBody(text string, targets []string) (string, error) {
	var lead []string
	for _, t := range targets {
		pk, err := resolveTarget(strings.TrimPrefix(t, skychatgroup.MentionPrefix))
		if err != nil {
			return "", err
		}
		label := skychatgroup.MentionPrefix + strings.TrimPrefix(t, skychatgroup.MentionPrefix)
		switch {
		case skychatgroup.MentionIncludes(text, pk):
		case strings.Contains(text, label):
			text = strings.ReplaceAll(text, label, skychatgroup.MentionText(pk))
		default:
			lead = append(lead, skychatgroup.MentionText(pk))
		}
	}
	if len(lead) > 0 {
		text = strings.Join(lead, " ") + " " + text
	}
	return text, nil
}

// groupMemberRow is one member in group members output.
type groupMemberRow struct {
	PK         cipher.PubKey `json:"pk"`
	Role       string        `json:"role,omitempty"`
	Name       string        `json:"name,omitempty"`
	NameSource string        `json:"name_source,omitempty"`
	Muted      bool          `json:"muted,omitempty"`
}

var groupMembersCmd = &cobra.Command{
	Use:   "members <group-id>",
	Short: "List a group's members with their names",
	Long: `List a group's members, owner and admins first, each with its name: the
contact book name, else the skychat profile name the member published, which
is fetched from each member over the network unless --no-fetch is given.

Add a member to the contact book with: skywire cli contacts add NAME --key PK`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		info, err := rpcClient.GroupGet(args[0])
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		book := groupNameBookLoad(rpcClient)
		if !groupMembersNoFetch {
			book.Fetch(info.Members)
		}
		rows := groupMemberRows(info, book)
		var b strings.Builder
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "PK\tROLE\tNAME\tFROM\tMUTED") //nolint:errcheck
		for _, r := range rows {
			muted := ""
			if r.Muted {
				muted = "muted"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.PK, r.Role, escapeForOneLine(r.Name), r.NameSource, muted) //nolint:errcheck
		}
		_ = tw.Flush() //nolint:errcheck
		internal.PrintOutput(cmd.Flags(), rows, b.String())
	},
}

func groupMemberRows(info visorapi.GroupInfo, book *groupNameBook) []groupMemberRow {
	rows := make([]groupMemberRow, 0, len(info.Members))
	for _, pk := range info.Members {
		r := groupMemberRow{PK: pk, Muted: slices.Contains(info.Muted, pk)}
		switch {
		case pk == info.OwnerPK:
			r.Role = "owner"
		case slices.Contains(info.Admins, pk):
			r.Role = "admin"
		}
		r.Name, r.NameSource = book.Name(pk)
		rows = append(rows, r)
	}
	rank := map[string]int{"owner": 0, "admin": 1, "": 2}
	slices.SortStableFunc(rows, func(a, b groupMemberRow) int { return rank[a.Role] - rank[b.Role] })
	return rows
}
