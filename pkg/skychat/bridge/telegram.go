// Package bridge pkg/skychat/bridge/telegram.go c3-app-chat
package bridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/skycoin/skywire/pkg/logging"
)

// Prefixes mark which network a relayed line came from. The skychat side
// also uses TelegramPrefix to recognize the bridge's own posts.
const (
	TelegramPrefix = "[TG] "
	SkychatPrefix  = "[skychat] "
)

// telegramTextLimit is the sendMessage text limit.
// https://core.telegram.org/bots/api#sendmessage
const telegramTextLimit = 4096

const (
	seenLimit       = 1024
	sentEchoLimit   = 256
	profileCacheTTL = 10 * time.Minute
	profileMissTTL  = time.Minute
	backoffMin      = time.Second
	backoffMax      = time.Minute
	// backfillGrace is how far behind the newest relayed message a skychat
	// message may be and still go to Telegram, for a member who posted offline.
	backfillGrace = 24 * time.Hour
)

// GroupMessage is one message from the skychat group.
type GroupMessage struct {
	TimestampNs int64
	SenderPK    string
	Body        string
}

// SkychatGroup is the bridge's view of one skychat group on a visor.
type SkychatGroup interface {
	// Send posts text to the group as the visor.
	Send(ctx context.Context, text string) error
	// Stream delivers group messages newer than sinceNs, then live ones,
	// until ctx ends or the connection fails. sinceNs 0 means live only.
	Stream(ctx context.Context, sinceNs int64, deliver func(GroupMessage)) error
	// SelfPK is the hex public key of the visor the bridge posts as.
	SelfPK(ctx context.Context) (string, error)
	// ProfileName is the profile name a member publishes, or "".
	ProfileName(ctx context.Context, pk string) (string, error)
	// FilePost posts the file at path to the group as an attachment named
	// name, the way `skywire cli skychat send-file -g` does, and returns its id.
	FilePost(ctx context.Context, path, name string) (string, error)
	// FileFetch writes the bytes of an attachment to dst, asking its sender
	// for them when this visor does not hold them. Past limit bytes it fails
	// with ErrMediaTooLarge.
	FileFetch(ctx context.Context, f GroupFile, limit int64, dst io.Writer) error
}

// TelegramConfig configures a Telegram bridge.
type TelegramConfig struct {
	API       *TelegramAPI
	ChatID    int64
	Group     SkychatGroup
	StatePath string
	Log       *logging.Logger

	// TelegramInterval spaces messages to Telegram, which allows about
	// 20 a minute in a group. Lines waiting meanwhile are joined.
	TelegramInterval time.Duration
	// SkychatInterval spaces messages to the skychat group.
	SkychatInterval time.Duration
	// PollTimeout is the getUpdates long poll timeout.
	PollTimeout time.Duration
	// QueueLimit caps the lines waiting in each direction. Past it the
	// oldest lines are dropped and logged.
	QueueLimit int

	// MediaMaxToSkychat and MediaMaxToTelegram cap the attachments relayed
	// each way, in bytes. A larger one is relayed as a text line. Zero means
	// TelegramDownloadMax and TelegramUploadMax, and a negative value relays
	// no attachments that way.
	MediaMaxToSkychat  int64
	MediaMaxToTelegram int64
	// MediaFetchTimeout bounds the wait for a group attachment this visor
	// has to ask its sender for.
	MediaFetchTimeout time.Duration
	// TempDir is where attachments in transit are kept, in a directory of
	// their own that Run removes. Empty means os.TempDir.
	TempDir string
}

// Telegram relays between one Telegram chat and one skychat group.
type Telegram struct {
	conf TelegramConfig
	log  *logging.Logger

	mu       sync.Mutex
	state    State
	seen     map[string]struct{}
	sentEcho []string
	selfPK   string
	profiles map[string]profileEntry
	// postingNames are the names of attachments being posted, whose echo
	// may come back before the id is known.
	postingNames []string
	tempDir      string

	// Drop counters let a delivery loop tell how many of the lines it sent
	// are still at the head of the queue after an overflow.
	telegramDropped int
	skychatDropped  int

	telegramWake chan struct{}
	skychatWake  chan struct{}
}

type profileEntry struct {
	name    string
	expires time.Time
}

// TelegramNew loads the state file and prepares a bridge.
func TelegramNew(conf TelegramConfig) (*Telegram, error) {
	if conf.API == nil || conf.Group == nil || conf.StatePath == "" || conf.ChatID == 0 {
		return nil, errors.New("bridge: API, Group, StatePath and ChatID are required")
	}
	if conf.TelegramInterval <= 0 {
		conf.TelegramInterval = 3 * time.Second
	}
	if conf.SkychatInterval <= 0 {
		conf.SkychatInterval = time.Second
	}
	if conf.PollTimeout <= 0 {
		conf.PollTimeout = 50 * time.Second
	}
	if conf.QueueLimit <= 0 {
		conf.QueueLimit = 1000
	}
	if conf.MediaMaxToSkychat == 0 || conf.MediaMaxToSkychat > TelegramDownloadMax {
		conf.MediaMaxToSkychat = TelegramDownloadMax
	}
	if conf.MediaMaxToTelegram == 0 || conf.MediaMaxToTelegram > TelegramUploadMax {
		conf.MediaMaxToTelegram = TelegramUploadMax
	}
	if conf.MediaFetchTimeout <= 0 {
		conf.MediaFetchTimeout = time.Minute
	}
	if conf.Log == nil {
		conf.Log = logging.MustGetLogger("telegram_bridge")
	}
	st, err := StateLoad(conf.StatePath)
	if err != nil {
		return nil, fmt.Errorf("bridge: load state: %w", err)
	}
	b := &Telegram{
		conf:         conf,
		log:          conf.Log,
		state:        st,
		seen:         make(map[string]struct{}, len(st.SkychatSeen)),
		profiles:     make(map[string]profileEntry),
		telegramWake: make(chan struct{}, 1),
		skychatWake:  make(chan struct{}, 1),
	}
	for _, k := range st.SkychatSeen {
		b.seen[k] = struct{}{}
	}
	return b, nil
}

// Run relays until ctx ends.
func (b *Telegram) Run(ctx context.Context) {
	b.log.Infof("bridging telegram chat %d, resuming at offset %d and group timestamp %d with %d+%d lines queued",
		b.conf.ChatID, b.state.TelegramOffset, b.state.SkychatSinceNs, len(b.state.ToTelegram), len(b.state.ToSkychat))
	dir, err := os.MkdirTemp(b.conf.TempDir, "skychat-telegram-bridge-")
	if err != nil {
		b.log.Errorf("attachment directory: %v, relaying attachments as text", err)
		b.conf.MediaMaxToSkychat, b.conf.MediaMaxToTelegram = -1, -1
	} else {
		b.tempDir = dir
		defer os.RemoveAll(dir) //nolint:errcheck
	}
	var wg sync.WaitGroup
	for _, loop := range []func(context.Context){b.telegramPoll, b.telegramDeliver, b.skychatStream, b.skychatDeliver} {
		wg.Add(1)
		go func(loop func(context.Context)) {
			defer wg.Done()
			loop(ctx)
		}(loop)
	}
	wg.Wait()
}

// State returns a copy of the current state.
func (b *Telegram) State() State {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.state
	s.ToTelegram = queueCopy(s.ToTelegram)
	s.ToSkychat = queueCopy(s.ToSkychat)
	s.SkychatSeen = append([]string(nil), s.SkychatSeen...)
	s.SkychatFilesSent = append([]string(nil), s.SkychatFilesSent...)
	return s
}

func queueCopy(q []QueuedLine) []QueuedLine {
	out := append([]QueuedLine(nil), q...)
	for i := range out {
		if out[i].Media != nil {
			m := *out[i].Media
			out[i].Media = &m
		}
	}
	return out
}

// saveLocked writes the state file. The caller holds mu.
func (b *Telegram) saveLocked() {
	if err := StateSave(b.conf.StatePath, b.state); err != nil {
		b.log.Errorf("save state: %v", err)
	}
}

func (b *Telegram) telegramPoll(ctx context.Context) {
	backoff := backoffMin
	for ctx.Err() == nil {
		b.mu.Lock()
		offset := b.state.TelegramOffset
		b.mu.Unlock()
		updates, err := b.conf.API.UpdatesFetch(ctx, offset, b.conf.PollTimeout)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			wait := backoff
			var te *TelegramError
			if errors.As(err, &te) && te.RetryAfter > 0 {
				wait = te.RetryAfter
			}
			b.log.Warnf("telegram getUpdates: %v (retrying in %s)", err, wait)
			if !sleep(ctx, wait) {
				return
			}
			backoff = backoffNext(backoff)
			continue
		}
		backoff = backoffMin
		if len(updates) == 0 {
			continue
		}
		b.mu.Lock()
		for _, u := range updates {
			if u.UpdateID >= b.state.TelegramOffset {
				b.state.TelegramOffset = u.UpdateID + 1
			}
			if u.Message == nil || u.Message.Chat.ID != b.conf.ChatID {
				continue
			}
			line, ok := b.telegramLine(u.Message)
			if !ok {
				continue
			}
			b.state.ToSkychat = b.enqueueLocked(b.state.ToSkychat, line, "skychat", &b.skychatDropped)
		}
		b.saveLocked()
		b.mu.Unlock()
		wake(b.skychatWake)
	}
}

func (b *Telegram) skychatDeliver(ctx context.Context) {
	backoff := backoffMin
	for {
		b.mu.Lock()
		lines := b.state.ToSkychat
		droppedBefore := b.skychatDropped
		var parts []string
		var head *QueuedMedia
		for _, l := range lines {
			if l.Media != nil {
				if len(parts) == 0 {
					head = l.Media
				}
				break
			}
			parts = append(parts, l.Text)
		}
		var media QueuedMedia
		if head != nil {
			media = *head
		}
		b.mu.Unlock()
		if head != nil {
			// The attachment goes first, and its line then waits as plain text.
			err := b.skychatMediaPost(ctx, media)
			if ctx.Err() != nil {
				return
			}
			if !b.mediaSettle(&b.state.ToSkychat, head, err, "the skychat group", false) {
				if !sleep(ctx, backoff) {
					return
				}
				backoff = backoffNext(backoff)
				continue
			}
			backoff = backoffMin
			continue
		}
		if len(parts) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-b.skychatWake:
				continue
			}
		}
		text, n := coalesce(parts, telegramTextLimit)
		if err := b.conf.Group.Send(ctx, text); err != nil {
			if ctx.Err() != nil {
				return
			}
			b.log.Warnf("skychat group send: %v (retrying in %s)", err, backoff)
			if !sleep(ctx, backoff) {
				return
			}
			backoff = backoffNext(backoff)
			continue
		}
		backoff = backoffMin
		b.mu.Lock()
		b.state.ToSkychat = b.state.ToSkychat[sentHead(n, b.skychatDropped-droppedBefore, len(b.state.ToSkychat)):]
		b.sentEcho = append(b.sentEcho, text)
		if len(b.sentEcho) > sentEchoLimit {
			b.sentEcho = b.sentEcho[len(b.sentEcho)-sentEchoLimit:]
		}
		b.saveLocked()
		b.mu.Unlock()
		b.log.Infof("relayed %d telegram line(s) to the skychat group", n)
		if !sleep(ctx, b.conf.SkychatInterval) {
			return
		}
	}
}

func (b *Telegram) skychatStream(ctx context.Context) {
	backoff := backoffMin
	for ctx.Err() == nil {
		self, err := b.conf.Group.SelfPK(ctx)
		if err == nil {
			b.mu.Lock()
			b.selfPK = self
			since := b.state.SkychatSinceNs
			b.mu.Unlock()
			err = b.conf.Group.Stream(ctx, since, func(m GroupMessage) {
				backoff = backoffMin
				b.skychatAccept(m)
			})
		}
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			err = errors.New("stream closed")
		}
		b.log.Warnf("skychat group stream: %v (reconnecting in %s)", err, backoff)
		if !sleep(ctx, backoff) {
			return
		}
		backoff = backoffNext(backoff)
	}
}

// skychatAccept queues one group message for Telegram unless it was seen
// before or is the bridge's own post.
func (b *Telegram) skychatAccept(m GroupMessage) {
	key := fmt.Sprintf("%d:%s", m.TimestampNs, m.SenderPK)
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.seen[key]; ok {
		return
	}
	b.seen[key] = struct{}{}
	b.state.SkychatSeen = append(b.state.SkychatSeen, key)
	if len(b.state.SkychatSeen) > seenLimit {
		for _, old := range b.state.SkychatSeen[:len(b.state.SkychatSeen)-seenLimit] {
			delete(b.seen, old)
		}
		b.state.SkychatSeen = append([]string(nil), b.state.SkychatSeen[len(b.state.SkychatSeen)-seenLimit:]...)
	}
	// A sender whose clock runs ahead must not make the others look too old.
	now := time.Now().UnixNano()
	b.state.SkychatSinceNs = min(b.state.SkychatSinceNs, now)
	if since := b.state.SkychatSinceNs; since > 0 && m.TimestampNs < since-int64(backfillGrace) {
		// History a member synced again, already relayed or too old to post now.
		b.log.Debugf("skipping skychat message ts=%d from %s, older than the cursor", m.TimestampNs, m.SenderPK)
		b.saveLocked()
		return
	}
	if m.TimestampNs > b.state.SkychatSinceNs {
		b.state.SkychatSinceNs = min(m.TimestampNs, now)
	}
	if b.echoLocked(m) {
		b.saveLocked()
		return
	}
	b.log.Infof("queued skychat message ts=%d from %s for telegram", m.TimestampNs, m.SenderPK)
	line := QueuedLine{SenderPK: m.SenderPK, Text: m.Body}
	if f, ok := GroupFileParse(m.Body); ok {
		line.Text = "📎 " + f.Name
		switch {
		case b.conf.MediaMaxToTelegram < 0:
		case f.Size > b.conf.MediaMaxToTelegram:
			line.Text += mediaNoteTooLarge
		default:
			line.Media = &QueuedMedia{ID: f.ID, Name: f.Name, Size: f.Size}
		}
	}
	b.state.ToTelegram = b.enqueueLocked(b.state.ToTelegram, line, "telegram", &b.telegramDropped)
	b.saveLocked()
	wake(b.telegramWake)
}

// echoLocked reports whether m already came from Telegram: a post the
// bridge made itself, or any line marked with TelegramPrefix, such as a Telegram
// bot mirroring its own posts, which the Bot API never shows to this bridge.
func (b *Telegram) echoLocked(m GroupMessage) bool {
	if strings.HasPrefix(m.Body, TelegramPrefix) {
		return true
	}
	if m.SenderPK != b.selfPK || b.selfPK == "" {
		return false
	}
	if f, ok := GroupFileParse(m.Body); ok {
		return slices.Contains(b.state.SkychatFilesSent, f.ID) || slices.Contains(b.postingNames, f.Name)
	}
	for _, s := range b.sentEcho {
		if s == m.Body {
			return true
		}
	}
	return false
}

func (b *Telegram) telegramDeliver(ctx context.Context) {
	backoff := backoffMin
	for {
		b.mu.Lock()
		lines := append([]QueuedLine(nil), b.state.ToTelegram...)
		droppedBefore := b.telegramDropped
		b.mu.Unlock()
		if len(lines) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-b.telegramWake:
				continue
			}
		}
		if head := lines[0]; head.Media != nil {
			caption := SkychatPrefix + b.displayName(ctx, head.SenderPK) + ": " + head.Text
			err := b.telegramMediaSend(ctx, head.SenderPK, *head.Media, caption)
			if ctx.Err() != nil {
				return
			}
			var te *TelegramError
			if errors.As(err, &te) && te.RetryAfter > 0 {
				b.log.Warnf("telegram upload rate limited, waiting %s", te.RetryAfter)
				if !sleep(ctx, te.RetryAfter) {
					return
				}
				continue
			}
			if !b.mediaSettle(&b.state.ToTelegram, head.Media, err, "telegram", true) {
				if !sleep(ctx, backoff) {
					return
				}
				backoff = backoffNext(backoff)
				continue
			}
			backoff = backoffMin
			if err == nil && !sleep(ctx, b.conf.TelegramInterval) {
				return
			}
			continue
		}
		parts := make([]string, 0, len(lines))
		for _, l := range lines {
			if l.Media != nil {
				break
			}
			parts = append(parts, SkychatPrefix+b.displayName(ctx, l.SenderPK)+": "+l.Text)
			if len(strings.Join(parts, "\n")) >= telegramTextLimit {
				break
			}
		}
		text, n := coalesce(parts, telegramTextLimit)
		err := b.conf.API.MessageSend(ctx, b.conf.ChatID, text)
		if ctx.Err() != nil {
			return
		}
		var te *TelegramError
		switch {
		case err == nil:
			backoff = backoffMin
			b.log.Infof("relayed %d skychat line(s) to telegram", n)
		case errors.As(err, &te) && te.RetryAfter > 0:
			b.log.Warnf("telegram sendMessage rate limited, waiting %s", te.RetryAfter)
			if !sleep(ctx, te.RetryAfter) {
				return
			}
			continue
		case errors.As(err, &te) && te.Code == 400:
			// The API refused this text and will refuse it again.
			b.log.Errorf("telegram sendMessage refused %d line(s), dropping them: %v", n, err)
		default:
			b.log.Warnf("telegram sendMessage: %v (retrying in %s)", err, backoff)
			if !sleep(ctx, backoff) {
				return
			}
			backoff = backoffNext(backoff)
			continue
		}
		b.mu.Lock()
		b.state.ToTelegram = b.state.ToTelegram[sentHead(n, b.telegramDropped-droppedBefore, len(b.state.ToTelegram)):]
		b.saveLocked()
		b.mu.Unlock()
		if !sleep(ctx, b.conf.TelegramInterval) {
			return
		}
	}
}

// enqueueLocked appends a line, dropping the oldest past QueueLimit.
func (b *Telegram) enqueueLocked(queue []QueuedLine, line QueuedLine, to string, dropped *int) []QueuedLine {
	queue = append(queue, line)
	if over := len(queue) - b.conf.QueueLimit; over > 0 {
		b.log.Errorf("queue to %s is over %d lines, dropped the %d oldest", to, b.conf.QueueLimit, over)
		*dropped += over
		queue = append([]QueuedLine(nil), queue[over:]...)
	}
	return queue
}

// displayName is the sender's profile name, or a short key when it has
// none. Lookups are cached so a busy group does not ask on every line.
func (b *Telegram) displayName(ctx context.Context, pk string) string {
	now := time.Now()
	b.mu.Lock()
	e, ok := b.profiles[pk]
	b.mu.Unlock()
	if ok && now.Before(e.expires) {
		return e.name
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	name, err := b.conf.Group.ProfileName(lookupCtx, pk)
	ttl := profileCacheTTL
	if err != nil || strings.TrimSpace(name) == "" {
		name, ttl = PKShort(pk), profileMissTTL
	}
	name = strings.TrimSpace(name)
	b.mu.Lock()
	b.profiles[pk] = profileEntry{name: name, expires: now.Add(ttl)}
	b.mu.Unlock()
	return name
}

// PKShort is a display label for a key, the first 8 and last 4 hex digits
// as the skychat UIs show it. Logs carry the full key.
func PKShort(pk string) string {
	if len(pk) <= 12 {
		return pk
	}
	return pk[:8] + "…" + pk[len(pk)-4:]
}

// TelegramFormat renders a Telegram message as a skychat line. It returns
// false for messages that are not relayed, such as bot commands.
func TelegramFormat(m *TelegramMessage) (string, bool) {
	if strings.HasPrefix(m.Text, "/") {
		return "", false
	}
	body := TelegramTextLinks(m.Text, m.Entities)
	if body == "" {
		kind := telegramMediaKind(m)
		if kind == "" {
			return "", false
		}
		body = strings.TrimSpace("[" + kind + "] " + TelegramTextLinks(m.Caption, m.CaptionEntities))
	}
	return TelegramPrefix + TelegramName(m) + telegramReplyQuote(m.ReplyTo) + ": " + body, true
}

// TelegramName is the sender's first and last name, or @username.
func TelegramName(m *TelegramMessage) string {
	if m.SenderChat != nil && m.SenderChat.Title != "" {
		return m.SenderChat.Title
	}
	if m.From == nil {
		return "unknown"
	}
	name := strings.TrimSpace(m.From.FirstName + " " + m.From.LastName)
	if name == "" && m.From.Username != "" {
		name = "@" + m.From.Username
	}
	if name == "" {
		name = fmt.Sprintf("user %d", m.From.ID)
	}
	return name
}

func telegramMediaKind(m *TelegramMessage) string {
	switch {
	case len(m.Photo) > 0:
		return "photo"
	case len(m.Video) > 0, len(m.VideoNote) > 0:
		return "video"
	case len(m.Animation) > 0:
		return "gif"
	case len(m.Voice) > 0:
		return "voice"
	case len(m.Audio) > 0:
		return "audio"
	case len(m.Document) > 0:
		return "file"
	case m.Sticker != nil:
		return strings.TrimSpace("sticker " + m.Sticker.Emoji)
	case len(m.Location) > 0:
		return "location"
	case len(m.Contact) > 0:
		return "contact"
	case len(m.Poll) > 0:
		return "poll"
	}
	return ""
}

// coalesce joins leading parts with newlines while the result stays within
// limit runes, and returns how many parts it used. A first part longer
// than limit is cut.
func coalesce(parts []string, limit int) (string, int) {
	text := truncateRunes(parts[0], limit)
	n := 1
	for ; n < len(parts); n++ {
		next := text + "\n" + parts[n]
		if utf8.RuneCountInString(next) > limit {
			break
		}
		text = next
	}
	return text, n
}

func truncateRunes(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	r := []rune(s)
	return string(r[:limit-1]) + "…"
}

// sentHead is how many lines to remove from the head of a queue after n were
// delivered and dropped of them fell off the head meanwhile.
func sentHead(n, dropped, length int) int {
	n -= dropped
	if n < 0 {
		n = 0
	}
	if n > length {
		n = length
	}
	return n
}

func backoffNext(d time.Duration) time.Duration {
	d *= 2
	if d > backoffMax {
		d = backoffMax
	}
	return d
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func wake(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// telegramReplyQuote is " (reply to name: start of text)" for a reply, or
// "". A reply to a relayed skychat line names the skychat sender.
func telegramReplyQuote(r *TelegramMessage) string {
	if r == nil || len(r.TopicCreated) > 0 {
		return ""
	}
	quoted := r.Text
	if quoted == "" {
		quoted = r.Caption
	}
	if quoted == "" {
		kind := telegramMediaKind(r)
		if kind == "" {
			return ""
		}
		quoted = "[" + kind + "]"
	}
	name := TelegramName(r)
	if r.From != nil && r.From.Bot && strings.HasPrefix(quoted, SkychatPrefix) {
		if sender, text, ok := strings.Cut(strings.TrimPrefix(quoted, SkychatPrefix), ": "); ok {
			name, quoted = sender, text
		}
	}
	quoted = strings.Join(strings.Fields(quoted), " ")
	return " (reply to " + name + ": " + truncateRunes(quoted, 40) + ")"
}

// mediaSettle records how relaying head, the attachment at the front of
// *queue, went. It returns false when the attempt failed in a way that may
// pass, and the caller retries after a pause. Otherwise the line is removed
// when remove is set and the attachment was relayed, or stays queued as a
// text line, with a note when the attachment was not relayed.
func (b *Telegram) mediaSettle(queue *[]QueuedLine, head *QueuedMedia, err error, to string, remove bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	q := *queue
	if len(q) == 0 || q[0].Media != head {
		return true
	}
	note := ""
	if err != nil {
		head.Attempts++
		note = mediaFallbackNote(err, head.Attempts)
		if note == "" {
			b.log.Warnf("attachment %s to %s: %v (attempt %d of %d)", head.Name, to, err, head.Attempts, mediaAttemptsMax)
			b.saveLocked()
			return false
		}
		b.log.Errorf("attachment %s to %s not relayed, sending its line as text: %v", head.Name, to, err)
	} else {
		b.log.Infof("relayed attachment %s to %s", head.Name, to)
	}
	if err == nil && remove {
		*queue = q[1:]
	} else {
		q[0].Media = nil
		q[0].Text += note
	}
	b.saveLocked()
	return true
}

// telegramLine is the line a Telegram message is queued for the group as,
// with the file it carries when that is relayed as an attachment.
func (b *Telegram) telegramLine(m *TelegramMessage) (QueuedLine, bool) {
	text, ok := TelegramFormat(m)
	if !ok || m.Text != "" || b.conf.MediaMaxToSkychat < 0 {
		return QueuedLine{Text: text}, ok
	}
	media, ok := telegramMediaFile(m, b.conf.MediaMaxToSkychat)
	if !ok {
		return QueuedLine{Text: text}, true
	}
	if media.Size > b.conf.MediaMaxToSkychat {
		return QueuedLine{Text: text + mediaNoteTooLarge}, true
	}
	return QueuedLine{Text: text, Media: media}, true
}
