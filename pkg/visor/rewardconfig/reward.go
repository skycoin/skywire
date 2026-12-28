// Package rewardconfig pkg/visor/rewardconfig/reward.go c3-app-rewards
package rewardconfig

import (
	"errors"
	"fmt"
	"strings"

	coincipher "github.com/skycoin/skycoin/src/cipher"
	"github.com/skycoin/skycoin/src/cipher/bip32"
)

// Reward represents the json-encoded contents of the reward.json file
type Reward struct {
	RewardAddress string `json:"reward_address,omitempty"`
	// AcceptRisk opts in to a single address, see SingleAddressRisk.
	AcceptRisk bool `json:"accept_risk,omitempty"`
}

// ValidateRewardAddress accepts a skycoin address or bip32 xpub and returns its canonical
// form, whether it is an xpub, and any error.
func ValidateRewardAddress(addr string) (canonical string, xpub bool, err error) {
	addr = strings.TrimSpace(addr)
	// Try xpub first (starts with "xpub")
	if strings.HasPrefix(addr, "xpub") {
		pk, err := bip32.DeserializeEncodedPublicKey(addr)
		if err != nil {
			return "", false, fmt.Errorf("invalid xpub key: %w", err)
		}
		_ = pk
		return addr, true, nil
	}
	// Try skycoin address
	cAddr, err := coincipher.DecodeBase58Address(addr)
	if err != nil {
		return "", false, fmt.Errorf("invalid skycoin address: %w", err)
	}
	return cAddr.String(), false, nil
}

// ErrSingleAddress rejects a plain address, which shows all its rewards to anyone and links
// them when spent. An xpub pays a fresh address.
var ErrSingleAddress = errors.New("a single skycoin address is accepted as a reward address only with an explicit opt-in: " +
	"set your wallet's account xpub instead, so each reward goes to a fresh address. " +
	"In the Skycoin desktop wallet or skycoin-web, copy the wallet's Account xPub. " +
	"To use a single address anyway, accept the risk with: skywire cli reward ADDRESS --accept-risk")

// ErrAddressSpent is returned for a single address that has sent coins. It
// earns no rewards, so it is refused as a reward address.
var ErrAddressSpent = errors.New("this address has already sent coins, so it cannot earn rewards. " +
	"Set your wallet's account xpub, or an address that has never sent coins")

// SingleAddressRisk is shown wherever a single reward address is set or shown.
const SingleAddressRisk = "A single reward address stops earning rewards from the first reward day after it sends coins. " +
	"Send from it only after switching to an xpub. An account xpub avoids this."

// ValidateRewardSetting accepts an xpub, or a single address only with acceptRisk. The
// caller must then refuse one that has sent coins (see AddressExposure).
func ValidateRewardSetting(addr string, acceptRisk bool) (canonical string, xpub bool, err error) {
	canonical, xpub, err = ValidateRewardAddress(addr)
	if err != nil {
		return "", false, err
	}
	if !xpub {
		if !acceptRisk {
			return "", false, ErrSingleAddress
		}
		return canonical, false, nil
	}
	if CheckXpubDepth(canonical) != "" {
		return "", true, ErrNotAccountXpub
	}
	// A BIP44 account is always a hardened child, m/44'/coin'/account'.
	if pk, err := bip32.DeserializeEncodedPublicKey(canonical); err == nil && pk.ChildNumber() < bip32.FirstHardenedChild {
		return "", true, ErrNotAccountXpub
	}
	if _, err := RewardAddresses(canonical, 1); err != nil {
		return "", true, fmt.Errorf("no reward address can be derived from this xpub: %w", err)
	}
	return canonical, true, nil
}

// ErrNotAccountXpub rejects a non-account xpub. A chain xpub (depth 4) would pay addresses
// its wallet never shows.
var ErrNotAccountXpub = errors.New("this xpub is not a wallet's account xpub (depth 3). " +
	"In the Skycoin desktop wallet or skycoin-web, copy the Account xPub, not the xPub of the External Chain. " +
	"From the CLI: skywire skycoin cli walletKeyExport WALLET -k xpub --path=0")

// AccountXpubDepth is the depth of a BIP44 account xpub, m/44'/coin'/account'.
const AccountXpubDepth = 3

// ValidateRewardXpub validates a reward address being set, which must be a
// BIP44 account xpub. Addresses already set are still read with ValidateRewardAddress.
func ValidateRewardXpub(addr string) (string, error) {
	canonical, _, err := ValidateRewardSetting(addr, false)
	return canonical, err
}

// CheckXpubDepth returns a message if xpub is not at BIP44 depth 3, else "", for xpubs set
// before that was enforced.
func CheckXpubDepth(xpub string) string {
	pk, err := bip32.DeserializeEncodedPublicKey(xpub)
	if err != nil {
		return ""
	}
	if pk.Depth != AccountXpubDepth {
		return fmt.Sprintf("this xpub is at depth %d, not the account level (depth 3), "+
			"so rewards would go to addresses its wallet never shows. Set the wallet's Account xPub instead "+
			"(skywire skycoin cli walletKeyExport WALLET -k xpub --path=0)", pk.Depth)
	}
	return ""
}

// RewardAddresses derives the first n external addresses of an account xpub, skipping
// keyless indexes. Rewards pay these in order, so wallets should list them.
func RewardAddresses(xpub string, n uint32) ([]string, error) {
	if msg := CheckXpubDepth(xpub); msg != "" {
		return nil, errors.New(msg)
	}
	addrs := make([]string, 0, n)
	for i := uint32(0); len(addrs) < int(n); i++ {
		a, err := DeriveExternalAddressFromXpub(xpub, i)
		if errors.Is(err, ErrNoAddressAtIndex) {
			continue
		}
		if err != nil {
			return nil, err
		}
		addrs = append(addrs, a)
	}
	return addrs, nil
}

// ErrNoAddressAtIndex means BIP32 derives no key here, so skip to the next index.
// https://github.com/bitcoin/bips/blob/master/bip-0032.mediawiki
var ErrNoAddressAtIndex = errors.New("BIP32 derives no key at this index")

// deriveChild is the address step of DeriveExternalAddressFromXpub. Tests
// replace it, since a real index without a key is found once in 2^127.
var deriveChild = (*bip32.PublicKey).NewPublicChildKey

// DeriveExternalAddressFromXpub derives a reward address on the external chain (0/index).
// Callers skip ErrNoAddressAtIndex.
func DeriveExternalAddressFromXpub(xpub string, index uint32) (string, error) {
	accountKey, err := bip32.DeserializeEncodedPublicKey(xpub)
	if err != nil {
		return "", fmt.Errorf("invalid xpub: %w", err)
	}

	// Derive external chain key: account_xpub → child(0)
	externalChainKey, err := accountKey.NewPublicChildKey(0) // 0 = external chain
	if err != nil {
		return "", fmt.Errorf("derive external chain: %w", err)
	}

	// Derive address at index
	addrKey, err := deriveChild(externalChainKey, index)
	if bip32.IsImpossibleChildError(err) {
		return "", fmt.Errorf("index %d: %w", index, ErrNoAddressAtIndex)
	}
	if err != nil {
		return "", fmt.Errorf("derive address at index %d: %w", index, err)
	}

	cpk, err := coincipher.NewPubKey(addrKey.Key)
	if err != nil {
		return "", fmt.Errorf("invalid derived public key: %w", err)
	}

	addr := coincipher.AddressFromPubKey(cpk)
	return addr.String(), nil
}

// DeriveLoginAddressFromXpub derives a login address on the change chain (1/index). It needs
// a depth 3 account xpub, not the web wallet's depth 4 one.
func DeriveLoginAddressFromXpub(xpub string, index uint32) (string, error) {
	// Parse the account-level xpub
	accountKey, err := bip32.DeserializeEncodedPublicKey(xpub)
	if err != nil {
		return "", fmt.Errorf("invalid xpub: %w", err)
	}

	// A depth 4 xpub is a chain key, which cannot derive the change chain.
	if accountKey.Depth == 4 {
		return "", fmt.Errorf("xpub is at chain level (depth 4), not account level (depth 3); " +
			"use 'skywire skycoin cli walletKeyExport WALLET -k xpub --path=0' to get the account-level xpub")
	}

	// Derive change chain key: account_xpub → child(1)
	changeChainKey, err := accountKey.NewPublicChildKey(1) // 1 = change chain
	if err != nil {
		return "", fmt.Errorf("derive change chain: %w", err)
	}

	// Derive address at index: change_chain → child(index)
	addrKey, err := changeChainKey.NewPublicChildKey(index)
	if bip32.IsImpossibleChildError(err) {
		return "", fmt.Errorf("index %d: %w", index, ErrNoAddressAtIndex)
	}
	if err != nil {
		return "", fmt.Errorf("derive address at index %d: %w", index, err)
	}

	// Convert to skycoin address
	cpk, err := coincipher.NewPubKey(addrKey.Key)
	if err != nil {
		return "", fmt.Errorf("invalid derived public key: %w", err)
	}

	addr := coincipher.AddressFromPubKey(cpk)
	return addr.String(), nil
}
