package recoverylock

import _ "embed"

// The configuration is compiled in from listed.txt (one bech32 address per
// line) and params.json. The committed values are the release values: the
// listed wallets, recovery address, fee payers, activation height (the v32
// plan height, equal to ReleaseActivationHeight), activation time estimate,
// estimate reference block, unbonding period, expiry time, list hash and list
// count (test_values: false). Builds without -tags recoverylock_test refuse
// test values, the known test addresses and a manifest that fails the release
// checks.

//go:embed listed.txt
var listedFile []byte

//go:embed params.json
var paramsFile []byte
