// Package rewardsbot pkg/deployment/rewards/bot/bot.go c3-app-rewards
//
// The telegram bot that announces each reward payout. `rewards bot` runs it
// alone, `rewards serve` and the embedded reward service run it beside the
// server.
package rewardsbot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/skycoin/skywire/pkg/logging"
)

// FromEnv reads the bot token and chat id from TG_BOT_TOKEN and TG_CHAT_ID.
func FromEnv() (token string, chatID int64, err error) {
	token = os.Getenv("TG_BOT_TOKEN")
	if token == "" {
		return "", 0, errors.New("TG_BOT_TOKEN is not set")
	}
	chatID, err = strconv.ParseInt(os.Getenv("TG_CHAT_ID"), 10, 64)
	if err != nil {
		return "", 0, fmt.Errorf("failed to parse chat ID: %w", err)
	}
	return token, chatID, nil
}

// Run posts the stats of each reward transaction appended to txFile, the
// transactions0.txt beside the hist directory, until ctx ends.
func Run(ctx context.Context, token string, chatID int64, txFile string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	// Errors from the bot API can carry its URL, which holds the token.
	scrub := func(err error) error {
		if err == nil {
			return nil
		}
		return errors.New(strings.ReplaceAll(err.Error(), token, "<token>"))
	}
	b, err := tele.NewBot(tele.Settings{Token: token})
	if err != nil {
		return scrub(err)
	}

	return watch(ctx, txFile, 2*time.Second, func(msg string) error {
		_, err := b.Send(&tele.Chat{ID: chatID}, msg)
		return scrub(err)
	})
}

// maxRetryWait is the longest wait after a failed announcement.
const maxRetryWait = time.Hour

// maxMessageRunes is Telegram's limit for one message.
const maxMessageRunes = 4096

// watch sends one message for each line added to txFile. After an error it waits longer each time.
func watch(ctx context.Context, txFile string, every time.Duration, send func(string) error) error {
	txids, err := transactionIDs(txFile)
	if err != nil {
		return err
	}
	sent, wait := len(txids), every
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		if txids, err = transactionIDs(txFile); err == nil {
			sent = min(sent, len(txids))
			for sent < len(txids) && err == nil {
				if err = announce(filepath.Join(filepath.Dir(txFile), "hist"), txids[sent], send); err == nil {
					sent++
				}
			}
		}
		if err == nil {
			wait = every
			continue
		}
		wait = min(2*wait, maxRetryWait)
		botLog.Printf("Announcing a payout failed, next try in %v: %v", wait, err)
	}
}

// transactionIDs are the lines of txFile that hold something.
func transactionIDs(txFile string) (txids []string, err error) {
	b, err := os.ReadFile(txFile) //nolint:gosec // the file the operator names
	for line := range strings.Lines(string(b)) {
		if line = strings.TrimSpace(line); line != "" {
			txids = append(txids, line)
		}
	}
	return txids, err
}

// announce sends the statistics of the day that txid paid.
func announce(histDir, txid string, send func(string) error) error {
	files, err := filepath.Glob(filepath.Join(histDir, "????-??-??.txt"))
	if err != nil {
		return err
	}
	for _, f := range files {
		if b, err := os.ReadFile(f); err != nil || !strings.Contains(string(b), txid) { //nolint:gosec
			continue
		}
		day := strings.TrimSuffix(filepath.Base(f), ".txt")
		stats, err := os.ReadFile(filepath.Join(histDir, day+"_stats.txt")) //nolint:gosec
		if err != nil {
			return err
		}
		head := fmt.Sprintf("Rewards have been distributed!\n\nhttps://explorer.skycoin.com/app/transaction/%s\n\n", txid)
		link := "\n\nhttps://reward.skywire.dev/skycoin-rewards/hist/" + day
		text := []rune(string(stats))
		return send(head + string(text[:min(len(text), maxMessageRunes-len(head)-len(link))]) + link)
	}
	return fmt.Errorf("no day in %s was paid by transaction %s", histDir, txid)
}

// Start runs the bot until ctx ends, starting it again a minute after
// it stops, since the bot only reports.
func Start(ctx context.Context, token string, chatID int64, txFile string, log *logging.Logger) {
	go func() {
		for {
			log.WithField("watch", txFile).Info("Telegram bot started")
			err := Run(ctx, token, chatID, txFile)
			if ctx.Err() != nil {
				return
			}
			log.WithError(err).Warn("Telegram bot stopped; starting it again in a minute")
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
		}
	}()
}

// botLog is where the bot logs, as the bot command always did.
var botLog = logging.MustGetLogger("reward-bot")
