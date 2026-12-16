package sequences

import (
	"fmt"

	"github.com/Masterminds/semver/v3"
	"github.com/gagliardetto/solana-go"

	"github.com/smartcontractkit/chainlink-ccip/deployment/utils/sequences"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	cldf_ops "github.com/smartcontractkit/chainlink-deployments-framework/operations"

	"github.com/smartcontractkit/chainlink-ccip-solana/deployment/solcommon"
	cctpverifierops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/cctpverifier"
	tokenpoolops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/tokenpools"
)

// CCTPPoolAuthoritiesInput selects the CCTP pool instance (pool program and USDC mint) and its new owner.
type CCTPPoolAuthoritiesInput struct {
	Pool     solana.PublicKey
	Mint     solana.PublicKey
	NewOwner solana.PublicKey
}

// TransferCCTPPoolAuthorities moves the CCTP authorities that the generic ownership flow does not move:
// it sets the pool rate-limit admin and the verifier allowlist admin, and proposes the pool owner and the
// verifier storage-location admin. The verifier owner moves through the generic CCTPVerifier ownership entry.
// The current holders sign, so each admin update runs before the ownership transfer of its state.
var TransferCCTPPoolAuthorities = cldf_ops.NewSequence(
	"solana-cctp-transfer-pool-authorities",
	semver.MustParse("2.0.0"),
	"Propose a new owner for the CCTP pool and verifier authorities outside the generic ownership flow",
	func(b cldf_ops.Bundle, chain cldf_solana.Chain, in CCTPPoolAuthoritiesInput) (sequences.OnChainOutput, error) {
		b.Logger.Infow("Transferring CCTP pool authorities", "pool", in.Pool.String(), "newOwner", in.NewOwner.String())
		poolInput := tokenpoolops.TokenPoolTransferOwnershipInput{Program: in.Pool, TokenMint: in.Mint, NewOwner: in.NewOwner}
		var result sequences.OnChainOutput

		rlAdmin, err := cldf_ops.ExecuteOperation(b, tokenpoolops.UpdateRateLimitAdminCctp, chain, poolInput)
		if err != nil {
			return sequences.OnChainOutput{}, fmt.Errorf("update pool rate-limit admin: %w", err)
		}
		result.BatchOps = append(result.BatchOps, rlAdmin.Output.BatchOps...)

		poolOwner, err := cldf_ops.ExecuteOperation(b, tokenpoolops.TransferOwnershipCctp, chain, poolInput)
		if err != nil {
			return sequences.OnChainOutput{}, fmt.Errorf("transfer pool ownership: %w", err)
		}
		result.BatchOps = append(result.BatchOps, poolOwner.Output.BatchOps...)

		allowlistAdmin, err := cldf_ops.ExecuteOperation(b, cctpverifierops.SetAllowlistAdmin, chain, cctpverifierops.SetAllowlistAdminParams{
			CctpVerifier:   in.Pool,
			AllowlistAdmin: in.NewOwner,
		})
		if err != nil {
			return sequences.OnChainOutput{}, fmt.Errorf("set verifier allowlist admin: %w", err)
		}
		result.BatchOps = append(result.BatchOps, allowlistAdmin.Output.BatchOps...)

		storageAdmin, err := cldf_ops.ExecuteOperation(b, cctpverifierops.TransferStorageLocationAdmin, chain, cctpverifierops.TransferStorageLocationAdminParams{
			CctpVerifier:                 in.Pool,
			ProposedStorageLocationAdmin: in.NewOwner,
		})
		if err != nil {
			return sequences.OnChainOutput{}, fmt.Errorf("transfer verifier storage-location admin: %w", err)
		}
		result.BatchOps = append(result.BatchOps, storageAdmin.Output.BatchOps...)
		return result, nil
	})

// AcceptCCTPPoolAuthorities accepts the pool owner and the verifier storage-location admin for NewOwner,
// which signs each accept. It does not read the pending holders, so it can follow its transfer in the same
// proposal. The program rejects an accept whose signer is not the pending holder.
var AcceptCCTPPoolAuthorities = cldf_ops.NewSequence(
	"solana-cctp-accept-pool-authorities",
	semver.MustParse("2.0.0"),
	"Accept the pending CCTP pool owner and verifier storage-location admin",
	func(b cldf_ops.Bundle, chain cldf_solana.Chain, in CCTPPoolAuthoritiesInput) (sequences.OnChainOutput, error) {
		b.Logger.Infow("Accepting CCTP pool authorities", "pool", in.Pool.String(), "newOwner", in.NewOwner.String())
		var result sequences.OnChainOutput

		poolOwner, err := cldf_ops.ExecuteOperation(b, tokenpoolops.AcceptOwnershipCctp, chain, tokenpoolops.TokenPoolTransferOwnershipInput{
			Program:   in.Pool,
			TokenMint: in.Mint,
			NewOwner:  in.NewOwner,
		})
		if err != nil {
			return sequences.OnChainOutput{}, fmt.Errorf("accept pool ownership: %w", err)
		}
		result.BatchOps = append(result.BatchOps, poolOwner.Output.BatchOps...)

		storageAdmin, err := cldf_ops.ExecuteOperation(b, cctpverifierops.AcceptStorageLocationAdmin, chain, cctpverifierops.AcceptStorageLocationAdminParams{
			CctpVerifier:                 in.Pool,
			ProposedStorageLocationAdmin: in.NewOwner,
		})
		if err != nil {
			return sequences.OnChainOutput{}, fmt.Errorf("accept verifier storage-location admin: %w", err)
		}
		result.BatchOps = append(result.BatchOps, storageAdmin.Output.BatchOps...)
		return result, nil
	})

// UpdateCCTPAuthorities moves all five authorities of a CCTP pool instance to NewOwner in one batch list:
// the CCTP pair and the generic CCTPVerifier ownership entry, transfers first, then accepts.
func UpdateCCTPAuthorities(b cldf_ops.Bundle, chain cldf_solana.Chain, in CCTPPoolAuthoritiesInput) (sequences.OnChainOutput, error) {
	verifier := ownablePrograms[cctpverifierops.ContractType.String()]
	verifierParams := solcommon.TransferOwnershipParams{Program: in.Pool, NewOwner: in.NewOwner}
	var result sequences.OnChainOutput

	transfer, err := cldf_ops.ExecuteSequence(b, TransferCCTPPoolAuthorities, chain, in)
	if err != nil {
		return sequences.OnChainOutput{}, err
	}
	result.BatchOps = append(result.BatchOps, transfer.Output.BatchOps...)
	verifierTransfer, err := verifier.transfer(b, chain, verifierParams)
	if err != nil {
		return sequences.OnChainOutput{}, fmt.Errorf("transfer verifier ownership: %w", err)
	}
	result.BatchOps = append(result.BatchOps, verifierTransfer.BatchOps...)

	accept, err := cldf_ops.ExecuteSequence(b, AcceptCCTPPoolAuthorities, chain, in)
	if err != nil {
		return sequences.OnChainOutput{}, err
	}
	result.BatchOps = append(result.BatchOps, accept.Output.BatchOps...)
	verifierAccept, err := verifier.accept(b, chain, verifierParams)
	if err != nil {
		return sequences.OnChainOutput{}, fmt.Errorf("accept verifier ownership: %w", err)
	}
	result.BatchOps = append(result.BatchOps, verifierAccept.BatchOps...)
	return result, nil
}
