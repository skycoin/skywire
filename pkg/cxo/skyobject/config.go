// Package skyobject pkg/cxo/skyobject/config.go c2-net-cxo
package skyobject

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/skycoin/skywire/pkg/cxo/data"
	"github.com/skycoin/skywire/pkg/cxo/node/log"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

// config related constants and defaults
const (
	Prefix         string = "[skyobject] " // default log prefix
	RollAvgSamples int    = 5              // rolling average samples

	Degree registry.Degree = 16 // default dgree of registry.Refs

	CacheMaxAmount  int     = 4096        // 4K
	CacheMaxVolume  int     = 8192 * 1024 // 8M
	CacheRegistries int     = 5           // 5
	CacheCleaning   float64 = 0.8         // down to 80%

	// CacheMaxItemSize is 1M (CacheMaxVolume*(1.0-CacheCleaning) / 2)
	CacheMaxItemSize int = 1024 * 1024

	// default CachePolicy is LRU

	MaxObjectSize int = 16 * 1024 * 1024 // default is 16M

	// filling

	MaxFillingParallel int = 10 // ten parallel subtrees

	// DB related constants
	CXDS  string = "cxds.db" // default CXDS file name
	IdxDB string = "idx.db"  // default IdxDB file name

	PackSavePin       log.Pin = 1 << iota // show time of (*Pack).Save in logs
	CleanUpVerbosePin                     // show collecting and removing times
	FillVerbosePin                        // show filling debug logs
	FillPin                               // show filling time

	VerbosePin // too many logs to show
)

// internal constants
const (
	// default tree is
	//   server: ~/.skycoin/cxo/{cxds.db, idx.db}
	skycoinDataDir = ".skycoin"
	cxoSubDir      = "cxo"
)

// UserHome returns the current user home path
func UserHome() string {
	// os/user needs cgo, which is off when cross compiling, so use per-OS fallbacks.
	if runtime.GOOS == "windows" {
		home := os.Getenv("HOMEDRIVE") + os.Getenv("HOMEPATH")
		if home == "" {
			home = os.Getenv("USERPROFILE")
		}
		return home
	}

	return os.Getenv("HOME")
}

// DataDir returns path to default data directory
func DataDir() string {
	homeDir := UserHome()

	if homeDir == "" {
		// Fall back to /tmp when HOME is not set (e.g. systemd services)
		homeDir = os.TempDir()
	}

	return filepath.Join(homeDir, skycoinDataDir, cxoSubDir)
}

// mkdir -p dir
func mkdirp(dir string) error {
	return os.MkdirAll(dir, 0700)
}

// A Config represents configurations
// and options of Container
type Config struct {
	// Degree is the degree of new registry.Refs Merkle trees. Existing trees do not change.
	Degree registry.Degree

	// RollAvgSamples is the number of samples in the rolling average statistics.
	RollAvgSamples int

	// TrackRollingAverages runs per-second goroutines for moving averages, default true.
	// Only RPC reads them, so node.NewNode clears it when conf.RPC is empty.
	TrackRollingAverages bool

	// Cache configs. Set the CacheMaxAmount or the
	// CacheMaxVolume to zero to switch the cache off

	// CacheMaxAmount is maximum number of items the cache can
	// fit. See also, CacheCleaning field
	CacheMaxAmount int
	// CacheMaxVolume is maximum total length of all elements of
	// the caceh. See also CacheCleaning field
	CacheMaxVolume int
	// CachePolicy is policy of the Cache. By default it's LRU,
	// but it's possible to choose LFU if you want
	CachePolicy CachePolicy
	// CacheRegistries is how many unpacked Registries to keep, as decoding is slow. Zero
	// disables it, and CacheCleaning does not apply to them.
	CacheRegistries int
	// CacheCleaning (0.5 to 0.9) is the fraction the cache is cleaned down to after reaching
	// CacheMaxAmount or CacheMaxVolume, by CachePolicy.
	CacheCleaning float64
	// CacheMaxItemSize is the largest item the cache keeps, larger ones go to the DB. It
	// cannot exceed CacheMaxVolume*(1.0 - CacheCleaning).
	CacheMaxItemSize int

	// limits

	// MaxObjectSize limits encoded object size against DoS, at least 1024. Before lowering
	// it, clear larger objects from the DB (see CheckSizes), or CXO fails.
	MaxObjectSize int

	// MaxFillingParallel limits the subtrees a Filler walks at once. It should be close to
	// the number of conns used to fill a Root.
	MaxFillingParallel int

	// DB configs

	// CheckSizes makes the Container fail on the first DB object above MaxObjectSize, useful
	// after lowering the limit.
	CheckSizes bool
	// InMemoryDB creates and uses an in-memory database when DB is nil, for tests.
	InMemoryDB bool
	// DBPath is the database path, extended with ".cxds" and ".idx". It does not create
	// directories, so use DataDir for that.
	DBPath string
	// DataDir is created if not empty. With DB nil, InMemoryDB false and DBPath empty, it
	// holds "db.cxds" and "db.idxdb".
	DataDir string

	// DB is *data.DB you can provide. If the field is not nil
	// nil, then DPPath and InMemoryDB fields ignored.
	DB *data.DB

	// NoSyncCXDS skips fdatasync for CXDS and IdxDB (see cxds.DriveOptions). Safe when the
	// publisher republishes. No effect with InMemoryDB or a set DB.
	NoSyncCXDS bool
}

// NewConfig returns pointer to Config with default values
func NewConfig() (conf *Config) {
	conf = new(Config)

	conf.Degree = Degree
	conf.RollAvgSamples = RollAvgSamples
	conf.TrackRollingAverages = true

	// cache configs

	conf.CacheMaxAmount = CacheMaxAmount
	conf.CacheMaxVolume = CacheMaxVolume
	conf.CachePolicy = LRU
	conf.CacheCleaning = CacheCleaning
	conf.CacheMaxItemSize = CacheMaxItemSize

	conf.MaxObjectSize = MaxObjectSize

	// Set this explicitly. A zero once fell back to 1024 per Filler and parked thousands of
	// goroutines.
	conf.MaxFillingParallel = MaxFillingParallel

	// data dir
	conf.DataDir = DataDir()

	return conf
}

// FromFlags associates config fields
// with command line flags.
func (c *Config) FromFlags() {
	flag.BoolVar(&c.InMemoryDB,
		"mem-db",
		c.InMemoryDB,
		"use in-memory database")
	flag.StringVar(&c.DataDir,
		"data-dir",
		c.DataDir,
		"directory with data")
	flag.StringVar(&c.DBPath,
		"db-path",
		c.DBPath,
		"path to database")
}

// Validate the Config
func (c *Config) Validate() error {

	if err := c.Degree.Validate(); err != nil {
		return err
	}
	if c.RollAvgSamples < 1 {
		return fmt.Errorf("skyobject.Config.RollAvgSampels too small: %d",
			c.RollAvgSamples)
	}

	if c.CacheMaxAmount < 0 {
		return fmt.Errorf("skyobject.Config.CacheMaxAmount is negaive: %d",
			c.CacheMaxAmount)
	}

	if c.CacheMaxVolume < 0 {
		return fmt.Errorf("skyobject.Config.CacheMaxVolume is negaive: %d",
			c.CacheMaxVolume)
	}

	if c.CachePolicy != LRU && c.CachePolicy != LFU {
		return fmt.Errorf(
			"skyobject.Config.CachePolicy is unknown: %d (choose LRU or LFU)",
			c.CachePolicy)
	}

	if c.CacheCleaning < 0.5 {
		return fmt.Errorf(
			"skyobject.Config.CacheCleaning is too small: %f (< 0.5)",
			c.CacheCleaning)
	}

	if c.CacheCleaning > 0.9 {
		return fmt.Errorf(
			"skyobject.Config.CacheCleaning is too big: %f (> 0.9)",
			c.CacheCleaning)
	}

	var cacheMaxItemSize = int(float64(c.CacheMaxVolume) *
		(1.0 - c.CacheCleaning))

	if c.CacheMaxItemSize > cacheMaxItemSize {
		return fmt.Errorf(
			"skyobject.Config.CacheaxItemSize is too big: %d (> %d)",
			c.CacheMaxItemSize, cacheMaxItemSize)
	}

	if c.MaxObjectSize < 1024 {
		return fmt.Errorf("skyobject.Config.MAxObjectSize is too small: %d",
			c.MaxObjectSize)
	}

	return nil
}
