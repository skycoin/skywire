package dmsg

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestDialFailBackoff checks no backoff before a failure, fast-fail inside the window,
// doubling to the cap and reset on success.
func TestDialFailBackoff(t *testing.T) {
	ce := &Client{}
	dst := mkPK(t)
	errBoom := errors.New("boom")

	// Clean destination: no backoff.
	if err, backing := ce.dialFailCheck(Addr{PK: dst, Port: 1}); backing {
		t.Fatalf("fresh destination must not be backing off (err=%v)", err)
	}

	// First failure opens a window carrying the error.
	ce.dialFailRecord(Addr{PK: dst, Port: 1}, errBoom)
	gotErr, backing := ce.dialFailCheck(Addr{PK: dst, Port: 1})
	require.True(t, backing, "recorded failure must open a backoff window")
	require.ErrorIs(t, gotErr, errBoom)

	// Repeated failures double the NEXT window up to the cap.
	st := ce.dialFail[Addr{PK: dst}]
	require.Equal(t, 2*dialFailBackoffMin, st.backoff, "second window must double")
	for range 10 {
		ce.dialFailRecord(Addr{PK: dst, Port: 1}, errBoom)
	}
	require.Equal(t, dialFailBackoffMax, ce.dialFail[Addr{PK: dst}].backoff, "backoff must cap")

	// An expired window stops fast-failing (the next real attempt goes through).
	ce.dialFail[Addr{PK: dst}].until = time.Now().Add(-time.Millisecond)
	if err, backing := ce.dialFailCheck(Addr{PK: dst, Port: 1}); backing {
		t.Fatalf("expired window must not fast-fail (err=%v)", err)
	}

	// Success wipes the state entirely, including the grown backoff.
	ce.dialFailRecord(Addr{PK: dst, Port: 1}, errBoom)
	ce.dialFailClear(Addr{PK: dst, Port: 1})
	if err, backing := ce.dialFailCheck(Addr{PK: dst, Port: 1}); backing {
		t.Fatalf("cleared destination must not be backing off (err=%v)", err)
	}
	require.NotContains(t, ce.dialFail, Addr{PK: dst})

	// Another destination is unaffected throughout.
	other := mkPK(t)
	ce.dialFailRecord(Addr{PK: dst, Port: 1}, errBoom)
	if err, backing := ce.dialFailCheck(Addr{PK: other, Port: 1}); backing {
		t.Fatalf("backoff must be per-destination (err=%v)", err)
	}
}

func TestDialFailBackoffSkippedByContext(t *testing.T) {
	ce := &Client{}
	dst := mkPK(t)
	ce.dialFailRecord(Addr{PK: dst, Port: 1}, errors.New("boom"))

	if err, backing := ce.dialFailFastCheck(context.Background(), Addr{PK: dst, Port: 1}); !backing || err == nil {
		t.Fatal("a plain context must honor the backoff window")
	}
	if err, backing := ce.dialFailFastCheck(WithoutDialFailBackoff(context.Background()), Addr{PK: dst, Port: 1}); backing {
		t.Fatalf("WithoutDialFailBackoff must skip the window (err=%v)", err)
	}
}
