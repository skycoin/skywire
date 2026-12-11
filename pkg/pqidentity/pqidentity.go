// Package pqidentity pkg/pqidentity/pqidentity.go c0-com-crypto
//
// The post-quantum seeds of a node. The PQ keys come from their own random
// seeds and never from the secp256k1 secret key (docs/design/pq-identity.md §3).
// The seeds live in the visor config next to sk, the recovery seed with them.
package pqidentity

import (
	"crypto/mldsa"
	"crypto/mlkem"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

const (
	// RecoveryFileName held the ML-DSA recovery seed in develop builds. A
	// visor moves it into the config once and deletes it.
	RecoveryFileName = "pq-recovery.json"
	// LegacyFileName held the seeds in develop builds before they moved into
	// the config. A visor reads it once and deletes it.
	LegacyFileName = "pq-identity.json"

	// recoverySeedsOlderMax bounds the older recovery seeds kept in the config.
	recoverySeedsOlderMax = 8
)

var (
	// ErrKeyMismatch is returned when a file belongs to another secp256k1 key.
	ErrKeyMismatch = errors.New("pq file was made for another public key")
	// ErrSeeds is returned for seeds of the wrong size or encoding.
	ErrSeeds = errors.New("pq seeds are malformed")
	// ErrRecoverySeedMissing is returned when no recovery seed at hand matches
	// the recovery key a binding commits to.
	ErrRecoverySeedMissing = errors.New("no recovery seed matches the recovery key the binding commits to")
)

// recoveryFileNameRe matches the recovery files of develop builds:
// pq-recovery.json and pq-recovery-<digest>.json.
var recoveryFileNameRe = regexp.MustCompile(`^pq-recovery(-[0-9a-f]{64})?\.json$`)

// RecoverySeed is a recovery seed this node committed to before. The digest
// is kept with it, so a match needs no key derivation.
type RecoverySeed struct {
	Algorithm pqbinding.RecoveryAlgorithm `json:"algorithm"`
	Seed      string                      `json:"seed"`
	Digest    pqbinding.Digest            `json:"digest"`
}

// Seeds are the secrets a node's binding is rebuilt from, and the recovery
// seed it commits to. The public keys are derived, so the same seeds and
// secret key always give the same binding.
type Seeds struct {
	MLKEM          string           `json:"mlkem768_seed"`
	MLDSA          string           `json:"mldsa65_seed"`
	RecoveryDigest pqbinding.Digest `json:"recovery_digest"`
	// RecoveryAlgorithm is zero in seeds a develop build wrote, whose
	// recovery key was ML-DSA-65 and lived in its own file.
	RecoveryAlgorithm pqbinding.RecoveryAlgorithm `json:"recovery_algorithm,omitempty"`
	// RecoverySeed is the seed of the recovery key the binding commits to.
	RecoverySeed string `json:"recovery_seed,omitempty"`
	// RecoverySeedsOlder are recovery seeds the node committed to before:
	// one a rebind has not replaced yet, or one migrated from a develop
	// build's recovery file. An automatic rebind tries them too.
	RecoverySeedsOlder []RecoverySeed `json:"recovery_seeds_older,omitempty"`
}

// String keeps the seeds out of logs and %v output.
func (s Seeds) String() string { return "(pq seeds)" }

// GoString keeps the seeds out of %#v output.
func (s Seeds) GoString() string { return s.String() }

// String keeps the seed out of logs and %v output.
func (s RecoverySeed) String() string { return "(pq recovery seed)" }

// GoString keeps the seed out of %#v output.
func (s RecoverySeed) GoString() string { return s.String() }

// SeedsGenerate returns fresh seeds and a fresh recovery seed they commit to.
func SeedsGenerate() (*Seeds, error) {
	mlkemSeed := make([]byte, mlkem.SeedSize)
	mldsaSeed := make([]byte, mldsa.PrivateKeySize)
	for _, b := range [][]byte{mlkemSeed, mldsaSeed} {
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
	}
	s := &Seeds{MLKEM: hex.EncodeToString(mlkemSeed), MLDSA: hex.EncodeToString(mldsaSeed)}
	if err := s.RecoveryRotate(); err != nil {
		return nil, err
	}
	return s, nil
}

// Recovery returns the commitment to the recovery key the seeds bind.
func (s *Seeds) Recovery() pqbinding.RecoveryCommitment {
	return pqbinding.RecoveryCommitment{Algorithm: s.RecoveryAlgorithm, Digest: s.RecoveryDigest}
}

// RecoveryCurrent reports whether the seeds commit to an SLH-DSA recovery
// key. Seeds a develop build wrote do not, and need RecoveryRotate.
func (s *Seeds) RecoveryCurrent() bool {
	return s.RecoveryAlgorithm == pqbinding.RecoveryAlgorithmSLHDSASHA2192s
}

// RecoveryRotate commits the seeds to a fresh recovery key. The recovery seed
// they held, if any, moves to RecoverySeedsOlder, so a rebind that has not
// reached discovery yet can still be finished with it.
func (s *Seeds) RecoveryRotate() error {
	seed, err := pqbinding.RecoverySeedGenerate()
	if err != nil {
		return err
	}
	key, err := pqbinding.RecoveryKeyFromSeed(seed)
	if err != nil {
		return err
	}
	if s.RecoverySeed != "" {
		s.RecoverySeedOlderAdd(RecoverySeed{Algorithm: s.RecoveryAlgorithm, Seed: s.RecoverySeed, Digest: s.RecoveryDigest})
	}
	c := key.Commitment()
	s.RecoveryAlgorithm, s.RecoveryDigest, s.RecoverySeed = c.Algorithm, c.Digest, hex.EncodeToString(seed)
	return nil
}

// RecoverySeedOlderAdd keeps an older recovery seed, newest last, once.
func (s *Seeds) RecoverySeedOlderAdd(old RecoverySeed) {
	for _, have := range s.RecoverySeedsOlder {
		if have.Seed == old.Seed {
			return
		}
	}
	s.RecoverySeedsOlder = append(s.RecoverySeedsOlder, old)
	if n := len(s.RecoverySeedsOlder); n > recoverySeedsOlderMax {
		s.RecoverySeedsOlder = s.RecoverySeedsOlder[n-recoverySeedsOlderMax:]
	}
}

// RecoverySeedOlderDrop forgets the older recovery seeds for c. A rebind
// reveals the recovery key, so once discovery accepted it the seed is spent.
func (s *Seeds) RecoverySeedOlderDrop(c pqbinding.RecoveryCommitment) {
	kept := s.RecoverySeedsOlder[:0]
	for _, old := range s.RecoverySeedsOlder {
		if old.Algorithm != c.Algorithm || old.Digest != c.Digest {
			kept = append(kept, old)
		}
	}
	s.RecoverySeedsOlder = kept
	if len(kept) == 0 {
		s.RecoverySeedsOlder = nil
	}
}

// RecoveryKeyFor returns the recovery key for c from the current or an older
// recovery seed, or ErrRecoverySeedMissing.
func (s *Seeds) RecoveryKeyFor(c pqbinding.RecoveryCommitment) (*pqbinding.RecoveryKey, error) {
	candidates := append([]RecoverySeed{{Algorithm: s.RecoveryAlgorithm, Seed: s.RecoverySeed, Digest: s.RecoveryDigest}},
		s.RecoverySeedsOlder...)
	for _, cand := range candidates {
		if cand.Seed == "" || cand.Algorithm != c.Algorithm || cand.Digest != c.Digest {
			continue
		}
		seed, err := hex.DecodeString(cand.Seed)
		if err != nil {
			continue
		}
		key, err := pqbinding.RecoveryKeyFromSeed(seed)
		if err != nil || key.Commitment() != c {
			continue
		}
		return key, nil
	}
	return nil, ErrRecoverySeedMissing
}

// Identity is a node's PQ keys and their binding.
type Identity struct {
	Binding *pqbinding.Binding
	mlkem   *mlkem.DecapsulationKey768
	mldsa   *mldsa.PrivateKey
}

// MLKEMKey returns the ML-KEM-768 decapsulation key.
func (id *Identity) MLKEMKey() *mlkem.DecapsulationKey768 { return id.mlkem }

// MLDSAKey returns the ML-DSA-65 private key.
func (id *Identity) MLDSAKey() *mldsa.PrivateKey { return id.mldsa }

func (s *Seeds) keys() (*mlkem.DecapsulationKey768, *mldsa.PrivateKey, error) {
	kemSeed, err := hex.DecodeString(s.MLKEM)
	if err != nil || len(kemSeed) != mlkem.SeedSize {
		return nil, nil, fmt.Errorf("%w: ML-KEM seed", ErrSeeds)
	}
	dsaSeed, err := hex.DecodeString(s.MLDSA)
	if err != nil || len(dsaSeed) != mldsa.PrivateKeySize {
		return nil, nil, fmt.Errorf("%w: ML-DSA seed", ErrSeeds)
	}
	kem, err := mlkem.NewDecapsulationKey768(kemSeed)
	if err != nil {
		return nil, nil, err
	}
	dsa, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), dsaSeed)
	if err != nil {
		return nil, nil, err
	}
	return kem, dsa, nil
}

// Identity rebuilds the keys and the binding signed by sk.
func (s *Seeds) Identity(sk cipher.SecKey) (*Identity, error) {
	kem, dsa, err := s.keys()
	if err != nil {
		return nil, err
	}
	b, err := pqbinding.New(sk, dsa, kem.EncapsulationKey().Bytes(), s.Recovery())
	if err != nil {
		return nil, err
	}
	return &Identity{Binding: b, mlkem: kem, mldsa: dsa}, nil
}

// Unsigned returns the binding content for pk with no signatures, for signing
// a rebind where the secp256k1 key is not at hand.
func (s *Seeds) Unsigned(pk cipher.PubKey) (*pqbinding.Binding, error) {
	kem, dsa, err := s.keys()
	if err != nil {
		return nil, err
	}
	return pqbinding.Unsigned(pk, kem.EncapsulationKey().Bytes(), dsa.PublicKey().Bytes(), s.Recovery()), nil
}

// recoveryFile is the JSON form of a develop build's recovery file.
type recoveryFile struct {
	PK             cipher.PubKey    `json:"pk"`
	MLDSASeed      string           `json:"mldsa65_seed"`
	RecoveryDigest pqbinding.Digest `json:"recovery_digest"`
}

// RecoveryFilesRead reads the recovery files a develop build left in dir,
// pq-recovery.json and pq-recovery-<digest>.json, for pk. It returns their
// seeds and paths. A file for another key or one that does not parse is
// skipped and reported in skipped.
func RecoveryFilesRead(dir string, pk cipher.PubKey) (seeds []RecoverySeed, paths []string, skipped error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, nil
	}
	var errs []error
	for _, e := range entries {
		if e.IsDir() || !recoveryFileNameRe.MatchString(e.Name()) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(path) //nolint:gosec // the node's own recovery file
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var rf recoveryFile
		if err := json.Unmarshal(raw, &rf); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", path, err))
			continue
		}
		if rf.PK != pk {
			errs = append(errs, fmt.Errorf("%s: %w", path, ErrKeyMismatch))
			continue
		}
		seed, err := hex.DecodeString(rf.MLDSASeed)
		if err != nil || len(seed) != mldsa.PrivateKeySize {
			errs = append(errs, fmt.Errorf("%s: %w: recovery seed", path, ErrSeeds))
			continue
		}
		seeds = append(seeds, RecoverySeed{Algorithm: pqbinding.RecoveryAlgorithmMLDSA65, Seed: rf.MLDSASeed, Digest: rf.RecoveryDigest})
		paths = append(paths, path)
	}
	return seeds, paths, errors.Join(errs...)
}

// legacyFile is the JSON form of LegacyFileName. Its binding is not read.
type legacyFile struct {
	MLKEMSeed      string           `json:"mlkem768_seed"`
	MLDSASeed      string           `json:"mldsa65_seed"`
	RecoveryDigest pqbinding.Digest `json:"recovery_digest"`
	Binding        *struct {
		PK cipher.PubKey `json:"pk"`
	} `json:"binding"`
}

// LegacyFileRead reads the seeds from LegacyFileName in dir. It returns
// os.ErrNotExist when there is no such file. The seeds it returns commit to
// an ML-DSA recovery key and need RecoveryRotate.
func LegacyFileRead(dir string, pk cipher.PubKey) (*Seeds, error) {
	path := filepath.Join(dir, LegacyFileName)
	raw, err := os.ReadFile(path) //nolint:gosec // the node's own key file
	if err != nil {
		return nil, err
	}
	var lf legacyFile
	if err := json.Unmarshal(raw, &lf); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if lf.Binding == nil || lf.Binding.PK != pk {
		return nil, fmt.Errorf("%s: %w", path, ErrKeyMismatch)
	}
	seeds := &Seeds{MLKEM: lf.MLKEMSeed, MLDSA: lf.MLDSASeed, RecoveryDigest: lf.RecoveryDigest}
	if _, _, err := seeds.keys(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return seeds, nil
}

// Clone returns a copy of s that shares nothing with it.
func (s *Seeds) Clone() *Seeds {
	if s == nil {
		return nil
	}
	c := *s
	c.RecoverySeedsOlder = slices.Clone(s.RecoverySeedsOlder)
	return &c
}
