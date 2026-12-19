// Package emergency holds the coordinated-restart fix for the juno-1 halt at
// height 44865567 (2026-12-18).
//
// The halt was caused by a set of malicious contracts that crash the node
// process inside wasmvm. The trigger tx is in block 44865567, so nodes crash
// while executing that block.
//
// The fix has two parts, both consensus-breaking and both gated on chain-id
// juno-1 and height >= HaltHeight, so replay of earlier blocks is unchanged:
//
//  1. WrapWasmEngine refuses to run any entry point (instantiate, execute,
//     query, migrate, sudo, reply, IBC) of the malicious code checksums. The
//     call fails in Go before reaching the VM, so the trigger tx fails
//     deterministically instead of crashing the node.
//  2. ApplyForkLogic, run once in PreBlock of HaltHeight, sets the wasm params
//     so code upload is allowed to nobody and new codes default to
//     instantiate-by-nobody (governance can still do both), and sets the
//     instantiate permission of the malicious code IDs to nobody.
package emergency

import (
	"encoding/hex"
	"errors"
	"fmt"
)

const (
	// MainnetChainID is the only chain this fix applies to.
	MainnetChainID = "juno-1"

	// HaltHeight is the height whose execution crashed every node. The fork
	// logic runs in PreBlock of this height and the engine block applies from
	// this height on.
	HaltHeight int64 = 44865567
)

// blockedChecksums are the code hashes uploaded by
// juno1ehkynqdj9l0nrjmuem6rtwsluqned6g0ywzk6y between heights 44865522 and
// 44865563. None of them was executed successfully at or after HaltHeight.
var blockedChecksums = map[string]string{
	"75a07216077a000c2892f0dbbf119254858d2bc7b9ed450d0eea55ab11737b88": "code 5172, 5176",
	"f7121e53aa36f0fff68d43ef44d0e0162650b12b510d7b8a46d0d76d2d0ac59a": "code 5173, 5177",
	"5e00f3bacc4f04ddc5caf623f450f65eefdaa41eb25e0e267fbae9f47efce992": "code 5174, 5178",
	"1758483b202e9ee94048833143935faca9dc362fadf327b89069e3b15332f971": "code 5175, 5179",
	"384025790c98908de24912f220202b3d2af43c0841031e4ce63d86109868ee4c": "code 5180",
	"08fda7536abcb652210878045e41eb5c52749ad669e86e63c377fe795b91e162": "code 5181",
}

// ErrBlockedCode is returned by the engine for a blocked checksum. Its text
// never reaches consensus data: wasmd wraps it in ErrVMError for txs and
// redacts it for sub-queries.
var ErrBlockedCode = errors.New("wasm code blocked by emergency fix for juno-1 halt at height 44865567")

// IsBlocked reports whether the code with the given checksum must not run in
// a block with the given chain-id and height.
func IsBlocked(chainID string, height int64, checksum []byte) bool {
	if chainID != MainnetChainID || height < HaltHeight {
		return false
	}
	_, found := blockedChecksums[hex.EncodeToString(checksum)]
	return found
}

func blockedErr(checksum []byte) error {
	return fmt.Errorf("%w: %s", ErrBlockedCode, hex.EncodeToString(checksum))
}
