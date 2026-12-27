//go:build !js

// Tests BoltStore.ListGroupSince, which StreamGroupMessages uses to backfill gaps longer
// than the in-memory inbox ring.
package history

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestBoltStore_ListGroupSince_Empty(t *testing.T) {
	// Unknown group → nil, nil (matches ListByGroup's unknown-group
	// shape).
	s := newTestStore(t, DefaultLimits())
	msgs, err := s.ListGroupSince("unknown-group", time.Time{})
	if err != nil {
		t.Fatalf("ListGroupSince unknown: %v", err)
	}
	if msgs != nil {
		t.Errorf("ListGroupSince unknown: want nil, got %v", msgs)
	}
}

func TestBoltStore_ListGroupSince_EmptyGroupID(t *testing.T) {
	// Empty groupID arg → nil (defensive, matches ListByGroup).
	s := newTestStore(t, DefaultLimits())
	msgs, err := s.ListGroupSince("", time.Time{})
	if err != nil {
		t.Fatalf("ListGroupSince empty-id: %v", err)
	}
	if msgs != nil {
		t.Errorf("ListGroupSince empty-id: want nil, got %v", msgs)
	}
}

func TestBoltStore_ListGroupSince_ZeroTimeReturnsAll(t *testing.T) {
	// A zero since returns every message in the group, in order.
	s := newTestStore(t, DefaultLimits())
	groupID := "11111111-2222-3333-4444-555555555555"
	sender := "03ab" + strings.Repeat("0", 62)
	base := time.Now().UTC().Truncate(time.Millisecond)
	for i := range 5 {
		if err := s.AppendGroup(GroupMessage{
			GroupID:   groupID,
			SenderPK:  sender,
			Text:      fmt.Sprintf("msg-%d", i),
			Timestamp: base.Add(time.Duration(i) * time.Millisecond),
		}); err != nil {
			t.Fatalf("AppendGroup %d: %v", i, err)
		}
	}
	msgs, err := s.ListGroupSince(groupID, time.Time{})
	if err != nil {
		t.Fatalf("ListGroupSince zero: %v", err)
	}
	if len(msgs) != 5 {
		t.Fatalf("want 5 messages, got %d", len(msgs))
	}
	for i, m := range msgs {
		want := fmt.Sprintf("msg-%d", i)
		if m.Text != want {
			t.Errorf("msg %d: text = %q, want %q", i, m.Text, want)
		}
	}
}

func TestBoltStore_ListGroupSince_ReturnsOnlyAfterCursor(t *testing.T) {
	// Only messages strictly after since are returned.
	s := newTestStore(t, DefaultLimits())
	groupID := "abcdef00-1111-2222-3333-444444444444"
	sender := "03cd" + strings.Repeat("e", 62)
	base := time.Now().UTC().Truncate(time.Millisecond)

	// Plant 10 messages 100ms apart.
	for i := range 10 {
		if err := s.AppendGroup(GroupMessage{
			GroupID:   groupID,
			SenderPK:  sender,
			Text:      fmt.Sprintf("msg-%02d", i),
			Timestamp: base.Add(time.Duration(i) * 100 * time.Millisecond),
		}); err != nil {
			t.Fatalf("AppendGroup %d: %v", i, err)
		}
	}

	// Cursor at message 4's timestamp — expect msgs 5..9 back.
	cursor := base.Add(4 * 100 * time.Millisecond)
	msgs, err := s.ListGroupSince(groupID, cursor)
	if err != nil {
		t.Fatalf("ListGroupSince: %v", err)
	}
	if len(msgs) != 5 {
		t.Fatalf("want 5 messages since msg-04's TS, got %d (texts: %v)", len(msgs), texts(msgs))
	}
	for i, m := range msgs {
		want := fmt.Sprintf("msg-%02d", i+5)
		if m.Text != want {
			t.Errorf("msg %d post-cursor: text = %q, want %q", i, m.Text, want)
		}
	}
}

func TestBoltStore_ListGroupSince_CursorAtNewest(t *testing.T) {
	// A cursor at or past the newest message gives an empty result.
	s := newTestStore(t, DefaultLimits())
	groupID := "deadbeef-cafe-babe-feed-decadeaffaced"
	sender := "0312" + strings.Repeat("3", 62)
	base := time.Now().UTC().Truncate(time.Millisecond)
	for i := range 3 {
		if err := s.AppendGroup(GroupMessage{
			GroupID:   groupID,
			SenderPK:  sender,
			Text:      fmt.Sprintf("msg-%d", i),
			Timestamp: base.Add(time.Duration(i) * time.Millisecond),
		}); err != nil {
			t.Fatalf("AppendGroup %d: %v", i, err)
		}
	}
	// Cursor past the newest message.
	cursor := base.Add(10 * time.Second)
	msgs, err := s.ListGroupSince(groupID, cursor)
	if err != nil {
		t.Fatalf("ListGroupSince: %v", err)
	}
	if len(msgs) != 0 {
		t.Errorf("cursor past newest: want 0 messages, got %d (texts: %v)", len(msgs), texts(msgs))
	}
}

func TestBoltStore_ListGroupSince_GroupIsolation(t *testing.T) {
	// A cursor on group A must not return group B's messages.
	s := newTestStore(t, DefaultLimits())
	groupA := "00000000-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	groupB := "00000000-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	sender := "0345" + strings.Repeat("6", 62)
	base := time.Now().UTC().Truncate(time.Millisecond)

	for i := range 3 {
		ts := base.Add(time.Duration(i) * time.Millisecond)
		for _, gid := range []string{groupA, groupB} {
			if err := s.AppendGroup(GroupMessage{
				GroupID:   gid,
				SenderPK:  sender,
				Text:      fmt.Sprintf("%s/msg-%d", gid[:8], i),
				Timestamp: ts,
			}); err != nil {
				t.Fatalf("AppendGroup %s/%d: %v", gid, i, err)
			}
		}
	}

	msgs, err := s.ListGroupSince(groupA, time.Time{})
	if err != nil {
		t.Fatalf("ListGroupSince groupA: %v", err)
	}
	for _, m := range msgs {
		if m.GroupID != groupA {
			t.Errorf("groupA query returned message with GroupID=%q (cross-group leak)", m.GroupID)
		}
	}
	if len(msgs) != 3 {
		t.Errorf("groupA: want 3 messages, got %d", len(msgs))
	}
}

func texts(msgs []GroupMessage) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Text)
	}
	return out
}
