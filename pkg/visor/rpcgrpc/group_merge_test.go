// Pins mergeGroupBacklog, which merges history and inbox in time order, dedups on (GroupID,
// TimestampNs, SenderPK) and returns the other slice if one is empty.
package rpcgrpc

import (
	"reflect"
	"testing"
)

func msg(groupID, sender string, ts int64, body string) GroupMessageData {
	return GroupMessageData{GroupID: groupID, SenderPK: sender, TimestampNs: ts, Body: body}
}

func TestMergeGroupBacklog_BothEmpty(t *testing.T) {
	got := mergeGroupBacklog(nil, nil)
	if got != nil {
		t.Errorf("both-empty: want nil, got %v", got)
	}
}

func TestMergeGroupBacklog_HistoryOnlyReturnsHistory(t *testing.T) {
	// With an empty inbox, history is returned as is.
	hist := []GroupMessageData{
		msg("g1", "p1", 100, "a"),
		msg("g1", "p1", 200, "b"),
	}
	got := mergeGroupBacklog(hist, nil)
	if !reflect.DeepEqual(got, hist) {
		t.Errorf("history-only: got %v want %v", got, hist)
	}
}

func TestMergeGroupBacklog_InboxOnlyReturnsInbox(t *testing.T) {
	// Symmetric to history-only. This is the pre-PR shape — every
	// group with persistence off goes through this branch.
	in := []GroupMessageData{
		msg("g1", "p1", 100, "a"),
		msg("g1", "p1", 200, "b"),
	}
	got := mergeGroupBacklog(nil, in)
	if !reflect.DeepEqual(got, in) {
		t.Errorf("inbox-only: got %v want %v", got, in)
	}
}

func TestMergeGroupBacklog_OverlapDedupsByKey(t *testing.T) {
	// A message seen by both inbox and history must appear once.
	hist := []GroupMessageData{
		msg("g1", "p1", 100, "a"),
		msg("g1", "p1", 200, "b"),
		msg("g1", "p1", 300, "c"),
	}
	in := []GroupMessageData{
		msg("g1", "p1", 200, "b"), // dup
		msg("g1", "p1", 300, "c"), // dup
		msg("g1", "p1", 400, "d"), // new
	}
	got := mergeGroupBacklog(hist, in)
	want := []GroupMessageData{
		msg("g1", "p1", 100, "a"),
		msg("g1", "p1", 200, "b"),
		msg("g1", "p1", 300, "c"),
		msg("g1", "p1", 400, "d"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("overlap-dedup: got %v want %v", got, want)
	}
}

func TestMergeGroupBacklog_OutputIsChronological(t *testing.T) {
	// The caller's lastSentNs gate needs a single ascending stream.
	hist := []GroupMessageData{
		msg("g1", "p1", 100, "h1"),
		msg("g1", "p1", 300, "h3"),
		msg("g1", "p1", 500, "h5"),
	}
	in := []GroupMessageData{
		msg("g1", "p1", 200, "i2"),
		msg("g1", "p1", 400, "i4"),
		msg("g1", "p1", 600, "i6"),
	}
	got := mergeGroupBacklog(hist, in)
	last := int64(-1)
	for i, m := range got {
		if m.TimestampNs <= last {
			t.Errorf("merge[%d] TS=%d not strictly greater than prev %d", i, m.TimestampNs, last)
		}
		last = m.TimestampNs
	}
	if n := len(got); n != 6 {
		t.Errorf("expected 6 merged messages (no dups), got %d: %v", n, got)
	}
}

func TestMergeGroupBacklog_DifferentSendersAtSameTSBothEmit(t *testing.T) {
	// Two senders with the same nanosecond must both emit, so the key includes SenderPK.
	hist := []GroupMessageData{
		msg("g1", "p1", 100, "from-p1"),
	}
	in := []GroupMessageData{
		msg("g1", "p2", 100, "from-p2"),
	}
	got := mergeGroupBacklog(hist, in)
	if len(got) != 2 {
		t.Errorf("same-TS-different-senders: want 2 emits, got %d: %v", len(got), got)
	}
}

func TestMergeGroupBacklog_DifferentGroupsAtSameTSBothEmit(t *testing.T) {
	// The same TS in two groups must not collapse, since the group filter runs after the merge.
	hist := []GroupMessageData{
		msg("g1", "p1", 100, "g1-body"),
	}
	in := []GroupMessageData{
		msg("g2", "p1", 100, "g2-body"),
	}
	got := mergeGroupBacklog(hist, in)
	if len(got) != 2 {
		t.Errorf("cross-group same-TS: want 2 emits, got %d: %v", len(got), got)
	}
}
