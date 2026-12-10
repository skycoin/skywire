// Package pqidentity pkg/pqidentity/pqidentity.go c0-com-crypto
//
// The post-quantum seeds of a node. The PQ keys come from their own random
// seeds and never from the secp256k1 secret key (docs/design/pq-identity.md §3).
// The seeds live in the visor config next to sk. The recovery seed lives in
// its own file, meant to be moved offline.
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

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

const (
	// RecoveryFileName holds the recovery key seed. It is meant to be moved offline.
	RecoveryFileName = "pq-recovery.json"
	// LegacyFileName held the seeds in develop builds before they moved into
	// the config. A visor reads it once and deletes it.
	LegacyFileName = "pq-identity.json"

	// filePerm matches cipher.LoadOrGenerateKey: owner read and write only.
	filePerm = 0o600
)

var (
	// ErrKeyMismatch is returned when a file belongs to another secp256k1 key.
	ErrKeyMismatch = errors.New("pq file was made for another public key")
	// ErrSeeds is returned for seeds of the wrong size or encoding.
	ErrSeeds = errors.New("pq seeds are malformed")
)

// Seeds are the secrets a node's binding is rebuilt from. The public keys are
// derived, so the same seeds and secret key always give the same binding.
type Seeds struct {
	MLKEM          string           `json:"mlkem768_seed"`
	MLDSA          string           `json:"mldsa65_seed"`
	RecoveryDigest pqbinding.Digest `json:"recovery_digest"`
}

// String keeps the seeds out of logs and %v output.
func (s Seeds) String() string { return "(pq seeds)" }

// GoString keeps the seeds out of %#v output.
func (s Seeds) GoString() string { return s.String() }

// SeedsGenerate returns fresh seeds and the seed of the recovery key whose
// digest they commit to.
func SeedsGenerate() (seeds *Seeds, recoverySeed []byte, err error) {
	mlkemSeed := make([]byte, mlkem.SeedSize)
	mldsaSeed := make([]byte, mldsa.PrivateKeySize)
	recoverySeed = make([]byte, mldsa.PrivateKeySize)
	for _, b := range [][]byte{mlkemSeed, mldsaSeed, recoverySeed} {
		if _, err := rand.Read(b); err != nil {
			return nil, nil, err
		}
	}
	recovery, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), recoverySeed)
	if err != nil {
		return nil, nil, err
	}
	return &Seeds{
		MLKEM:          hex.EncodeToString(mlkemSeed),
		MLDSA:          hex.EncodeToString(mldsaSeed),
		RecoveryDigest: pqbinding.RecoveryDigestOf(recovery.PublicKey().Bytes()),
	}, recoverySeed, nil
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
	b, err := pqbinding.New(sk, dsa, kem.EncapsulationKey().Bytes(), s.RecoveryDigest)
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
	return pqbinding.Unsigned(pk, kem.EncapsulationKey().Bytes(), dsa.PublicKey().Bytes(), s.RecoveryDigest), nil
}

// recoveryFile is the JSON form of RecoveryFileName.
type recoveryFile struct {
	Note           string           `json:"note"`
	PK             cipher.PubKey    `json:"pk"`
	MLDSASeed      string           `json:"mldsa65_seed"`
	RecoveryDigest pqbinding.Digest `json:"recovery_digest"`
}

// RecoveryKey is the content of a recovery file.
type RecoveryKey struct {
	PK     cipher.PubKey
	Key    *mldsa.PrivateKey
	Digest pqbinding.Digest
}

// RecoveryNote is the text shown once, when a recovery file is created.
func RecoveryNote(path string) string {
	return fmt.Sprintf("A post-quantum recovery key was written to %s. "+
		"Move it to offline storage and delete it from this machine. "+
		"It is the only way to replace this node's PQ keys if its config is lost "+
		"(skywire cli visor pq rebind --recovery <file>).", path)
}

// RecoveryFileWrite writes a new recovery file. It never overwrites a file.
func RecoveryFileWrite(path string, pk cipher.PubKey, recoverySeed []byte) error {
	recovery, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), recoverySeed)
	if err != nil {
		return err
	}
	return writeNew(path, recoveryFile{
		Note:           "Offline recovery key for the post-quantum identity of this node. Keep it offline.",
		PK:             pk,
		MLDSASeed:      hex.EncodeToString(recoverySeed),
		RecoveryDigest: pqbinding.RecoveryDigestOf(recovery.PublicKey().Bytes()),
	})
}

// RecoveryFileRead reads a recovery file and checks its digest.
func RecoveryFileRead(path string) (*RecoveryKey, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the operator's own recovery file
	if err != nil {
		return nil, err
	}
	var rf recoveryFile
	if err := json.Unmarshal(raw, &rf); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	seed, err := hex.DecodeString(rf.MLDSASeed)
	if err != nil || len(seed) != mldsa.PrivateKeySize {
		return nil, fmt.Errorf("%s: %w: recovery seed", path, ErrSeeds)
	}
	key, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed)
	if err != nil {
		return nil, err
	}
	digest := pqbinding.RecoveryDigestOf(key.PublicKey().Bytes())
	if digest != rf.RecoveryDigest {
		return nil, fmt.Errorf("%s: recovery seed does not match its digest", path)
	}
	return &RecoveryKey{PK: rf.PK, Key: key, Digest: digest}, nil
}

// RecoveryFileFree returns RecoveryFileName in dir, or, when that already
// holds an older key, a name carrying the new digest, so no recovery file is
// ever overwritten.
func RecoveryFileFree(dir string, digest pqbinding.Digest) string {
	path := filepath.Join(dir, RecoveryFileName)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return path
	}
	return filepath.Join(dir, "pq-recovery-"+digest.Hex()+".json")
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
// os.ErrNotExist when there is no such file.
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

func writeNew(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "\t")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, filePerm) //nolint:gosec // the node's own key file
	if err != nil {
		return err
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		f.Close() //nolint:errcheck,gosec
		return err
	}
	return f.Close()
}
