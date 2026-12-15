package ccip

import (
	"bytes"
	"slices"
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

// ExecuteV2InstructionReverted reports whether simErr is an InstructionError at an
// execute_v2 position. Any error detail there counts; other positions and tx-level
// errors do not.
func ExecuteV2InstructionReverted(tx *solana.Transaction, offrampProgramID solana.PublicKey, simErr any) bool {
	errMap, ok := simErr.(map[string]any)
	if !ok {
		return false
	}
	failed, ok := errMap["InstructionError"].([]any)
	if !ok || len(failed) != 2 {
		return false
	}
	index, ok := failed[0].(float64)
	if !ok {
		return false
	}
	return slices.ContainsFunc(
		FindExecuteV2Instructions(tx, offrampProgramID),
		func(i int) bool { return index == float64(i) },
	)
}

// FirstFailingProgram returns the program of the first `Program <pubkey> failed:` log
// line. A CPI failure logs the inner program first, so that line names the error origin.
func FirstFailingProgram(logs []string) (solana.PublicKey, bool) {
	for _, line := range logs {
		rest, ok := strings.CutPrefix(line, "Program ")
		if !ok {
			continue
		}
		id, _, ok := strings.Cut(rest, " failed:")
		if !ok {
			continue
		}
		if pk, err := solana.PublicKeyFromBase58(id); err == nil {
			return pk, true
		}
	}
	return solana.PublicKey{}, false
}
