package emergency

import (
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	wasmvm "github.com/CosmWasm/wasmvm/v3"
	wasmvmtypes "github.com/CosmWasm/wasmvm/v3/types"
)

// WrapWasmEngine decorates the wasm engine so that no entry point of a blocked
// checksum runs from HaltHeight on. Pass it to wasmkeeper.WithWasmEngineDecorator.
func WrapWasmEngine(inner wasmtypes.WasmEngine) wasmtypes.WasmEngine {
	return &blockingEngine{WasmEngine: inner}
}

// blockingEngine overrides every method that runs contract code. The methods
// it does not override (StoreCode, GetCode, Pin, metrics...) never run
// contract code and pass through unchanged.
type blockingEngine struct {
	wasmtypes.WasmEngine
}

var _ wasmtypes.WasmEngine = (*blockingEngine)(nil)

func check(checksum wasmvm.Checksum, env wasmvmtypes.Env) error {
	if IsBlocked(env.Block.ChainID, int64(env.Block.Height), checksum) {
		return blockedErr(checksum)
	}
	return nil
}

func (e *blockingEngine) Instantiate(checksum wasmvm.Checksum, env wasmvmtypes.Env, info wasmvmtypes.MessageInfo, initMsg []byte, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.ContractResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.Instantiate(checksum, env, info, initMsg, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) Execute(checksum wasmvm.Checksum, env wasmvmtypes.Env, info wasmvmtypes.MessageInfo, executeMsg []byte, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.ContractResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.Execute(checksum, env, info, executeMsg, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) Query(checksum wasmvm.Checksum, env wasmvmtypes.Env, queryMsg []byte, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.QueryResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.Query(checksum, env, queryMsg, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) Migrate(checksum wasmvm.Checksum, env wasmvmtypes.Env, migrateMsg []byte, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.ContractResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.Migrate(checksum, env, migrateMsg, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) MigrateWithInfo(checksum wasmvm.Checksum, env wasmvmtypes.Env, migrateMsg []byte, migrateInfo wasmvmtypes.MigrateInfo, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.ContractResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.MigrateWithInfo(checksum, env, migrateMsg, migrateInfo, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) Sudo(checksum wasmvm.Checksum, env wasmvmtypes.Env, sudoMsg []byte, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.ContractResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.Sudo(checksum, env, sudoMsg, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) Reply(checksum wasmvm.Checksum, env wasmvmtypes.Env, reply wasmvmtypes.Reply, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.ContractResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.Reply(checksum, env, reply, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) IBCChannelOpen(checksum wasmvm.Checksum, env wasmvmtypes.Env, msg wasmvmtypes.IBCChannelOpenMsg, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.IBCChannelOpenResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.IBCChannelOpen(checksum, env, msg, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) IBCChannelConnect(checksum wasmvm.Checksum, env wasmvmtypes.Env, msg wasmvmtypes.IBCChannelConnectMsg, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.IBCBasicResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.IBCChannelConnect(checksum, env, msg, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) IBCChannelClose(checksum wasmvm.Checksum, env wasmvmtypes.Env, msg wasmvmtypes.IBCChannelCloseMsg, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.IBCBasicResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.IBCChannelClose(checksum, env, msg, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) IBCPacketReceive(checksum wasmvm.Checksum, env wasmvmtypes.Env, msg wasmvmtypes.IBCPacketReceiveMsg, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.IBCReceiveResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.IBCPacketReceive(checksum, env, msg, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) IBCPacketAck(checksum wasmvm.Checksum, env wasmvmtypes.Env, msg wasmvmtypes.IBCPacketAckMsg, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.IBCBasicResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.IBCPacketAck(checksum, env, msg, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) IBCPacketTimeout(checksum wasmvm.Checksum, env wasmvmtypes.Env, msg wasmvmtypes.IBCPacketTimeoutMsg, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.IBCBasicResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.IBCPacketTimeout(checksum, env, msg, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) IBCSourceCallback(checksum wasmvm.Checksum, env wasmvmtypes.Env, msg wasmvmtypes.IBCSourceCallbackMsg, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.IBCBasicResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.IBCSourceCallback(checksum, env, msg, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) IBCDestinationCallback(checksum wasmvm.Checksum, env wasmvmtypes.Env, msg wasmvmtypes.IBCDestinationCallbackMsg, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.IBCBasicResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.IBCDestinationCallback(checksum, env, msg, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) IBC2PacketAck(checksum wasmvm.Checksum, env wasmvmtypes.Env, payload wasmvmtypes.IBC2AcknowledgeMsg, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.IBCBasicResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.IBC2PacketAck(checksum, env, payload, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) IBC2PacketReceive(checksum wasmvm.Checksum, env wasmvmtypes.Env, payload wasmvmtypes.IBC2PacketReceiveMsg, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.IBCReceiveResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.IBC2PacketReceive(checksum, env, payload, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) IBC2PacketTimeout(checksum wasmvm.Checksum, env wasmvmtypes.Env, packet wasmvmtypes.IBC2PacketTimeoutMsg, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.IBCBasicResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.IBC2PacketTimeout(checksum, env, packet, store, goapi, querier, gasMeter, gasLimit, deserCost)
}

func (e *blockingEngine) IBC2PacketSend(checksum wasmvm.Checksum, env wasmvmtypes.Env, packet wasmvmtypes.IBC2PacketSendMsg, store wasmvm.KVStore, goapi wasmvm.GoAPI, querier wasmvm.Querier, gasMeter wasmvm.GasMeter, gasLimit uint64, deserCost wasmvmtypes.UFraction) (*wasmvmtypes.IBCBasicResult, uint64, error) {
	if err := check(checksum, env); err != nil {
		return nil, 0, err
	}
	return e.WasmEngine.IBC2PacketSend(checksum, env, packet, store, goapi, querier, gasMeter, gasLimit, deserCost)
}
