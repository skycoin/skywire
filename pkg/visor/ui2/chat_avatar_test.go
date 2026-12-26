package ui2

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestChatAvatarDataURL wants a stored avatar data URL in the img src. templ's URL check
// would replace it with about:invalid.
func TestChatAvatarDataURL(t *testing.T) {
	for _, img := range []string{"data:image/png;base64,iVBORw0KGgo=", "data:image/jpeg;base64,/9j/4AAQ"} {
		var out strings.Builder
		require.NoError(t, chatAvatar("02aa", "Ywena", img, "lg").Render(context.Background(), &out))
		require.Contains(t, out.String(), `src="`+img+`"`)
	}
	for _, img := range []string{"data:text/html;base64,PHNjcmlwdD4=", "javascript:alert(1)"} {
		var out strings.Builder
		require.NoError(t, chatAvatar("02aa", "Ywena", img, "lg").Render(context.Background(), &out))
		require.NotContains(t, out.String(), img)
		require.Contains(t, out.String(), "about:invalid")
	}
}
