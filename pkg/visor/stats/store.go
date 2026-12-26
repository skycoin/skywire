// Package stats pkg/visor/stats/store.go c3-vis-core
package stats

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/0magnet/bbolt"
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/util/bbolthealth"
)

var (
	bucketMeta             = []byte("meta")
	bucketTransports       = []byte("transports")
	bucketTiers            = []byte("tiers")
	bucketServices         = []byte("services")
	bucketTransportBitmaps = []byte("transport_bitmaps")

	keySchemaVersion = []byte("schema_version")
	keyCreatedAt     = []byte("created_at")
)

// dateFmt is the UTC date key, matching TPD's redis_uptime.go.
const dateFmt = "2006-01-02"

// Store is the bbolt store for local telemetry, safe for concurrent use.
type Store struct {
	db *bbolt.DB
}

// OpenStore opens the DB or returns ErrSchemaMismatch. It checks integrity first and
// recreates a corrupt one, since bbolt would later panic unrecoverably.
func OpenStore(path string) (*Store, error) {
	if err := bbolthealth.RepairIfCorrupt(path); err != nil {
		// It only fails when it cannot move the file aside, and opening it would panic later.
		return nil, fmt.Errorf("stats: integrity-check %s: %w", path, err)
	}
	db, err := bbolt.Open(path, 0600, &bbolt.Options{
		NoSync:  false,
		Timeout: 5 * time.Second,
		// Keep the freelist out of each commit. Writing and merging it there
		// was most of the garbage on a small board with a fragmented file.
		NoFreelistSync: true,
		FreelistType:   bbolt.FreelistMapType,
	})
	if err != nil {
		return nil, fmt.Errorf("stats: open %s: %w", path, err)
	}

	if err := db.Update(func(tx *bbolt.Tx) error {
		// New buckets need no SchemaVersion bump, since they are created on open.
		for _, b := range [][]byte{bucketMeta, bucketTransports, bucketTiers, bucketServices, bucketTransportBitmaps} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return fmt.Errorf("create bucket %s: %w", b, err)
			}
		}
		meta := tx.Bucket(bucketMeta)
		raw := meta.Get(keySchemaVersion)
		if raw == nil {
			vbuf := make([]byte, 8)
			binary.BigEndian.PutUint64(vbuf, SchemaVersion)
			if err := meta.Put(keySchemaVersion, vbuf); err != nil {
				return err
			}
			tbuf, mErr := time.Now().UTC().MarshalBinary()
			if mErr != nil {
				return mErr
			}
			return meta.Put(keyCreatedAt, tbuf)
		}
		got := binary.BigEndian.Uint64(raw)
		if got != SchemaVersion {
			return fmt.Errorf("%w: on-disk %d, code %d", ErrSchemaMismatch, got, SchemaVersion)
		}
		return nil
	}); err != nil {
		db.Close() //nolint:errcheck,gosec
		return nil, err
	}

	return &Store{db: db}, nil
}

// ErrSchemaMismatch is returned by OpenStore when the stored schema version differs.
var ErrSchemaMismatch = errors.New("stats: schema version mismatch")

// Close releases the bbolt file handle.
// DB is the store's database, for other local telemetry kept beside it.
func (s *Store) DB() *bbolt.DB { return s.db }

func (s *Store) Close() error {
	return s.db.Close()
}

// PutTransportRecord overwrites a record without merging. Callers read, modify and write
// under their own mutex.
func (s *Store) PutTransportRecord(rec *TransportRecord) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(bucketTransports).Put(rec.ID[:], data)
	})
}

// SampleTx batches a tick's reads and writes into one transaction and fdatasync. It is valid
// only inside the UpdateSample callback.
type SampleTx struct {
	tx *bbolt.Tx
}

// UpdateSample runs fn in one write transaction, so a tick fsyncs once.
func (s *Store) UpdateSample(fn func(*SampleTx) error) error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		return fn(&SampleTx{tx: tx})
	})
}

// PutTransportRecord overwrites the persisted record. Mirrors
// Store.PutTransportRecord but uses the open tx.
func (s *SampleTx) PutTransportRecord(rec *TransportRecord) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.tx.Bucket(bucketTransports).Put(rec.ID[:], data)
}

// GetTransportRecord reads a record in the tx, returning nil, nil if absent.
func (s *SampleTx) GetTransportRecord(id uuid.UUID) (*TransportRecord, error) {
	raw := s.tx.Bucket(bucketTransports).Get(id[:])
	if raw == nil {
		return nil, nil
	}
	rec := &TransportRecord{}
	if err := json.Unmarshal(raw, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

// MarkTierSlot is the tx-scoped MarkTierSlot.
func (s *SampleTx) MarkTierSlot(tier string, date time.Time, slot int) error {
	return s.markSlot(bucketTiers, tier, date, slot)
}

// MarkServiceSlot is the tx-scoped MarkServiceSlot.
func (s *SampleTx) MarkServiceSlot(svc string, date time.Time, slot int) error {
	return s.markSlot(bucketServices, svc, date, slot)
}

// MarkTransportSlot is the tx-scoped MarkTransportSlot.
func (s *SampleTx) MarkTransportSlot(tpID string, date time.Time, slot int) error {
	return s.markSlot(bucketTransportBitmaps, tpID, date, slot)
}

func (s *SampleTx) markSlot(top []byte, name string, date time.Time, slot int) error {
	if slot < 0 || slot >= SlotsPerDay {
		return fmt.Errorf("stats: slot %d out of range", slot)
	}
	dateKey := []byte(date.UTC().Format(dateFmt))
	sub, err := s.tx.Bucket(top).CreateBucketIfNotExists([]byte(name))
	if err != nil {
		return err
	}
	bm := sub.Get(dateKey)
	buf := make([]byte, BitmapSize)
	if bm != nil {
		copy(buf, bm)
	}
	SetSlot(buf, slot)
	return sub.Put(dateKey, buf)
}

// TierBitmap returns a copy of the tier bitmap under the open tx.
func (s *SampleTx) TierBitmap(tier string, date time.Time) []byte {
	return s.getBitmap(bucketTiers, tier, date)
}

// ServiceBitmap is the tx-scoped ServiceBitmap.
func (s *SampleTx) ServiceBitmap(svc string, date time.Time) []byte {
	return s.getBitmap(bucketServices, svc, date)
}

// TransportBitmap is the tx-scoped TransportBitmap.
func (s *SampleTx) TransportBitmap(tpID string, date time.Time) []byte {
	return s.getBitmap(bucketTransportBitmaps, tpID, date)
}

func (s *SampleTx) getBitmap(top []byte, name string, date time.Time) []byte {
	dateKey := []byte(date.UTC().Format(dateFmt))
	out := make([]byte, BitmapSize)
	sub := s.tx.Bucket(top).Bucket([]byte(name))
	if sub == nil {
		return out
	}
	bm := sub.Get(dateKey)
	if bm != nil {
		copy(out, bm)
	}
	return out
}

// GetTransportRecord returns the persisted record for a transport, or
// nil if no record has been written yet.
func (s *Store) GetTransportRecord(id uuid.UUID) (*TransportRecord, error) {
	var rec *TransportRecord
	err := s.db.View(func(tx *bbolt.Tx) error {
		raw := tx.Bucket(bucketTransports).Get(id[:])
		if raw == nil {
			return nil
		}
		rec = &TransportRecord{}
		return json.Unmarshal(raw, rec)
	})
	return rec, err
}

// AllTransportRecords returns every record, for stats history and CXO hydration.
func (s *Store) AllTransportRecords() ([]*TransportRecord, error) {
	var out []*TransportRecord
	err := s.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket(bucketTransports).ForEach(func(_, v []byte) error {
			r := &TransportRecord{}
			if err := json.Unmarshal(v, r); err != nil {
				return err
			}
			out = append(out, r)
			return nil
		})
	})
	return out, err
}

// DeleteTransportRecord removes a transport entry. Called by the
// retention sweep for closed transports with no recent activity.
func (s *Store) DeleteTransportRecord(id uuid.UUID) error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(bucketTransports).Delete(id[:])
	})
}

// MarkTierSlot sets the slot bit for tier and date, creating the bitmap, in one transaction.
func (s *Store) MarkTierSlot(tier string, date time.Time, slot int) error {
	return s.markSlot(bucketTiers, tier, date, slot)
}

// MarkServiceSlot is the per-service analog of MarkTierSlot.
func (s *Store) MarkServiceSlot(service string, date time.Time, slot int) error {
	return s.markSlot(bucketServices, service, date, slot)
}

// MarkTransportSlot is MarkTierSlot per transport, bit-identical to TPD's
// tp-uptime:<id>:<date>:timeline bitmap.
func (s *Store) MarkTransportSlot(tpID string, date time.Time, slot int) error {
	return s.markSlot(bucketTransportBitmaps, tpID, date, slot)
}

func (s *Store) markSlot(top []byte, name string, date time.Time, slot int) error {
	if slot < 0 || slot >= SlotsPerDay {
		return fmt.Errorf("stats: slot %d out of range", slot)
	}
	dateKey := []byte(date.UTC().Format(dateFmt))
	return s.db.Update(func(tx *bbolt.Tx) error {
		sub, err := tx.Bucket(top).CreateBucketIfNotExists([]byte(name))
		if err != nil {
			return err
		}
		bm := sub.Get(dateKey)
		buf := make([]byte, BitmapSize)
		if bm != nil {
			copy(buf, bm)
		}
		SetSlot(buf, slot)
		return sub.Put(dateKey, buf)
	})
}

// TierBitmap returns a copy of the tier's bitmap for a UTC date, zeroed if none.
func (s *Store) TierBitmap(tier string, date time.Time) ([]byte, error) {
	return s.getBitmap(bucketTiers, tier, date)
}

// ServiceBitmap is the per-service analog of TierBitmap.
func (s *Store) ServiceBitmap(service string, date time.Time) ([]byte, error) {
	return s.getBitmap(bucketServices, service, date)
}

// TransportBitmap is the per-transport analog of TierBitmap.
func (s *Store) TransportBitmap(tpID string, date time.Time) ([]byte, error) {
	return s.getBitmap(bucketTransportBitmaps, tpID, date)
}

func (s *Store) getBitmap(top []byte, name string, date time.Time) ([]byte, error) {
	dateKey := []byte(date.UTC().Format(dateFmt))
	out := make([]byte, BitmapSize)
	err := s.db.View(func(tx *bbolt.Tx) error {
		sub := tx.Bucket(top).Bucket([]byte(name))
		if sub == nil {
			return nil
		}
		bm := sub.Get(dateKey)
		if bm != nil {
			copy(out, bm)
		}
		return nil
	})
	return out, err
}

// TierDates lists the UTC dates that have a stored bitmap for tier,
// sorted ascending. Used by query endpoints that need a date range.
func (s *Store) TierDates(tier string) ([]string, error) {
	return s.listDates(bucketTiers, tier)
}

// ServiceDates is the per-service analog of TierDates.
func (s *Store) ServiceDates(service string) ([]string, error) {
	return s.listDates(bucketServices, service)
}

// TransportBitmapDates is the per-transport analog of TierDates.
func (s *Store) TransportBitmapDates(tpID string) ([]string, error) {
	return s.listDates(bucketTransportBitmaps, tpID)
}

func (s *Store) listDates(top []byte, name string) ([]string, error) {
	var dates []string
	err := s.db.View(func(tx *bbolt.Tx) error {
		sub := tx.Bucket(top).Bucket([]byte(name))
		if sub == nil {
			return nil
		}
		return sub.ForEach(func(k, _ []byte) error {
			dates = append(dates, string(k))
			return nil
		})
	})
	slices.Sort(dates)
	return dates, err
}

// TierNames lists every tier that has any persisted data. Used by
// listing endpoints (`GET /stats/uptime` with no filter returns all).
func (s *Store) TierNames() ([]string, error) {
	return s.listNames(bucketTiers)
}

// ServiceNames is the per-service analog of TierNames.
func (s *Store) ServiceNames() ([]string, error) {
	return s.listNames(bucketServices)
}

// TransportBitmapIDs lists the transport IDs with a stored bitmap.
func (s *Store) TransportBitmapIDs() ([]string, error) {
	return s.listNames(bucketTransportBitmaps)
}

func (s *Store) listNames(top []byte) ([]string, error) {
	var names []string
	err := s.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket(top).ForEach(func(k, _ []byte) error {
			names = append(names, string(k))
			return nil
		})
	})
	slices.Sort(names)
	return names, err
}

// PruneBitmaps deletes tier and service bitmaps older than cutoff and returns the count.
func (s *Store) PruneBitmaps(cutoff time.Time) (int, error) {
	cutoffKey := cutoff.UTC().Format(dateFmt)
	removed := 0
	err := s.db.Update(func(tx *bbolt.Tx) error {
		for _, top := range [][]byte{bucketTiers, bucketServices, bucketTransportBitmaps} {
			b := tx.Bucket(top)
			if err := b.ForEach(func(name, _ []byte) error {
				sub := b.Bucket(name)
				if sub == nil {
					return nil
				}
				var toDel [][]byte
				if err := sub.ForEach(func(k, _ []byte) error {
					if string(k) < cutoffKey {
						toDel = append(toDel, append([]byte(nil), k...))
					}
					return nil
				}); err != nil {
					return err
				}
				for _, k := range toDel {
					if err := sub.Delete(k); err != nil {
						return err
					}
					removed++
				}
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return removed, err
}
