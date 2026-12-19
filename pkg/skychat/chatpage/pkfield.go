// Package chatpage pkg/skychat/chatpage/pkfield.go c4-app-chat
package chatpage

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/skycoin/skywire/pkg/cipher"
	skychataddr "github.com/skycoin/skywire/pkg/skychat/address"
)

// pkHexLen is how many hex characters a public key has.
const pkHexLen = 66

// pkFieldClean is a pasted key field without the spaces, line breaks and
// invisible format characters (Unicode Cf, such as U+200B and U+FEFF) a copy
// from a page or a chat app can carry.
func pkFieldClean(field string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, field)
}

// pkFieldError says what is wrong with a typed key. The page shows it
// through i18n key Key with Args.
type pkFieldError struct {
	Key  string
	Args []string
	msg  string
}

func (e pkFieldError) Error() string { return e.msg }

// pkFieldParse reads the public key in a key field the user typed or
// pasted. It also returns the cleaned hex.
func pkFieldParse(field string) (cipher.PubKey, string, error) {
	v := pkFieldClean(field)
	var pk cipher.PubKey
	if n := utf8.RuneCountInString(v); n != pkHexLen {
		return pk, v, pkFieldError{Key: "ui2.chat.key-length", Args: []string{"count", strconv.Itoa(n)},
			msg: fmt.Sprintf("a public key has %d hex characters, this one has %d", pkHexLen, n)}
	}
	if i := strings.IndexFunc(v, func(r rune) bool { return !strings.ContainsRune("0123456789abcdefABCDEF", r) }); i >= 0 {
		c, _ := utf8.DecodeRuneInString(v[i:])
		return pk, v, pkFieldError{Key: "ui2.chat.key-not-hex", Args: []string{"char", string(c)},
			msg: fmt.Sprintf("a public key is hex, this one has %q", c)}
	}
	if err := pk.Set(v); err != nil {
		return pk, v, pkFieldError{Key: "ui2.chat.bad-key", msg: err.Error()}
	}
	return pk, v, nil
}

// joinAddressCheck checks the key in a skychat:// address of the join field,
// so a bad paste gets the same plain error as the other key fields. The
// visor checks the rest (pkg/skychat/address.Parse).
func joinAddressCheck(addr string) error {
	if addr == "" {
		return nil
	}
	if len(addr) >= len(skychataddr.Scheme) && strings.EqualFold(addr[:len(skychataddr.Scheme)], skychataddr.Scheme) {
		addr = addr[len(skychataddr.Scheme):]
	}
	key, _, _ := strings.Cut(strings.TrimSuffix(addr, "/"), "/")
	_, _, err := pkFieldParse(key)
	return err
}
