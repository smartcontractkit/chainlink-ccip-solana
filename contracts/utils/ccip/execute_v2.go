package ccip

import (
	"bytes"
	"slices"
	"strconv"
	"strings"

	"github.com/gagliardetto/solana-go"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/ccip_offramp"
)

// FindExecuteV2Instructions returns the tx-order indices of the execute_v2 instructions.
// The index also locates the ix's inner-instruction group in the tx meta (buffered path).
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

// ExecuteV2InstructionReverted reports whether simErr is an InstructionError at execIxIndex.
// Compute-budget errors return false.
func ExecuteV2InstructionReverted(tx *solana.Transaction, offrampProgramID solana.PublicKey, execIxIndex int, simErr any) bool {
	errMap, ok := simErr.(map[string]any)
	if !ok {
		return false
	}
	failed, ok := errMap["InstructionError"].([]any)
	if !ok || len(failed) != 2 {
		return false
	}
	var detail string
	if detail, ok = failed[1].(string); ok && detail == "ComputationalBudgetExceeded" {
		// A compute-budget error stays retryable.
		return false
	}
	index, ok := failed[0].(float64)
	if !ok {
		return false
	}
	return index == float64(execIxIndex) && slices.Contains(
		FindExecuteV2Instructions(tx, offrampProgramID),
		execIxIndex,
	)
}

// FirstFailureAttribution returns the program blamed for the first `Program <pubkey> failed:`
// log line and whether that failure sits in a receiver callback. A nested callback failure
// maps to the depth-2 callback program: the receiver propagated the child rejection.
// Each ExecuteV2 log resets the callback scope for batched attempts.
func FirstFailureAttribution(logs []string) (solana.PublicKey, bool, bool) {
	isReceiverCall := false
	depth := 0
	var callback, nestedFailure solana.PublicKey // depth-2 program while its frame runs
	for _, line := range logs {
		switch line {
		case "Program log: Instruction: ExecuteV2":
			isReceiverCall = false
		case "Program log: Instruction: CcipReceive",
			"Program log: Instruction: CcipReceiveV2":
			isReceiverCall = true
		}
		// Runtime lines only: msg! output carries a "Program log: " prefix, so a
		// program cannot forge invoke/success lines to move the depth.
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
				nestedFailure = solana.PublicKey{}
			}
			depth--
			continue
		}
		if pk, ok := failingProgramFromLog(line); ok {
			if isReceiverCall && depth >= 2 && !callback.IsZero() {
				if depth > 2 {
					// The child frame exits; the callback can handle its error and continue.
					nestedFailure = callback
					depth--
					continue
				}
				return callback, true, true
			}
			return pk, isReceiverCall, true
		}
	}
	if !nestedFailure.IsZero() {
		return nestedFailure, true, true
	}
	return solana.PublicKey{}, false, false
}

func failingProgramFromLog(line string) (solana.PublicKey, bool) {
	rest, ok := strings.CutPrefix(line, "Program ")
	if !ok {
		return solana.PublicKey{}, false
	}

	id, _, ok := strings.Cut(rest, " failed:")
	if !ok {
		return solana.PublicKey{}, false
	}

	// id cannot be parsed into public key if log line doesn't contain "failed"
	pk, err := solana.PublicKeyFromBase58(id)
	return pk, err == nil
}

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
