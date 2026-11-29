//go:build !js

package history

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	bolt "github.com/0magnet/bbolt"
)

const duplicateTestGroup = "15b5d6db-9ce0-409b-a2a4-78b99f046ca4"

func duplicateTestMessages() (GroupMessage, GroupMessage) {
	ts := time.Date(2026, 11, 28, 16, 10, 7, 97741773, time.UTC)
	sent := GroupMessage{GroupID: duplicateTestGroup, SenderPK: "03ab" + strings.Repeat("0", 62), Text: "channel test 2", Timestamp: ts}
	later := GroupMessage{GroupID: duplicateTestGroup, SenderPK: "03cd" + strings.Repeat("0", 62), Text: "reply", Timestamp: ts.Add(time.Second)}
	return sent, later
}

func duplicateTestCheck(t *testing.T, s *BoltStore, sent GroupMessage) {
	t.Helper()
	all, err := s.ListByGroup(duplicateTestGroup, 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("ListByGroup(0) = %d rows, %v, want 2", len(all), err)
	}
	tail, err := s.ListByGroup(duplicateTestGroup, 10)
	if err != nil || len(tail) != 2 {
		t.Fatalf("ListByGroup(10) = %d rows, %v, want 2", len(tail), err)
	}
	page, err := s.ListGroupBefore(duplicateTestGroup, time.Time{}, 10)
	if err != nil || len(page) != 2 {
		t.Fatalf("ListGroupBefore = %d rows, %v, want 2", len(page), err)
	}
	since, err := s.ListGroupSince(duplicateTestGroup, time.Time{})
	if err != nil || len(since) != 2 {
		t.Fatalf("ListGroupSince(zero) = %d rows, %v, want 2", len(since), err)
	}
	after, err := s.ListGroupSince(duplicateTestGroup, sent.Timestamp)
	if err != nil || len(after) != 1 || after[0].Text != "reply" {
		t.Fatalf("ListGroupSince(sent) = %v, %v, want only the reply", after, err)
	}
}

// The same message reaching the store through two backfill peers, and
// again when a feed replays, is stored once.
func TestAppendGroup_SameMessageFromTwoPeersStoredOnce(t *testing.T) {
	s := newTestStore(t, DefaultLimits())
	sent, later := duplicateTestMessages()
	for range 4 {
		if err := s.AppendGroup(sent); err != nil {
			t.Fatalf("AppendGroup: %v", err)
		}
	}
	if err := s.AppendGroup(later); err != nil {
		t.Fatalf("AppendGroup: %v", err)
	}
	var rows int
	if err := s.db.View(func(tx *bolt.Tx) error {
		rows = tx.Bucket([]byte(groupsBucket)).Bucket([]byte(duplicateTestGroup)).Stats().KeyN
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Fatalf("stored rows = %d, want 2", rows)
	}
	duplicateTestCheck(t, s, sent)
}

// Rows written as duplicates by older builds collapse on read.
func TestListGroup_StoredDuplicatesCollapse(t *testing.T) {
	s := newTestStore(t, DefaultLimits())
	sent, later := duplicateTestMessages()
	if err := s.db.Update(func(tx *bolt.Tx) error {
		bkt, err := tx.Bucket([]byte(groupsBucket)).CreateBucketIfNotExists([]byte(duplicateTestGroup))
		if err != nil {
			return err
		}
		for _, m := range []GroupMessage{sent, sent, sent, sent, later} {
			raw, err := json.Marshal(m)
			if err != nil {
				return err
			}
			if err := putAtTimestamp(bkt, m.Timestamp, raw); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	duplicateTestCheck(t, s, sent)
}
