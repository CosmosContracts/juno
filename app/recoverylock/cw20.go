package recoverylock

import (
	"encoding/json"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// cw20Spends lists the cw20 messages that spend an allowance of "owner" and
// the field that names where the tokens go. burn_from has no destination.
var cw20Spends = []struct{ action, destination string }{
	{"transfer_from", "recipient"},
	{"send_from", "contract"},
	{"burn_from", ""},
}

// checkCW20Allowance refuses a contract execute, by any sender, that spends a
// cw20 allowance of a listed owner, unless it moves the tokens to the
// recovery address (transfer_from with that recipient, send_from with that
// contract). Allowances given before activation stay in contract storage, so
// the spender, not the listed wallet, signs these messages.
// The match is deliberately loose (top-level key and "owner" only, any other
// fields and values) so that no variant a cw20 contract accepts slips past.
// Anything that is not a JSON object with one of these keys holding an object
// whose "owner" is a listed address is left alone.
func (l *Lock) checkCW20Allowance(msg sdk.Msg) error {
	execute, ok := msg.(*wasmtypes.MsgExecuteContract)
	if !ok {
		return nil
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(execute.Msg, &top) != nil {
		return nil
	}
	for _, spend := range cw20Spends {
		raw, ok := top[spend.action]
		if !ok {
			continue
		}
		var body map[string]json.RawMessage
		if json.Unmarshal(raw, &body) != nil {
			continue
		}
		if !l.listedField(body, "owner") {
			continue
		}
		if spend.destination != "" && l.recoveryField(body, spend.destination) {
			continue
		}
		return lockedf("cw20 %s of a listed owner may only move tokens to the recovery address", spend.action)
	}
	return nil
}

// listedField reports whether body[key] is a string holding a listed address.
func (l *Lock) listedField(body map[string]json.RawMessage, key string) bool {
	addr, ok := l.addressField(body, key)
	return ok && l.Cfg.IsListed(addr)
}

// recoveryField reports whether body[key] is a string holding the recovery
// address.
func (l *Lock) recoveryField(body map[string]json.RawMessage, key string) bool {
	addr, ok := l.addressField(body, key)
	return ok && l.Cfg.IsRecovery(addr)
}

func (l *Lock) addressField(body map[string]json.RawMessage, key string) ([]byte, bool) {
	var s string
	if json.Unmarshal(body[key], &s) != nil {
		return nil, false
	}
	addr, err := l.AddrBytes(s)
	return addr, err == nil
}
