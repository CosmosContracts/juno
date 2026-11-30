package recoverylock

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/log"

	"github.com/cosmos/cosmos-sdk/codec/address"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
)

var ac = address.NewBech32Codec("juno")

// TestJSONKeysMatchStructTags checks that paramKeys and exitCodeKeys hold
// exactly the json tags of params and exitCode.
func TestJSONKeysMatchStructTags(t *testing.T) {
	for _, tc := range []struct {
		name string
		v    any
		keys map[string]bool
	}{
		{"params", params{}, paramKeys},
		{"exitCode", exitCode{}, exitCodeKeys},
	} {
		tags := map[string]bool{}
		typ := reflect.TypeOf(tc.v)
		for i := 0; i < typ.NumField(); i++ {
			tags[strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]] = true
		}
		require.Equal(t, tags, tc.keys, tc.name)
	}
}

// TestEmbeddedConfig starts the lock from the embedded release manifest in
// both builds and checks the values validators compare with the release.
func TestEmbeddedConfig(t *testing.T) {
	mode := "mode=release"
	if testBuild {
		mode = "mode=test"
	}
	var buf bytes.Buffer
	cfg := MustConfig(ac, nil, log.NewLogger(&buf, log.ColorOption(false)))
	for _, want := range []string{
		"recovery lock config", mode, "activation_height=44510000", "expiry_time=1804636800",
		"expiry_utc=2027-03-10T00:00:00Z", "recovery_address=juno1ng0kmvd2rz7mzh9x6227n8mqc43whn587pkxgw",
		"fee_payers=2", "list_count=2860", "list_sha256=8402656701607d8233415dd4f328da095b473a841d509c3eb4b017e276d2926b",
		"exit_code_count=" + releaseExitCount, "exit_codes_sha256=" + releaseExitHash,
	} {
		require.Contains(t, buf.String(), want)
	}
	require.Len(t, cfg.Listed(), 2860)
	require.Len(t, cfg.FeePayers(), 2)
}

func TestEmptyEmbeddedConfig(t *testing.T) {
	listed, params := listedFile, paramsFile
	defer func() { listedFile, paramsFile = listed, params }()
	for _, tc := range []struct {
		name           string
		listed, params []byte
	}{
		{"both empty", nil, nil},
		{"list empty", nil, params},
		{"params empty", listed, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listedFile, paramsFile = tc.listed, tc.params
			require.Panics(t, func() { MustConfig(ac, nil, nil) })
		})
	}
}

func TestRecoveryLockManifest(t *testing.T) {
	listed, err := ac.BytesToString(bytes.Repeat([]byte{1}, 20))
	require.NoError(t, err)
	recovery, err := ac.BytesToString(bytes.Repeat([]byte{2}, 20))
	require.NoError(t, err)
	payer, err := ac.BytesToString(bytes.Repeat([]byte{3}, 20))
	require.NoError(t, err)
	list := []byte(listed + "\n")
	p := params{
		RecoveryAddress: recovery, FeePayers: []string{payer},
		ActivationHeight: 100, ExpiryTime: 1006 + 63*24*3600,
		ListCount: 1, ListSHA256: fmt.Sprintf("%x", sha256.Sum256(list)),
		ExitCodesSHA256: exitCodesDigest(nil),
		TestValues:      true,
	}
	cfg, err := build(list, p, ac, nil, true)
	require.NoError(t, err)
	require.True(t, cfg.Active(p.ActivationHeight, p.ExpiryTime-1))
	require.False(t, cfg.Active(p.ActivationHeight, p.ExpiryTime))
	require.False(t, cfg.Active(p.ActivationHeight-1, p.ExpiryTime-1))

	for _, tc := range []struct {
		name string
		edit func(*params)
	}{
		{"count", func(p *params) { p.ListCount++ }},
		{"digest", func(p *params) { p.ListSHA256 = "" }},
		{"listed recovery", func(p *params) { p.RecoveryAddress = listed }},
		{"listed payer", func(p *params) { p.FeePayers = []string{listed} }},
		{"payer is recovery", func(p *params) { p.FeePayers = []string{recovery} }},
		{"duplicate payer", func(p *params) { p.FeePayers = []string{payer, payer} }},
		{"exit count", func(p *params) { p.ExitCodeCount++ }},
		{"exit digest", func(p *params) { p.ExitCodesSHA256 = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := p
			tc.edit(&bad)
			_, err := build(list, bad, ac, nil, true)
			require.Error(t, err)
		})
	}
	_, err = build(list, p, ac, nil, false)
	require.ErrorContains(t, err, "test values outside a recoverylock_test build")
	_, err = build(list, p, ac, map[string]bool{payer: true}, true)
	require.ErrorContains(t, err, "module account")
}

func randAddr(t *testing.T) string {
	t.Helper()
	s, err := ac.BytesToString(secp256k1.GenPrivKey().PubKey().Address())
	require.NoError(t, err)
	return s
}

func seedAddr(t *testing.T, seed string) string {
	t.Helper()
	h := sha256.Sum256([]byte(seed))
	s, err := ac.BytesToString((&secp256k1.PrivKey{Key: h[:]}).PubKey().Address())
	require.NoError(t, err)
	return s
}

func listOf(addrs ...string) string { return "# list\n" + strings.Join(addrs, "\n") + "\n" }

// releaseParams returns a valid release configuration for list: reference
// block 100000 heights before activation at 2.6 s per block, two fresh fee
// payers, the minimum expiry.
func releaseParams(t *testing.T, list string) params {
	t.Helper()
	sum := sha256.Sum256([]byte(list))
	n := 0
	for _, l := range strings.Split(list, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			n++
		}
	}
	return params{
		RecoveryAddress: randAddr(t), FeePayers: []string{randAddr(t), randAddr(t)},
		ActivationHeight: 44_300_000, EstimateRefHeight: 44_200_000,
		ActivationTimeEstimate: 1_800_000_000, EstimateRefTime: 1_800_000_000 - 260_000,
		UnbondingSeconds: MinReleaseUnbondingSeconds,
		ExpiryTime:       1_800_000_000 + 2*MinReleaseUnbondingSeconds + ExpiryMarginSeconds,
		ListSHA256:       hex.EncodeToString(sum[:]), ListCount: n,
		ExitCodes:       testExitCodes(),
		ExitCodesSHA256: exitCodesDigest(testExitCodes()),
		ExitCodeCount:   len(testExitCodes()),
	}
}

// testExitCodes returns two valid exit_codes entries.
func testExitCodes() []exitCode {
	return []exitCode{
		{CodeID: 430, Checksum: "264faed30db4e8bd4ea76cbb3ef6c20a64b46d57b798f948eeb9a2eb88f5912a", Kind: "cw20-stake"},
		{CodeID: 2291, Checksum: "1978053dae68c037d98a2d60e5abd463a7330e0408d8b36c3e9f545701958a15", Kind: "wyndex-stake"},
	}
}

// withExits sets exit_codes and a matching count and digest.
func withExits(p *params, codes []exitCode) {
	p.ExitCodes = codes
	p.ExitCodeCount = len(codes)
	p.ExitCodesSHA256 = exitCodesDigest(codes)
}

func encode(t *testing.T, p params) []byte {
	t.Helper()
	b, err := json.Marshal(p)
	require.NoError(t, err)
	return b
}

func TestReleaseManifest(t *testing.T) {
	a, b := randAddr(t), randAddr(t)
	list := listOf(a, b)
	good := releaseParams(t, list)

	cfg, p, err := loadConfig([]byte(list), encode(t, good), ac, nil, false, good.ActivationHeight)
	require.NoError(t, err)
	require.Len(t, cfg.Listed(), 2)
	require.Len(t, cfg.FeePayers(), 2)
	require.Equal(t, good, p)
	start, expiry := cfg.Window()
	require.Equal(t, good.ActivationHeight, start)
	require.Equal(t, good.ExpiryTime, expiry)

	// a test build accepts release values
	_, _, err = loadConfig([]byte(list), encode(t, good), ac, nil, true, 0)
	require.NoError(t, err)

	for _, tc := range []struct {
		name, want string
		edit       func(*params)
	}{
		{"test values", "test values outside", func(p *params) { p.TestValues = true }},
		{"one fee payer", "at least 2 fee payers", func(p *params) { p.FeePayers = p.FeePayers[:1] }},
		{"no fee payer", "at least 2 fee payers", func(p *params) { p.FeePayers = nil }},
		{"duplicate fee payer", "duplicates fee payer", func(p *params) { p.FeePayers[1] = p.FeePayers[0] }},
		{"count", "params say 3", func(p *params) { p.ListCount = 3 }},
		{"hash", "does not match params", func(p *params) { p.ListSHA256 = strings.Repeat("0", 64) }},
		{"listed recovery", "", func(p *params) { p.RecoveryAddress = a }},
		{"listed fee payer", "", func(p *params) { p.FeePayers[0] = b }},
		{"fee payer is recovery", "", func(p *params) { p.FeePayers[1] = p.RecoveryAddress }},
		{"test recovery", "known test address", func(p *params) { p.RecoveryAddress = seedAddr(t, "recoverylock-test-recovery") }},
		{"test fee payer", "known test address", func(p *params) { p.FeePayers[0] = seedAddr(t, "recoverylock-test-fee-payer-0") }},
		{"expiry one second short", "earlier than activation estimate", func(p *params) { p.ExpiryTime-- }},
		{"unbonding below mainnet", "below the mainnet unbonding time", func(p *params) { p.UnbondingSeconds-- }},
		{"unbonding implausible", "not plausible", func(p *params) { p.UnbondingSeconds = 366 * 24 * 3600 }},
		{"no activation estimate", "activation_time_estimate is required", func(p *params) { p.ActivationTimeEstimate = 0 }},
		{"no reference block", "required", func(p *params) { p.EstimateRefHeight = 0 }},
		{"no reference time", "required", func(p *params) { p.EstimateRefTime = 0 }},
		{"activation at reference", "must be above estimate_ref_height", func(p *params) { p.ActivationHeight = p.EstimateRefHeight }},
		{"estimate before reference", "not plausible", func(p *params) { p.EstimateRefTime = p.ActivationTimeEstimate }},
		{"blocks too fast", "outside 1000 to 6000 ms", func(p *params) { p.EstimateRefHeight = p.ActivationHeight - 260_001 }},
		{"blocks too slow", "outside 1000 to 6000 ms", func(p *params) { p.EstimateRefTime = p.ActivationTimeEstimate - 600_001 }},
		{"height a digit too many", "outside 1000 to 6000 ms", func(p *params) { p.ActivationHeight *= 10 }},
		{"time in milliseconds", "", func(p *params) {
			p.ActivationTimeEstimate *= 1000
			p.ExpiryTime = p.ActivationTimeEstimate + 2*p.UnbondingSeconds + ExpiryMarginSeconds
		}},
		{"no exit codes", "at least one exit code", func(p *params) { withExits(p, nil) }},
		{"exit count", "params say 3", func(p *params) { p.ExitCodeCount = 3 }},
		{"exit hash", "exit_codes sha256", func(p *params) { p.ExitCodesSHA256 = strings.Repeat("0", 64) }},
		{"exit entry changed", "exit_codes sha256", func(p *params) { p.ExitCodes[0].Kind = "dao-voting-token-staked" }},
		{"exit codes unsorted", "must be above the previous", func(p *params) {
			c := testExitCodes()
			withExits(p, []exitCode{c[1], c[0]})
		}},
		{"exit code repeated", "must be above the previous", func(p *params) {
			c := testExitCodes()
			c[1].CodeID = c[0].CodeID
			withExits(p, c)
		}},
		{"exit code id zero", "must be above the previous", func(p *params) {
			c := testExitCodes()
			c[0].CodeID = 0
			withExits(p, c)
		}},
		{"exit unknown kind", "unknown kind", func(p *params) {
			c := testExitCodes()
			c[0].Kind = "cw20-base"
			withExits(p, c)
		}},
		{"exit checksum upper case", "64 lower case hex", func(p *params) {
			c := testExitCodes()
			c[0].Checksum = strings.ToUpper(c[0].Checksum)
			withExits(p, c)
		}},
		{"exit checksum short", "64 lower case hex", func(p *params) {
			c := testExitCodes()
			c[0].Checksum = c[0].Checksum[:62]
			withExits(p, c)
		}},
		{"exit checksum not hex", "64 lower case hex", func(p *params) {
			c := testExitCodes()
			c[0].Checksum = "zz" + c[0].Checksum[2:]
			withExits(p, c)
		}},
		{"exit checksum repeated", "duplicate code checksum", func(p *params) {
			c := testExitCodes()
			c[1].Checksum = c[0].Checksum
			withExits(p, c)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := good
			bad.FeePayers = append([]string(nil), good.FeePayers...)
			bad.ExitCodes = append([]exitCode(nil), good.ExitCodes...)
			tc.edit(&bad)
			_, _, err := loadConfig([]byte(list), encode(t, bad), ac, nil, false, bad.ActivationHeight)
			require.Error(t, err)
			require.ErrorContains(t, err, tc.want)
		})
	}

	t.Run("test build without exit codes", func(t *testing.T) {
		p := good
		withExits(&p, nil)
		cfg, _, err := loadConfig([]byte(list), encode(t, p), ac, nil, true, 0)
		require.NoError(t, err)
		require.Zero(t, cfg.ExitCodeCount())
	})
	t.Run("exit codes registered", func(t *testing.T) {
		for _, e := range testExitCodes() {
			sum, err := hex.DecodeString(e.Checksum)
			require.NoError(t, err)
			kind, ok := cfg.ExitKind(sum)
			require.True(t, ok)
			require.Equal(t, e.Kind, kind)
		}
		_, ok := cfg.ExitKind(make([]byte, 32))
		require.False(t, ok)
	})
	for _, tc := range []struct{ name, from, to, want string }{
		{"exit entry unknown key", `"kind":"cw20-stake"`, `"kind":"cw20-stake","extra":1`, "unknown key"},
		{"exit entry key case", `"kind":"cw20-stake"`, `"Kind":"cw20-stake"`, "unknown key"},
		{"exit entry duplicate key", `"kind":"cw20-stake"`, `"kind":"cw20-stake","kind":"cw20-stake"`, "duplicate"},
		{"exit entry not an object", `[{"code_id":430`, `[1,{"code_id":430`, "must be a JSON object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := string(encode(t, good))
			edited := strings.Replace(raw, tc.from, tc.to, 1)
			require.NotEqual(t, raw, edited)
			_, _, err := loadConfig([]byte(list), []byte(edited), ac, nil, false, good.ActivationHeight)
			require.ErrorContains(t, err, tc.want)
		})
	}

	t.Run("listed test address", func(t *testing.T) {
		bad := listOf(a, seedAddr(t, "recoverylock-test-listed-0"))
		_, _, err := loadConfig([]byte(bad), encode(t, releaseParams(t, bad)), ac, nil, false, good.ActivationHeight)
		require.ErrorContains(t, err, "known test address")
	})
	t.Run("module account", func(t *testing.T) {
		_, _, err := loadConfig([]byte(list), encode(t, good), ac, map[string]bool{good.FeePayers[1]: true}, false, good.ActivationHeight)
		require.ErrorContains(t, err, "module account")
	})
	t.Run("plan height differs", func(t *testing.T) {
		_, _, err := loadConfig([]byte(list), encode(t, good), ac, nil, false, good.ActivationHeight+1)
		require.ErrorContains(t, err, "must equal the upgrade plan height")
	})
	t.Run("placeholder plan height", func(t *testing.T) {
		_, _, err := loadConfig([]byte(list), encode(t, good), ac, nil, false, ReleaseActivationHeight)
		require.ErrorContains(t, err, "must equal the upgrade plan height")
	})
	for _, mode := range []bool{false, true} {
		t.Run(fmt.Sprintf("empty manifest test=%v", mode), func(t *testing.T) {
			_, _, err := loadConfig(nil, nil, ac, nil, mode, good.ActivationHeight)
			require.Error(t, err)
		})
		t.Run(fmt.Sprintf("empty params test=%v", mode), func(t *testing.T) {
			_, _, err := loadConfig([]byte(list), nil, ac, nil, mode, good.ActivationHeight)
			require.Error(t, err)
		})
		t.Run(fmt.Sprintf("empty list test=%v", mode), func(t *testing.T) {
			_, _, err := loadConfig(nil, encode(t, good), ac, nil, mode, good.ActivationHeight)
			require.Error(t, err)
		})
		t.Run(fmt.Sprintf("partial list test=%v", mode), func(t *testing.T) {
			_, _, err := loadConfig([]byte(listOf(a)), encode(t, good), ac, nil, mode, good.ActivationHeight)
			require.Error(t, err)
		})
	}
}

// The release exit_codes: Juno mainnet code id to "<checksum> <kind>". Each
// checksum equals the sha256 of the code downloaded from a Juno node and of
// the release artifact, or the optimizer rebuild, of the tagged source named
// in the comment.
var releaseExitCodes = map[uint64]string{
	430:  "264faed30db4e8bd4ea76cbb3ef6c20a64b46d57b798f948eeb9a2eb88f5912a cw20-stake",                  // dao-contracts v1.0.0 cw20_stake.wasm
	1355: "9dfbc7104ac69c1ea63ec9767047c567497a21cecda45b2f47d7fbd916a987a1 wynd-stake",                  // wynddao v1.2.1 wynd_stake.wasm (workspace-optimizer 0.12.9 rebuild)
	1416: "ceefb3adaa44947edf716e622deb159f3501da19622711d5d408c4f42b1ee0af cw20-stake-external-rewards", // dao-contracts v1.0.0 stake_cw20_external_rewards.wasm
	2291: "1978053dae68c037d98a2d60e5abd463a7330e0408d8b36c3e9f545701958a15 wyndex-stake",                // WYNDex v2.0.0 wyndex_stake.wasm
	2444: "8348cb9e063586b5747091507db9fa2e9b5fc3c19527d2d460df2f874bcf8906 cw20-stake",                  // dao-contracts v2.1.0 cw20_stake.wasm
	2465: "fdcf5e9c5e1bac3cadcce13072142293d76a72d7da4a35410971e740e11dcbb4 dao-voting-cw721-staked",     // dao-contracts v2.1.0 dao_voting_cw721_staked.wasm
	4056: "81b37f9db40001ecc849f74bf9a2070c18cab36c926cbed30c013060c5b6f00a dao-voting-cw721-staked",     // dao-contracts v2.4.0 dao_voting_cw721_staked.wasm
	4057: "564c00eecf519632635d3f4ed777ec4425ee102c6c9bb5fa08d8a113eaa92ecf dao-voting-token-staked",     // dao-contracts v2.4.0 dao_voting_token_staked.wasm
	4879: "a0c2ddd47ce95ba97f5f1e020ec69cd50230b67c0eac0499ea181c8e5daa313b dao-voting-token-staked",     // dao-contracts v2.7.0 dao_voting_token_staked-default.wasm
}

const (
	releaseExitCount = "9"
	releaseExitHash  = "565a7f62d3499de24f69f2a6225d551c6ca05caad57b13b957565ae7b7e1f867"
)

// TestReleaseManifestRealList checks the embedded release manifest under the
// release rules: the confirmed list, recovery address and both fee payers,
// the activation height equal to the v32 plan height, and the expiry margin.
// Edited copies of the manifest are refused.
func TestReleaseManifestRealList(t *testing.T) {
	list := listedFile
	const (
		recovery = "juno1ng0kmvd2rz7mzh9x6227n8mqc43whn587pkxgw"
		payer1   = "juno1mhwea2pnk7td6pt44fwl2r8vx4nhm2dchryru8"
		payer2   = "juno1m0rl5rjq8djmzm9heqzhwlxd8l7aj4v36j4r2a"
		listHash = "8402656701607d8233415dd4f328da095b473a841d509c3eb4b017e276d2926b"
	)
	exitCount, err := strconv.Atoi(releaseExitCount)
	require.NoError(t, err)
	manifest := string(paramsFile)
	require.Equal(t, int64(44510000), ReleaseActivationHeight)
	sum := sha256.Sum256(list)
	require.Equal(t, listHash, hex.EncodeToString(sum[:]))
	cfg, p, err := loadConfig(list, []byte(manifest), ac, nil, false, ReleaseActivationHeight)
	require.NoError(t, err)
	require.Len(t, cfg.Listed(), 2860)
	require.Equal(t, releaseExitHash, p.ExitCodesSHA256)
	require.Len(t, p.ExitCodes, exitCount)
	require.Equal(t, exitCount, cfg.ExitCodeCount())
	for _, e := range p.ExitCodes {
		sum, err := hex.DecodeString(e.Checksum)
		require.NoError(t, err)
		kind, ok := cfg.ExitKind(sum)
		require.True(t, ok)
		require.Equal(t, releaseExitCodes[e.CodeID], e.Checksum+" "+kind)
	}
	require.Len(t, releaseExitCodes, exitCount)
	require.Len(t, cfg.FeePayers(), 2)
	for _, s := range []string{payer1, payer2} {
		b, err := ac.StringToBytes(s)
		require.NoError(t, err)
		require.True(t, cfg.IsFeePayer(b))
		require.False(t, cfg.IsListed(b))
	}
	rec, err := ac.StringToBytes(recovery)
	require.NoError(t, err)
	require.True(t, cfg.IsRecovery(rec))
	require.False(t, cfg.IsListed(rec))
	require.Equal(t, 2860, p.ListCount)
	require.False(t, p.TestValues)
	start, expiry := cfg.Window()
	require.Equal(t, ReleaseActivationHeight, start)
	require.Equal(t, int64(1804636800), expiry)

	for _, tc := range []struct {
		name string
		edit func(string) string
	}{
		{"test labelled", func(s string) string { return strings.Replace(s, `"test_values": false`, `"test_values": true`, 1) }},
		{"one fee payer", func(s string) string { return strings.Replace(s, "\",\n  \""+payer2+"\"", "\"", 1) }},
		{"wrong count", func(s string) string { return strings.Replace(s, `"list_count": 2860`, `"list_count": 2859`, 1) }},
		{"wrong hash", func(s string) string { return strings.Replace(s, listHash, strings.Repeat("0", 64), 1) }},
		{"short expiry", func(s string) string { return strings.Replace(s, "1804636800", "1802138399", 1) }},
		{"other activation height", func(s string) string {
			return strings.Replace(s, `"activation_height": 44510000`, `"activation_height": 44520000`, 1)
		}},
		{"changed exit checksum", func(s string) string {
			return strings.Replace(s, releaseExitCodes[430][:64], strings.Repeat("0", 64), 1)
		}},
		{"changed exit kind", func(s string) string {
			return strings.Replace(s, `"kind": "wyndex-stake"`, `"kind": "cw20-stake"`, 1)
		}},
		{"wrong exit count", func(s string) string {
			return strings.Replace(s, `"exit_code_count": `+releaseExitCount, `"exit_code_count": 1`, 1)
		}},
		{"wrong exit hash", func(s string) string { return strings.Replace(s, releaseExitHash, strings.Repeat("0", 64), 1) }},
		{"empty exit list", func(s string) string {
			start := strings.Index(s, `"exit_codes": [`)
			end := strings.Index(s, `"exit_codes_sha256"`)
			return s[:start] + `"exit_codes": [],` + "\n " + s[end:]
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			edited := tc.edit(manifest)
			require.NotEqual(t, manifest, edited)
			_, _, err := loadConfig(list, []byte(edited), ac, nil, false, ReleaseActivationHeight)
			require.Error(t, err)
		})
	}
	_, _, err = loadConfig(list[:len(list)/2], []byte(manifest), ac, nil, false, ReleaseActivationHeight)
	require.Error(t, err)
	_, _, err = loadConfig(list, []byte(manifest), ac, nil, false, ReleaseActivationHeight+10000)
	require.ErrorContains(t, err, "must equal the upgrade plan height")
}
