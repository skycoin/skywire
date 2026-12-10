// Package pqidentity pkg/pqidentity/pqidentity.go c0-com-crypto
//
// The post-quantum key files of a node. The PQ keys come from their own random
// seeds and never from the secp256k1 secret key (docs/design/pq-identity.md §3).
package pqidentity

import (
	"crypto/mldsa"
	"crypto/mlkem"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

const (
	// KeyFileName holds the ML-KEM and ML-DSA seeds and the signed binding.
	KeyFileName = "pq-identity.json"
	// RecoveryFileName holds the recovery key seed. It is meant to be moved offline.
	RecoveryFileName = "pq-recovery.json"

	// filePerm matches cipher.LoadOrGenerateKey: owner read and write only.
	filePerm = 0o600
)

// ErrKeyMismatch is returned when the key file belongs to another secp256k1 key.
var ErrKeyMismatch = errors.New("pq key file was made for another public key")

// keyFile is the JSON form of KeyFileName.
type keyFile struct {
	MLKEMSeed      string             `json:"mlkem768_seed"`
	MLDSASeed      string             `json:"mldsa65_seed"`
	RecoveryDigest pqbinding.Digest   `json:"recovery_digest"`
	Binding        *pqbinding.Binding `json:"binding"`
}

// recoveryFile is the JSON form of RecoveryFileName.
type recoveryFile struct {
	Note           string           `json:"note"`
	PK             cipher.PubKey    `json:"pk"`
	MLDSASeed      string           `json:"mldsa65_seed"`
	RecoveryDigest pqbinding.Digest `json:"recovery_digest"`
}

// Identity is a node's PQ keys and their binding.
type Identity struct {
	Binding   *pqbinding.Binding
	mlkemSeed []byte
	mldsaSeed []byte
}

// MLKEMKey returns the ML-KEM-768 decapsulation key, made from its seed.
func (id *Identity) MLKEMKey() (*mlkem.DecapsulationKey768, error) {
	return mlkem.NewDecapsulationKey768(id.mlkemSeed)
}

// MLDSAKey returns the ML-DSA-65 private key, made from its seed.
func (id *Identity) MLDSAKey() (*mldsa.PrivateKey, error) {
	return mldsa.NewPrivateKey(mldsa.MLDSA65(), id.mldsaSeed)
}

// RecoveryNote is the text shown once, when the recovery file is created.
func RecoveryNote(dir string) string {
	return fmt.Sprintf("A post-quantum recovery key was written to %s. "+
		"Move it to offline storage and delete it from this machine. "+
		"It is the only way to replace this node's PQ keys if %s is lost.",
		filepath.Join(dir, RecoveryFileName), filepath.Join(dir, KeyFileName))
}

// FileLoadOrCreate loads the PQ identity in dir, or creates it with fresh seeds
// and a binding signed by sk. created is true when the files were written now.
func FileLoadOrCreate(dir string, sk cipher.SecKey) (id *Identity, created bool, err error) {
	pk, err := sk.PubKey()
	if err != nil {
		return nil, false, err
	}
	path := filepath.Join(dir, KeyFileName)
	raw, err := os.ReadFile(path) //nolint:gosec // the node's own key file
	if err == nil {
		id, err := parse(raw, pk)
		if err != nil {
			return nil, false, fmt.Errorf("%s: %w", path, err)
		}
		return id, false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, false, err
	}
	id, err = create(dir, sk, pk)
	if err != nil {
		return nil, false, err
	}
	return id, true, nil
}

func parse(raw []byte, pk cipher.PubKey) (*Identity, error) {
	var kf keyFile
	if err := json.Unmarshal(raw, &kf); err != nil {
		return nil, err
	}
	if kf.Binding == nil {
		return nil, errors.New("pq key file has no binding")
	}
	id := &Identity{Binding: kf.Binding}
	var err error
	if id.mlkemSeed, err = hex.DecodeString(kf.MLKEMSeed); err != nil {
		return nil, fmt.Errorf("mlkem seed: %w", err)
	}
	if id.mldsaSeed, err = hex.DecodeString(kf.MLDSASeed); err != nil {
		return nil, fmt.Errorf("mldsa seed: %w", err)
	}
	if kf.Binding.PK != pk {
		return nil, fmt.Errorf("%w %s, this node is %s", ErrKeyMismatch, kf.Binding.PK, pk)
	}
	if err := kf.Binding.Verify(); err != nil {
		return nil, err
	}
	kem, err := id.MLKEMKey()
	if err != nil {
		return nil, err
	}
	dsa, err := id.MLDSAKey()
	if err != nil {
		return nil, err
	}
	if string(kem.EncapsulationKey().Bytes()) != string(kf.Binding.MLKEMKey) ||
		string(dsa.PublicKey().Bytes()) != string(kf.Binding.MLDSAKey) ||
		kf.RecoveryDigest != kf.Binding.RecoveryDigest {
		return nil, errors.New("pq key file seeds do not match its binding")
	}
	return id, nil
}

func create(dir string, sk cipher.SecKey, pk cipher.PubKey) (*Identity, error) {
	id := &Identity{
		mlkemSeed: make([]byte, mlkem.SeedSize),
		mldsaSeed: make([]byte, mldsa.PrivateKeySize),
	}
	recoverySeed := make([]byte, mldsa.PrivateKeySize)
	for _, b := range [][]byte{id.mlkemSeed, id.mldsaSeed, recoverySeed} {
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
	}
	kem, err := id.MLKEMKey()
	if err != nil {
		return nil, err
	}
	dsa, err := id.MLDSAKey()
	if err != nil {
		return nil, err
	}
	recovery, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), recoverySeed)
	if err != nil {
		return nil, err
	}
	digest := pqbinding.RecoveryDigestOf(recovery.PublicKey().Bytes())
	id.Binding, err = pqbinding.New(sk, kem.EncapsulationKey().Bytes(), dsa.PublicKey().Bytes(), digest, time.Now())
	if err != nil {
		return nil, err
	}

	// The recovery file goes first, so a key file never exists without one.
	// Both are created exclusively and an existing file is never overwritten.
	if err := writeNew(filepath.Join(dir, RecoveryFileName), recoveryFile{
		Note:           "Offline recovery key for the post-quantum identity of this node. Keep it offline.",
		PK:             pk,
		MLDSASeed:      hex.EncodeToString(recoverySeed),
		RecoveryDigest: digest,
	}); err != nil {
		return nil, err
	}
	if err := writeNew(filepath.Join(dir, KeyFileName), keyFile{
		MLKEMSeed:      hex.EncodeToString(id.mlkemSeed),
		MLDSASeed:      hex.EncodeToString(id.mldsaSeed),
		RecoveryDigest: digest,
		Binding:        id.Binding,
	}); err != nil {
		return nil, err
	}
	return id, nil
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
