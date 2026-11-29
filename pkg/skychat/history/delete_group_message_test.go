//go:build !js

package history

import (
	"testing"
	"time"
)

func TestDeleteGroupMessage_ErasesOnlyTheMatch(t *testing.T) {
	withStore(t, func(t *testing.T, s Store) {
		ts := time.Now().UTC()
		rows := []GroupMessage{
			{GroupID: "g", SenderPK: "a", Text: "spam", Timestamp: ts},
			{GroupID: "g", SenderPK: "a", Text: "same ts, other text", Timestamp: ts},
			{GroupID: "g", SenderPK: "b", Text: "spam", Timestamp: ts},
			{GroupID: "g", SenderPK: "a", Text: "spam", Timestamp: ts.Add(time.Second)},
		}
		for _, m := range rows {
			if err := s.AppendGroup(m); err != nil {
				t.Fatalf("AppendGroup: %v", err)
			}
		}
		n, err := s.DeleteGroupMessage("g", "a", ts, func(text string) bool { return text == "spam" })
		if err != nil || n != 1 {
			t.Fatalf("DeleteGroupMessage = %d, %v; want 1, nil", n, err)
		}
		left, err := s.ListByGroup("g", 0)
		if err != nil {
			t.Fatalf("ListByGroup: %v", err)
		}
		if len(left) != 3 {
			t.Fatalf("left %d rows, want 3: %+v", len(left), left)
		}
		for _, m := range left {
			if m.SenderPK == "a" && m.Text == "spam" && m.Timestamp.Equal(ts) {
				t.Fatalf("removed row still stored: %+v", m)
			}
		}
		if n, err := s.DeleteGroupMessage("unknown", "a", ts, func(string) bool { return true }); err != nil || n != 0 {
			t.Fatalf("DeleteGroupMessage(unknown) = %d, %v; want 0, nil", n, err)
		}
	})
}
