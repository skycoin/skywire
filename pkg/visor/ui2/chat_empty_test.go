package ui2

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestChatEmptyOffersJoinOnlyWithoutGroups(t *testing.T) {
	page := func(c Chat) string {
		var b bytes.Buffer
		require.NoError(t, chatEmptyMain(c).Render(context.Background(), &b))
		return b.String()
	}
	require.Contains(t, page(Chat{}), "data-join-open")
	require.NotContains(t, page(Chat{Groups: []visorapi.GroupInfo{{ID: "g1"}}}), "data-join-open")
}
