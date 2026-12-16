package sequences

import (
	"context"
	"fmt"

	"github.com/Masterminds/semver/v3"
	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"

	"github.com/smartcontractkit/chainlink-ccip/deployment/utils/sequences"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	cldf_ops "github.com/smartcontractkit/chainlink-deployments-framework/operations"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/cctp_token_pool"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/common"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/state"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/tokens"
	cctpverifierops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/cctpverifier"
	tokenpoolops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/tokenpools"
)

// CCTPPoolAuthoritiesInput selects the CCTP pool instance (pool program and USDC mint) and its new owner.
type CCTPPoolAuthoritiesInput struct {
	Pool     solana.PublicKey
	Mint     solana.PublicKey
	NewOwner solana.PublicKey
}

// CCTPPoolAuthorities is the on-chain state of the five authorities of a CCTP pool instance.
type CCTPPoolAuthorities struct {
	Pool     cctp_token_pool.BaseConfig
	Verifier cctp_token_pool.Config
}

// ReadCCTPPoolAuthorities reads the pool config of mint and the verifier config of the pool program.
func ReadCCTPPoolAuthorities(ctx context.Context, client *rpc.Client, pool, mint solana.PublicKey) (CCTPPoolAuthorities, error) {
	poolPDA, err := tokens.TokenPoolConfigAddress(mint, pool)
	if err != nil {
		return CCTPPoolAuthorities{}, fmt.Errorf("derive pool config PDA: %w", err)
	}
	verifierPDA, _, err := state.FindCVConfigPDA(pool)
	if err != nil {
		return CCTPPoolAuthorities{}, fmt.Errorf("derive verifier config PDA: %w", err)
	}
	var poolState cctp_token_pool.State
	if err = common.GetAccountDataBorshIntoAnchor(ctx, client, poolPDA, cldf_solana.SolDefaultCommitment, &poolState); err != nil {
		return CCTPPoolAuthorities{}, fmt.Errorf("read pool config of mint %s: %w", mint, err)
	}
	var verifier cctp_token_pool.Config
	if err = common.GetAccountDataBorshIntoAnchor(ctx, client, verifierPDA, cldf_solana.SolDefaultCommitment, &verifier); err != nil {
		return CCTPPoolAuthorities{}, fmt.Errorf("read verifier config: %w", err)
	}
	return CCTPPoolAuthorities{Pool: poolState.Config, Verifier: verifier}, nil
}

// acceptRole is one authority that has an accept step.
type acceptRole struct {
	name             string
	holder, proposed solana.PublicKey
}

func (a CCTPPoolAuthorities) acceptRoles() []acceptRole {
	return []acceptRole{
		{"pool owner", a.Pool.Owner, a.Pool.ProposedOwner},
		{"verifier owner", a.Verifier.Owner, a.Verifier.ProposedOwner},
		{"verifier storage-location admin", a.Verifier.StorageLocationAdmin, a.Verifier.ProposedStorageLocationAdmin},
	}
}

// RequirePending returns an error unless newOwner holds, or is the pending holder of, every authority
// that the transfer moved. Without this check, an accept for the timelock builds a proposal that fails
// when it executes.
func (a CCTPPoolAuthorities) RequirePending(newOwner solana.PublicKey) error {
	if a.Pool.RateLimitAdmin != newOwner {
		return fmt.Errorf("pool rate-limit admin is %s, not %s: run the transfer first", a.Pool.RateLimitAdmin, newOwner)
	}
	if a.Verifier.AllowlistAdmin != newOwner {
		return fmt.Errorf("verifier allowlist admin is %s, not %s: run the transfer first", a.Verifier.AllowlistAdmin, newOwner)
	}
	for _, role := range a.acceptRoles() {
		if role.holder != newOwner && role.proposed != newOwner {
			return fmt.Errorf("%s is %s and its pending holder is %s, not %s: run the transfer first",
				role.name, role.holder, role.proposed, newOwner)
		}
	}
	return nil
}

// TransferCCTPPoolAuthorities proposes NewOwner for every authority of the CCTP pool instance: it sets
// the pool rate-limit admin and the verifier allowlist admin, and proposes the pool owner, the verifier owner and the verifier storage-location admin. The current
// owners sign the admin updates, so each update runs before the ownership transfer of its state.
var TransferCCTPPoolAuthorities = cldf_ops.NewSequence(
	"solana-cctp-transfer-pool-authorities",
	semver.MustParse("2.0.0"),
	"Propose a new owner for every authority of a CCTP pool instance",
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

		verifierOwner, err := cldf_ops.ExecuteOperation(b, cctpverifierops.TransferOwnership, chain, cctpverifierops.TransferOwnershipParams{
			CctpVerifier:  in.Pool,
			ProposedOwner: in.NewOwner,
		})
		if err != nil {
			return sequences.OnChainOutput{}, fmt.Errorf("transfer verifier ownership: %w", err)
		}
		result.BatchOps = append(result.BatchOps, verifierOwner.Output.BatchOps...)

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

// AcceptCCTPPoolAuthorities accepts the pool owner, the verifier owner and the verifier storage-location
// admin for NewOwner, which signs each accept. It skips each authority that NewOwner already holds. It does
// not check the pending holders, because a transfer in the same proposal can set them: call
// CCTPPoolAuthorities.RequirePending first when no transfer comes before it. The program rejects an accept
// whose signer is not the pending holder.
var AcceptCCTPPoolAuthorities = cldf_ops.NewSequence(
	"solana-cctp-accept-pool-authorities",
	semver.MustParse("2.0.0"),
	"Accept every pending authority of a CCTP pool instance",
	func(b cldf_ops.Bundle, chain cldf_solana.Chain, in CCTPPoolAuthoritiesInput) (sequences.OnChainOutput, error) {
		b.Logger.Infow("Accepting CCTP pool authorities", "pool", in.Pool.String(), "newOwner", in.NewOwner.String())
		auths, err := ReadCCTPPoolAuthorities(b.GetContext(), chain.Client, in.Pool, in.Mint)
		if err != nil {
			return sequences.OnChainOutput{}, err
		}
		var result sequences.OnChainOutput

		if auths.Pool.Owner != in.NewOwner {
			out, err := cldf_ops.ExecuteOperation(b, tokenpoolops.AcceptOwnershipCctp, chain, tokenpoolops.TokenPoolTransferOwnershipInput{
				Program:   in.Pool,
				TokenMint: in.Mint,
				NewOwner:  in.NewOwner,
			})
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("accept pool ownership: %w", err)
			}
			result.BatchOps = append(result.BatchOps, out.Output.BatchOps...)
		}
		if auths.Verifier.Owner != in.NewOwner {
			out, err := cldf_ops.ExecuteOperation(b, cctpverifierops.AcceptOwnership, chain, cctpverifierops.AcceptOwnershipParams{CctpVerifier: in.Pool, ProposedOwner: in.NewOwner})
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("accept verifier ownership: %w", err)
			}
			result.BatchOps = append(result.BatchOps, out.Output.BatchOps...)
		}
		if auths.Verifier.StorageLocationAdmin != in.NewOwner {
			out, err := cldf_ops.ExecuteOperation(b, cctpverifierops.AcceptStorageLocationAdmin, chain, cctpverifierops.AcceptStorageLocationAdminParams{
				CctpVerifier:                 in.Pool,
				ProposedStorageLocationAdmin: in.NewOwner,
			})
			if err != nil {
				return sequences.OnChainOutput{}, fmt.Errorf("accept verifier storage-location admin: %w", err)
			}
			result.BatchOps = append(result.BatchOps, out.Output.BatchOps...)
		}
		return result, nil
	})
