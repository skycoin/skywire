package ui2

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestChatFileVideo wants a video file to play in the message, as
// skychat's own page does, and other files to keep only the download link.
func TestChatFileVideo(t *testing.T) {
	c := Chat{PK: "02aa"}
	f := c.fileOf(ChatMsg{FileName: "rec.mp4", FileURL: "/files/rec.mp4"})
	require.Equal(t, "api/visors/02aa/skychat/proxy/files/rec.mp4", f.Video)
	var out strings.Builder
	require.NoError(t, chatFile(f).Render(context.Background(), &out))
	require.Contains(t, out.String(), `<video class="tg-video" src="api/visors/02aa/skychat/proxy/files/rec.mp4"`)

	require.Empty(t, c.fileOf(ChatMsg{FileName: "notes.txt", FileURL: "/files/notes.txt"}).Video)
	require.Empty(t, c.fileOf(ChatMsg{FileName: "rec.mp4", FileStatus: "refused-size"}).Video)
}
