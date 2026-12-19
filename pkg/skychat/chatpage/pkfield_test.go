package chatpage

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/visor/ui2"
)

const pkFieldTestKey = "02ba3a2bf3b9262932cd36a5288b17fac5f2b61671d5620ca9422a0281b3b8a709"

// TestPKFieldParsePasted checks a key pasted with spaces, line breaks and
// zero-width characters reads as the key.
func TestPKFieldParsePasted(t *testing.T) {
	for name, field := range map[string]string{
		"spaces":     "  " + pkFieldTestKey + " \t",
		"newline":    pkFieldTestKey[:33] + "\n" + pkFieldTestKey[33:] + "\r\n",
		"zero-width": "\u200b" + pkFieldTestKey[:20] + "\u200c\u200d" + pkFieldTestKey[20:] + "\u2060\ufeff",
		"nbsp":       "\u00a0" + pkFieldTestKey + "\u3000",
	} {
		pk, hex, err := pkFieldParse(field)
		require.NoError(t, err, name)
		require.Equal(t, pkFieldTestKey, hex, name)
		require.Equal(t, pkFieldTestKey, pk.Hex(), name)
	}
	require.Equal(t, JoinArgs(" skychat://"+pkFieldTestKey+"\u200b\n").Address, "skychat://"+pkFieldTestKey)
	require.NoError(t, joinAddressCheck("SKYCHAT://"+pkFieldTestKey+"/"))
	require.NoError(t, joinAddressCheck(""))
}

// TestPKFieldParseErrors checks a bad key says what is wrong, in the page's
// language.
func TestPKFieldParseErrors(t *testing.T) {
	cases := []struct {
		field, key, en, zh string
	}{
		{pkFieldTestKey[:64], "ui2.chat.key-length",
			"A public key has 66 hex characters, this one has 64.", "公钥应有 66 个十六进制字符，这个有 64 个。"},
		{pkFieldTestKey[:65] + "g", "ui2.chat.key-not-hex",
			`A public key has only hex characters, 0-9 and a-f, and this one has "g".`, "公钥只能包含十六进制字符（0-9 和 a-f），这个包含“g”。"},
		{"05" + pkFieldTestKey[2:], "ui2.chat.bad-key", "That is not a public key.", "这不是公钥。"},
	}
	for _, tc := range cases {
		_, _, err := pkFieldParse(tc.field)
		var e pkFieldError
		require.ErrorAs(t, err, &e, tc.field)
		require.Equal(t, tc.key, e.Key)
		for lang, want := range map[string]string{"en": tc.en, "zh": tc.zh} {
			ctx := ui2.With(context.Background(), ui2.Page{Lang: lang}, ui2.NewCatalog(ui2.Translations()))
			require.Equal(t, want, ui2.T(ctx, e.Key, e.Args...), lang)
		}
	}
	require.Error(t, joinAddressCheck("skychat://"+pkFieldTestKey[:60]+"/x"))
}
