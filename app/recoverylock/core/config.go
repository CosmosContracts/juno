// Package core holds the chain independent part of the recovery lock:
// configuration, the active window, the listed set, the allowed message
// registry and the strict check of contract exit messages. It has no
// dependency on any Cosmos SDK version.
package core

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
)

// AddrLen is the address length for Juno user accounts. The manifest
// validator also checks module account addresses.
const AddrLen = 20

// MaxFeePayers caps the fee payer set.
const MaxFeePayers = 16

// errLock prefixes the errors of this package.
var errLock = errors.New("recovery lock")

// Config is compiled into the binary of each chain.
type Config struct {
	listed   map[string]struct{}
	sorted   [][]byte
	recovery []byte
	payers   map[string]struct{}
	start    int64
	expiry   int64
	// exitCodes maps a contract code checksum to the kind of contract whose
	// exit messages listed wallets may send to it.
	exitCodes map[string]string
}

// NewConfig validates and builds a configuration.
//   - listed: account address bytes of the listed wallets
//   - recovery: address bytes of the only allowed destination
//   - feePayers: address bytes of the accounts allowed to pay fees for
//     transactions that involve a listed address (1 to MaxFeePayers)
//   - activationHeight: first block height at which the lock applies
//   - expiryUnix: block time (unix seconds) from which the lock stops applying
func NewConfig(listed [][]byte, recovery []byte, feePayers [][]byte, activationHeight, expiryUnix int64) (*Config, error) {
	if len(listed) == 0 {
		return nil, fmt.Errorf("%w: empty list", errLock)
	}
	if len(feePayers) == 0 || len(feePayers) > MaxFeePayers {
		return nil, fmt.Errorf("%w: need 1 to %d fee payers, got %d", errLock, MaxFeePayers, len(feePayers))
	}
	if activationHeight <= 0 || expiryUnix <= 0 {
		return nil, fmt.Errorf("%w: invalid activation height %d or expiry time %d", errLock, activationHeight, expiryUnix)
	}
	if err := checkLen("recovery address", recovery); err != nil {
		return nil, err
	}
	c := &Config{
		listed:   make(map[string]struct{}, len(listed)),
		recovery: clone(recovery),
		payers:   make(map[string]struct{}, len(feePayers)),
		start:    activationHeight,
		expiry:   expiryUnix,
	}
	for i, a := range listed {
		if err := checkLen(fmt.Sprintf("listed address %d", i), a); err != nil {
			return nil, err
		}
		if _, dup := c.listed[string(a)]; dup {
			continue
		}
		c.listed[string(a)] = struct{}{}
		c.sorted = append(c.sorted, clone(a))
	}
	for i, p := range feePayers {
		if err := checkLen(fmt.Sprintf("fee payer %d", i), p); err != nil {
			return nil, err
		}
		if c.IsListed(p) || bytes.Equal(p, recovery) {
			return nil, fmt.Errorf("%w: a fee payer must not be listed or be the recovery address", errLock)
		}
		c.payers[string(p)] = struct{}{}
	}
	if c.IsListed(c.recovery) {
		return nil, fmt.Errorf("%w: the recovery address must not be listed", errLock)
	}
	sort.Slice(c.sorted, func(i, j int) bool { return bytes.Compare(c.sorted[i], c.sorted[j]) < 0 })
	return c, nil
}

func checkLen(what string, b []byte) error {
	if len(b) != AddrLen {
		return fmt.Errorf("%w: %s has %d bytes, want %d", errLock, what, len(b), AddrLen)
	}
	return nil
}

func clone(b []byte) []byte { return append([]byte(nil), b...) }

// Active reports whether the lock applies to a block at this height and block
// time. Callers must check this first and do nothing else when it is false
// (no state reads, no gas, no events).
func (c *Config) Active(height, unixTime int64) bool {
	return height >= c.start && unixTime < c.expiry
}

// HeightActive reports whether the height is at or after activation, ignoring
// expiry. Used only where the block time is unknown (CheckTx right after a
// restart), which makes the mempool stricter, never consensus.
func (c *Config) HeightActive(height int64) bool { return height >= c.start }

// IsListed reports whether addr belongs to a listed wallet.
func (c *Config) IsListed(addr []byte) bool {
	_, ok := c.listed[string(addr)]
	return ok
}

// IsRecovery reports whether addr is the recovery address.
func (c *Config) IsRecovery(addr []byte) bool { return bytes.Equal(addr, c.recovery) }

// IsFeePayer reports whether addr is one of the configured fee payers.
func (c *Config) IsFeePayer(addr []byte) bool {
	_, ok := c.payers[string(addr)]
	return ok
}

// Recovery returns a copy of the recovery address bytes.
func (c *Config) Recovery() []byte { return clone(c.recovery) }

// FeePayers returns the fee payers in ascending byte order.
func (c *Config) FeePayers() [][]byte {
	out := make([][]byte, 0, len(c.payers))
	for _, p := range slices.Sorted(maps.Keys(c.payers)) {
		out = append(out, []byte(p))
	}
	return out
}

// Listed returns the listed addresses in ascending byte order.
func (c *Config) Listed() [][]byte {
	out := make([][]byte, len(c.sorted))
	for i, a := range c.sorted {
		out[i] = clone(a)
	}
	return out
}

// ChecksumLen is the length of a contract code checksum (SHA-256).
const ChecksumLen = 32

// AddExitCode registers a contract code checksum and the kind of contract it
// is. Listed wallets may send that kind's exit messages to contracts running
// this code. It is called only while the configuration is built.
func (c *Config) AddExitCode(checksum []byte, kind string) error {
	if len(checksum) != ChecksumLen {
		return fmt.Errorf("%w: code checksum has %d bytes, want %d", errLock, len(checksum), ChecksumLen)
	}
	if kind == "" {
		return fmt.Errorf("%w: empty contract kind", errLock)
	}
	if c.exitCodes == nil {
		c.exitCodes = map[string]string{}
	}
	if _, dup := c.exitCodes[string(checksum)]; dup {
		return fmt.Errorf("%w: duplicate code checksum %X", errLock, checksum)
	}
	c.exitCodes[string(checksum)] = kind
	return nil
}

// ExitKind returns the contract kind registered for a code checksum.
func (c *Config) ExitKind(checksum []byte) (string, bool) {
	kind, ok := c.exitCodes[string(checksum)]
	return kind, ok
}

// ExitCodeCount returns the number of registered code checksums.
func (c *Config) ExitCodeCount() int { return len(c.exitCodes) }

// Window returns the activation height and the expiry time (unix seconds).
func (c *Config) Window() (int64, int64) { return c.start, c.expiry }
