package ccip

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/gagliardetto/solana-go"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/ccip_offramp"
)

// FindExecuteV2Instructions returns the indices of the execute_v2 instructions, in tx order.
// An index also identifies the inner-instruction group in the tx meta.
func FindExecuteV2Instructions(tx *solana.Transaction, offrampProgramID solana.PublicKey) []int {
	discLen := len(ccip_offramp.Instruction_ExecuteV2)
	var indices []int
	for i := range tx.Message.Instructions {
		ix := &tx.Message.Instructions[i]
		progIdx := int(ix.ProgramIDIndex)
		if progIdx >= len(tx.Message.AccountKeys) {
			continue
		}
		if !tx.Message.AccountKeys[progIdx].Equals(offrampProgramID) {
			continue
		}
		if len(ix.Data) < discLen {
			continue
		}
		if !bytes.Equal(ix.Data[:discLen], ccip_offramp.Instruction_ExecuteV2[:]) {
			continue
		}
		indices = append(indices, i)
	}
	return indices
}

// ExecuteV2InstructionReverted reports whether txErr is an InstructionError at execIxIndex.
// Get execIxIndex from FindExecuteV2Instructions. Compute-budget errors return false.
func ExecuteV2InstructionReverted(execIxIndex int, txErr any) bool {
	errMap, ok := txErr.(map[string]any)
	if !ok {
		return false
	}
	failed, ok := errMap["InstructionError"].([]any)
	if !ok || len(failed) != 2 {
		return false
	}
	if s, ok := failed[1].(string); ok && s == "ComputationalBudgetExceeded" {
		// A compute-budget error stays retryable.
		return false
	}
	index, ok := failed[0].(float64)
	return ok && index == float64(execIxIndex)
}

// FirstFailureAttribution finds the first "Program <pubkey> failed:" log line.
// It returns the failing program, whether the failure is in a receiver callback, and whether
// a failure exists. A failure below the callback returns the callback program, because a
// failed CPI stops its caller. Each ExecuteV2 log starts a new scope (batched executions).
func FirstFailureAttribution(logs []string) (solana.PublicKey, bool, bool) {
	isReceiverCall := false
	depth := 0
	var callback solana.PublicKey // the depth-2 program that runs now
	for _, line := range logs {
		switch line {
		case "Program log: Instruction: ExecuteV2":
			isReceiverCall = false
		case "Program log: Instruction: CcipReceive",
			"Program log: Instruction: CcipReceiveV2":
			isReceiverCall = true
		}
		// Only the runtime writes invoke and success lines. Program output starts with
		// "Program log: ", so a program cannot change the depth.
		if pk, d, ok := invokedProgramFromLog(line); ok {
			depth = d
			if d == 2 {
				callback = pk
			}
			continue
		}
		if pk, ok := succeededProgramFromLog(line); ok {
			if depth == 2 && pk.Equals(callback) {
				callback = solana.PublicKey{}
			}
			depth--
			continue
		}
		if pk, ok := failingProgramFromLog(line); ok {
			if isReceiverCall && depth >= 2 && !callback.IsZero() {
				return callback, true, true
			}
			return pk, isReceiverCall, true
		}
	}
	return solana.PublicKey{}, false, false
}

// failingProgramFromLog parses "Program <pubkey> failed: <error>".
func failingProgramFromLog(line string) (solana.PublicKey, bool) {
	rest, ok := strings.CutPrefix(line, "Program ")
	if !ok {
		return solana.PublicKey{}, false
	}

	id, _, ok := strings.Cut(rest, " failed:")
	if !ok {
		return solana.PublicKey{}, false
	}

	pk, err := solana.PublicKeyFromBase58(id)
	return pk, err == nil
}

// invokedProgramFromLog parses "Program <pubkey> invoke [<depth>]".
func invokedProgramFromLog(line string) (solana.PublicKey, int, bool) {
	rest, ok := strings.CutPrefix(line, "Program ")
	if !ok {
		return solana.PublicKey{}, 0, false
	}
	id, depthStr, ok := strings.Cut(rest, " invoke [")
	if !ok {
		return solana.PublicKey{}, 0, false
	}
	depthStr, ok = strings.CutSuffix(depthStr, "]")
	if !ok {
		return solana.PublicKey{}, 0, false
	}
	depth, err := strconv.Atoi(depthStr)
	if err != nil || depth < 1 {
		return solana.PublicKey{}, 0, false
	}
	pk, err := solana.PublicKeyFromBase58(id)
	return pk, depth, err == nil
}

// succeededProgramFromLog parses "Program <pubkey> success".
func succeededProgramFromLog(line string) (solana.PublicKey, bool) {
	rest, ok := strings.CutPrefix(line, "Program ")
	if !ok {
		return solana.PublicKey{}, false
	}
	id, ok := strings.CutSuffix(rest, " success")
	if !ok {
		return solana.PublicKey{}, false
	}
	pk, err := solana.PublicKeyFromBase58(id)
	return pk, err == nil
}
