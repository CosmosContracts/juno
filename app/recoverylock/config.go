package recoverylock

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"cosmossdk.io/core/address"
	"cosmossdk.io/log"

	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"

	"github.com/CosmosContracts/juno/v31/app/recoverylock/core"
)

// ReleaseActivationHeight is the height of the v32 upgrade plan that contains
// the lock (app/upgrades/v32). Release builds refuse a params.json whose
// activation_height differs, so a change of the plan height changes this
// constant and activation_height in params.json together.
const ReleaseActivationHeight int64 = 44510000

// MinReleaseFeePayers is the minimum fee payer set size in release builds.
const MinReleaseFeePayers = 2

// ExpiryMarginSeconds is the margin required in release builds on top of two
// unbonding periods after the estimated activation time:
// expiry_time >= activation_time_estimate + 2 x unbonding_seconds + 7 days.
// Two periods because the attacker can fill all 7 unbonding entries of a
// delegation before activation; an undelegation by the recovery operator can
// then only start when the first of those entries completes, up to one
// unbonding period after activation, and completes one period later.
const ExpiryMarginSeconds = 7 * 24 * 3600

// MinMillisPerBlock and MaxMillisPerBlock bound the block time implied by
// the activation estimate in release builds:
// (activation_time_estimate - estimate_ref_time) / (activation_height -
// estimate_ref_height) must lie in [1 s, 6 s]. Juno mainnet block header
// times give 2.64 s per block over heights 44134696 to 44234696. The band
// accepts drift with room on both sides and refuses the mistakes that
// matter: a height or time with a digit too many or too few (a factor of 10),
// a time in milliseconds, or a height of another chain that is far from the
// Juno height.
const (
	MinMillisPerBlock = 1000
	MaxMillisPerBlock = 6000
)

// MinReleaseUnbondingSeconds is the Juno mainnet staking unbonding_time
// (2419200s, 28 days). unbonding_seconds in params.json may not be lower, so
// a typo cannot shrink the expiry margin.
const MinReleaseUnbondingSeconds = 28 * 24 * 3600

// testSeeds are the seeds of the test keys of the committed test values
// (private key = sha256 of the seed). Their addresses are refused outside
// test builds.
var testSeeds = []string{
	"recoverylock-test-recovery",
	"recoverylock-test-listed-0", "recoverylock-test-listed-1", "recoverylock-test-listed-2",
	"recoverylock-test-fee-payer-0", "recoverylock-test-fee-payer-1",
}

// knownTestAddresses returns the raw bytes of every known test address.
func knownTestAddresses() map[string]bool {
	out := map[string]bool{}
	for _, seed := range testSeeds {
		h := sha256.Sum256([]byte(seed))
		out[string((&secp256k1.PrivKey{Key: h[:]}).PubKey().Address())] = true
	}
	return out
}

type params struct {
	RecoveryAddress  string   `json:"recovery_address"`
	FeePayers        []string `json:"fee_payers"`
	ActivationHeight int64    `json:"activation_height"`
	ExpiryTime       int64    `json:"expiry_time"`
	// ActivationTimeEstimate is the expected block time (unix seconds) of the
	// activation height; UnbondingSeconds is the chain's live staking
	// unbonding_time. Release builds require
	// expiry_time >= activation_time_estimate + 2 x unbonding_seconds + 7 days
	// (see ExpiryMarginSeconds).
	//
	// EstimateRefHeight and EstimateRefTime are a real mainnet block height
	// and its block time (unix seconds) taken when the config is built.
	// Release builds require activation_height > estimate_ref_height and the
	// implied block time (activation_time_estimate - estimate_ref_time) /
	// (activation_height - estimate_ref_height) within [MinMillisPerBlock,
	// MaxMillisPerBlock], which cross-checks the activation height against
	// the time estimate.
	//
	// Estimate method (at release time): take the latest block (height h0,
	// time t0; these are estimate_ref_height and estimate_ref_time) and the
	// block 100000 heights earlier (time t1) from a node; average block time
	// b = (t0 - t1) / 100000; estimate = t0 + (H - h0) * b rounded up to the
	// hour, where H is the activation height. Use the later of this and the
	// planned halt time. The 7 day margin absorbs block time drift and a slow
	// restart at activation.
	ActivationTimeEstimate int64  `json:"activation_time_estimate"`
	UnbondingSeconds       int64  `json:"unbonding_seconds"`
	EstimateRefHeight      int64  `json:"estimate_ref_height"`
	EstimateRefTime        int64  `json:"estimate_ref_time"`
	ListSHA256             string `json:"list_sha256"`
	ListCount              int    `json:"list_count"`
	// ExitCodes are the contract codes whose exit and claim messages listed
	// wallets may send (see exitKinds), sorted by code_id.
	// ExitCodesSHA256 is the sha256 of one line per entry,
	// "<code_id> <checksum> <kind>\n", and ExitCodeCount the number of
	// entries; release builds need at least one. The rule matches the code
	// checksum; code_id is the Juno mainnet code id, for review.
	ExitCodes       []exitCode `json:"exit_codes"`
	ExitCodesSHA256 string     `json:"exit_codes_sha256"`
	ExitCodeCount   int        `json:"exit_code_count"`
	TestValues      bool       `json:"test_values"`
}

// exitCode is one entry of exit_codes: the code checksum (64 lower case hex
// characters, SHA-256 of the wasm code) and the kind of contract (a key of
// exitKinds).
type exitCode struct {
	CodeID   uint64 `json:"code_id"`
	Checksum string `json:"checksum"`
	Kind     string `json:"kind"`
}

// keySet returns a set of the given keys.
func keySet(keys ...string) map[string]bool {
	out := make(map[string]bool, len(keys))
	for _, k := range keys {
		out[k] = true
	}
	return out
}

// paramKeys and exitCodeKeys are the exact JSON keys of params and of an
// exit_codes entry (case sensitive): the json tags of their fields.
// TestJSONKeysMatchStructTags checks that the two lists match the tags.
var (
	paramKeys = keySet(
		"recovery_address", "fee_payers", "activation_height", "expiry_time",
		"activation_time_estimate", "unbonding_seconds", "estimate_ref_height", "estimate_ref_time",
		"list_sha256", "list_count", "exit_codes", "exit_codes_sha256", "exit_code_count", "test_values",
	)
	exitCodeKeys = keySet("code_id", "checksum", "kind")
)

// parseParams decodes params.json strictly: duplicate keys at any depth,
// unknown keys, keys in another case than the exact field names, values of
// the wrong type and trailing data are refused (encoding/json alone takes the
// last of duplicate keys, ignores unknown keys and matches keys case
// insensitively). A null value leaves the field at its zero value, which
// fails every later check that needs a value; for test_values it means false.
func parseParams(b []byte) (params, error) {
	var p params
	v, err := core.StrictJSON(b)
	if err != nil {
		return p, err
	}
	top, ok := v.(map[string]any)
	if !ok {
		return p, configErrorf("params must be a JSON object")
	}
	for _, k := range slices.Sorted(maps.Keys(top)) {
		if !paramKeys[k] {
			return p, configErrorf("unknown key %q", k)
		}
	}
	if codes, ok := top["exit_codes"].([]any); ok {
		for i, e := range codes {
			entry, ok := e.(map[string]any)
			if !ok {
				return p, configErrorf("exit_codes entry %d must be a JSON object", i)
			}
			for _, k := range slices.Sorted(maps.Keys(entry)) {
				if !exitCodeKeys[k] {
					return p, configErrorf("exit_codes entry %d: unknown key %q", i, k)
				}
			}
		}
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, err
	}
	return p, nil
}

// MustConfig parses and validates the embedded configuration and panics on
// any problem, so a misconfigured binary never starts. blocked holds the
// module account addresses keyed by bech32. No module account may be listed,
// be the recovery address or be a fee payer.
//
// It logs the values validators should check against the published release
// (activation height, expiry time, recovery address, fee payer count,
// list_count, list_sha256 and test or release mode).
func MustConfig(ac address.Codec, blocked map[string]bool, logger log.Logger) *core.Config {
	cfg, p, err := loadConfig(listedFile, paramsFile, ac, blocked, testBuild, ReleaseActivationHeight)
	if err != nil {
		panic("recovery lock config: " + err.Error())
	}
	mode := "release"
	if testBuild {
		mode = "test"
	}
	if logger != nil {
		start, expiry := cfg.Window()
		logger.Info("recovery lock config",
			"mode", mode,
			"activation_height", start,
			"expiry_time", expiry,
			"expiry_utc", time.Unix(expiry, 0).UTC().Format(time.RFC3339),
			"recovery_address", p.RecoveryAddress,
			"fee_payers", len(cfg.FeePayers()),
			"list_count", p.ListCount,
			"list_sha256", strings.ToLower(p.ListSHA256),
			"exit_code_count", cfg.ExitCodeCount(),
			"exit_codes_sha256", strings.ToLower(p.ExitCodesSHA256),
		)
	}
	return cfg
}

// loadConfig validates listed.txt and params.json. Release builds also
// require the activation height to equal planHeight, the height of the
// upgrade plan that contains the lock.
func loadConfig(listed, paramsJSON []byte, ac address.Codec, blocked map[string]bool, test bool, planHeight int64) (*core.Config, params, error) {
	cfg, p, err := parseConfig(listed, paramsJSON, ac, blocked, test)
	if err != nil {
		return nil, p, err
	}
	if !test && p.ActivationHeight != planHeight {
		return nil, p, configErrorf("activation_height %d must equal the upgrade plan height %d", p.ActivationHeight, planHeight)
	}
	return cfg, p, nil
}

// checkEstimate cross-checks the activation height against the activation
// time estimate (release builds).
func checkEstimate(p params) error {
	if p.EstimateRefHeight <= 0 || p.EstimateRefTime <= 0 {
		return configErrorf("estimate_ref_height and estimate_ref_time are required")
	}
	if p.ActivationHeight <= p.EstimateRefHeight {
		return configErrorf("activation_height %d must be above estimate_ref_height %d", p.ActivationHeight, p.EstimateRefHeight)
	}
	dh := p.ActivationHeight - p.EstimateRefHeight
	dt := p.ActivationTimeEstimate - p.EstimateRefTime
	// bounds keep the products below 2^63
	const limit = int64(1) << 40
	if dt <= 0 || dt >= limit || dh >= limit {
		return configErrorf("activation_time_estimate %d is not plausible after estimate_ref_time %d", p.ActivationTimeEstimate, p.EstimateRefTime)
	}
	if dt*1000 < MinMillisPerBlock*dh || dt*1000 > MaxMillisPerBlock*dh {
		return configErrorf("implied block time %d ms ((activation_time_estimate - estimate_ref_time) / (activation_height - estimate_ref_height)) is outside %d to %d ms",
			dt*1000/dh, MinMillisPerBlock, MaxMillisPerBlock)
	}
	return nil
}

// configError is a problem in the embedded configuration.
type configError string

func (e configError) Error() string { return string(e) }

func configErrorf(format string, a ...any) error {
	return configError(fmt.Sprintf(format, a...))
}

func parseConfig(listed, paramsJSON []byte, ac address.Codec, blocked map[string]bool, test bool) (*core.Config, params, error) {
	p, err := parseParams(paramsJSON)
	if err != nil {
		return nil, p, fmt.Errorf("params: %w", err)
	}
	cfg, err := build(listed, p, ac, blocked, test)
	return cfg, p, err
}

func build(listed []byte, p params, ac address.Codec, blocked map[string]bool, test bool) (*core.Config, error) {
	if !test {
		if p.TestValues {
			return nil, configErrorf("test values outside a recoverylock_test build")
		}
		if len(p.FeePayers) < MinReleaseFeePayers {
			return nil, configErrorf("release builds need at least %d fee payers, got %d", MinReleaseFeePayers, len(p.FeePayers))
		}
		if p.ActivationTimeEstimate <= 0 {
			return nil, configErrorf("activation_time_estimate is required")
		}
		if p.UnbondingSeconds < MinReleaseUnbondingSeconds {
			return nil, configErrorf("unbonding_seconds %d is below the mainnet unbonding time %d", p.UnbondingSeconds, MinReleaseUnbondingSeconds)
		}
		if p.UnbondingSeconds > 365*24*3600 {
			return nil, configErrorf("unbonding_seconds %d is not plausible", p.UnbondingSeconds)
		}
		if err := checkEstimate(p); err != nil {
			return nil, err
		}
		if minExpiry := p.ActivationTimeEstimate + 2*p.UnbondingSeconds + ExpiryMarginSeconds; p.ExpiryTime < minExpiry {
			return nil, configErrorf("expiry_time %d is earlier than activation estimate + 2 x unbonding + 7 days (%d)", p.ExpiryTime, minExpiry)
		}
	}
	known := knownTestAddresses()
	sum := sha256.Sum256(listed)
	if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, p.ListSHA256) {
		return nil, configErrorf("listed.txt sha256 %s does not match params %s", got, p.ListSHA256)
	}
	decode := func(what, s string) ([]byte, error) {
		b, err := ac.StringToBytes(s)
		if err != nil {
			return nil, fmt.Errorf("%s %q: %w", what, s, err)
		}
		if len(b) != core.AddrLen {
			return nil, configErrorf("%s %q has %d bytes, want %d", what, s, len(b), core.AddrLen)
		}
		if !test && known[string(b)] {
			return nil, configErrorf("%s %q is a known test address", what, s)
		}
		canon, err := ac.BytesToString(b)
		if err != nil {
			return nil, err
		}
		if _, isBlocked := blocked[canon]; isBlocked {
			return nil, configErrorf("%s %q is a module account or blocked address", what, s)
		}
		return b, nil
	}
	var list [][]byte
	seen := map[string]int{}
	for i, line := range strings.Split(string(listed), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		b, err := decode(fmt.Sprintf("list line %d", i+1), line)
		if err != nil {
			return nil, err
		}
		// Duplicates are compared as address bytes, so a second spelling of
		// the same address (for example upper case bech32) is caught too.
		if prev, dup := seen[string(b)]; dup {
			return nil, configErrorf("listed.txt line %d duplicates line %d", i+1, prev)
		}
		seen[string(b)] = i + 1
		list = append(list, b)
	}
	if len(list) != p.ListCount {
		return nil, configErrorf("listed.txt has %d addresses, params say %d", len(list), p.ListCount)
	}
	rec, err := decode("recovery address", p.RecoveryAddress)
	if err != nil {
		return nil, err
	}
	var payers [][]byte
	seenPayer := map[string]int{}
	for i, s := range p.FeePayers {
		b, err := decode(fmt.Sprintf("fee payer %d", i), s)
		if err != nil {
			return nil, err
		}
		// compared as address bytes, like listed lines, so the release
		// minimum counts distinct fee payers
		if prev, dup := seenPayer[string(b)]; dup {
			return nil, configErrorf("fee payer %d duplicates fee payer %d", i, prev)
		}
		seenPayer[string(b)] = i
		payers = append(payers, b)
	}
	cfg, err := core.NewConfig(list, rec, payers, p.ActivationHeight, p.ExpiryTime)
	if err != nil {
		return nil, err
	}
	if err := addExitCodes(cfg, p, test); err != nil {
		return nil, err
	}
	return cfg, nil
}

// exitCodesDigest is the sha256 of one line per exit_codes entry,
// "<code_id> <checksum> <kind>\n", in params order.
func exitCodesDigest(codes []exitCode) string {
	h := sha256.New()
	for _, e := range codes {
		_, _ = fmt.Fprintf(h, "%d %s %s\n", e.CodeID, e.Checksum, e.Kind)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// addExitCodes validates exit_codes against exit_code_count and
// exit_codes_sha256 and registers each checksum. Entries must be sorted by
// code_id without repeats, have a known kind and a checksum of 64 lower case
// hex characters, and no checksum may repeat. Release builds refuse an empty
// list.
func addExitCodes(cfg *core.Config, p params, test bool) error {
	if !test && len(p.ExitCodes) == 0 {
		return configErrorf("release builds need at least one exit code")
	}
	if len(p.ExitCodes) != p.ExitCodeCount {
		return configErrorf("exit_codes has %d entries, params say %d", len(p.ExitCodes), p.ExitCodeCount)
	}
	if got := exitCodesDigest(p.ExitCodes); !strings.EqualFold(got, p.ExitCodesSHA256) {
		return configErrorf("exit_codes sha256 %s does not match params %s", got, p.ExitCodesSHA256)
	}
	var prev uint64
	for i, e := range p.ExitCodes {
		if e.CodeID == 0 || e.CodeID <= prev {
			return configErrorf("exit code %d: code_id %d must be above the previous code_id %d", i, e.CodeID, prev)
		}
		prev = e.CodeID
		if _, ok := exitKinds[e.Kind]; !ok {
			return configErrorf("exit code %d: unknown kind %q", i, e.Kind)
		}
		sum, err := hex.DecodeString(e.Checksum)
		if err != nil || len(sum) != core.ChecksumLen || e.Checksum != strings.ToLower(e.Checksum) {
			return configErrorf("exit code %d: checksum must be 64 lower case hex characters", i)
		}
		if err := cfg.AddExitCode(sum, e.Kind); err != nil {
			return configErrorf("exit code %d: %v", i, err)
		}
	}
	return nil
}
