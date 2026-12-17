package tokenpools

import (
	"context"
	"fmt"

	"github.com/gagliardetto/solana-go"

	common_utils "github.com/smartcontractkit/chainlink-ccip/deployment/utils"
	"github.com/smartcontractkit/chainlink-ccip/deployment/utils/sequences"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/burnmint_token_pool"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/cctp_token_pool"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/lockrelease_token_pool"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/lombard_token_pool"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/common"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/tokens"
	"github.com/smartcontractkit/chainlink-ccip-solana/deployment/solcommon"
)

// DeleteChainConfigInput closes a token pool's base ChainConfig for one remote chain (remote pools,
// remote token, decimals and default rate limits). The lane's ChainConfigV2 and any fast-finality
// override are left in place, so a later re-add reuses them.
type DeleteChainConfigInput struct {
	TokenPool      solana.PublicKey
	TokenMint      solana.PublicKey
	RemoteSelector uint64
}

func deleteChainConfig(
	b operations.Bundle,
	chain cldf_solana.Chain,
	input DeleteChainConfigInput,
	poolType string,
	getAuthority func(context.Context, cldf_solana.Chain, solana.PublicKey, solana.PublicKey) (solana.PublicKey, error),
	buildDeleteIx func(remoteSelector uint64, mint, poolConfigPDA, remoteChainConfigPDA, authority solana.PublicKey) (solana.Instruction, error),
) (sequences.OnChainOutput, error) {
	authority, err := getAuthority(b.GetContext(), chain, input.TokenPool, input.TokenMint)
	if err != nil {
		return sequences.OnChainOutput{}, fmt.Errorf("failed to get authority for token pool: %w", err)
	}
	poolConfigPDA, err := tokens.TokenPoolConfigAddress(input.TokenMint, input.TokenPool)
	if err != nil {
		return sequences.OnChainOutput{}, fmt.Errorf("failed to derive token pool config address: %w", err)
	}
	remoteChainConfigPDA, _, err := tokens.TokenPoolChainConfigPDA(input.RemoteSelector, input.TokenMint, input.TokenPool)
	if err != nil {
		return sequences.OnChainOutput{}, fmt.Errorf("failed to derive remote chain config PDA: %w", err)
	}

	// A missing config account is the normal "lane already retired" state, so skip it rather than
	// erroring, keeping re-runs idempotent. Only existence matters: decoding the whole account with
	// the BurnMint binding misreads CCTP/Lombard configs, which start with an extra version byte.
	initialized, err := common.IsAccountInitialized(b.GetContext(), chain.Client, remoteChainConfigPDA, input.TokenPool, cldf_solana.SolDefaultCommitment, burnmint_token_pool.Account_ChainConfig)
	if err != nil {
		return sequences.OnChainOutput{}, fmt.Errorf("failed to read remote chain config for remote %d: %w", input.RemoteSelector, err)
	}
	if !initialized {
		b.Logger.Warnf("skipping deletion of remote chain config for remote chain %d from pool %s on chain %d: remote chain not configured on this pool", input.RemoteSelector, input.TokenPool, chain.Selector)
		return sequences.OnChainOutput{}, nil
	}

	ixn, err := buildDeleteIx(input.RemoteSelector, input.TokenMint, poolConfigPDA, remoteChainConfigPDA, authority)
	if err != nil {
		return sequences.OnChainOutput{}, fmt.Errorf("failed to build delete chain config instruction: %w", err)
	}
	return solcommon.ConfirmOrBatch(chain, authority, []solana.Instruction{ixn}, input.TokenPool, poolType)
}

var DeleteChainConfigBurnMint = operations.NewOperation(
	"burnmint:delete-chain-config",
	solcommon.Version2_0_0,
	"Deletes the BurnMintTokenPool remote chain config",
	func(b operations.Bundle, chain cldf_solana.Chain, input DeleteChainConfigInput) (sequences.OnChainOutput, error) {
		solcommon.SetProgramID(&burnmint_token_pool.ProgramID, burnmint_token_pool.ParseInstructionWithoutAccounts, input.TokenPool)
		return deleteChainConfig(b, chain, input, common_utils.BurnMintTokenPool.String(), GetAuthorityBurnMint, burnmint_token_pool.NewDeleteChainConfigInstruction)
	},
)

var DeleteChainConfigLockRelease = operations.NewOperation(
	"lockrelease:delete-chain-config",
	solcommon.Version2_0_0,
	"Deletes the LockReleaseTokenPool remote chain config",
	func(b operations.Bundle, chain cldf_solana.Chain, input DeleteChainConfigInput) (sequences.OnChainOutput, error) {
		solcommon.SetProgramID(&lockrelease_token_pool.ProgramID, lockrelease_token_pool.ParseInstructionWithoutAccounts, input.TokenPool)
		return deleteChainConfig(b, chain, input, common_utils.LockReleaseTokenPool.String(), GetAuthorityLockRelease, lockrelease_token_pool.NewDeleteChainConfigInstruction)
	},
)

var DeleteChainConfigCctp = operations.NewOperation(
	"cctp:delete-chain-config",
	solcommon.Version2_0_0,
	"Deletes the CCTPTokenPool remote chain config",
	func(b operations.Bundle, chain cldf_solana.Chain, input DeleteChainConfigInput) (sequences.OnChainOutput, error) {
		solcommon.SetProgramID(&cctp_token_pool.ProgramID, cctp_token_pool.ParseInstructionWithoutAccounts, input.TokenPool)
		return deleteChainConfig(b, chain, input, common_utils.CCTPTokenPool.String(), GetAuthorityCctp, cctp_token_pool.NewDeleteChainConfigInstruction)
	},
)

var DeleteChainConfigLombard = operations.NewOperation(
	"lombard:delete-chain-config",
	solcommon.Version2_0_0,
	"Deletes the LombardTokenPool remote chain config",
	func(b operations.Bundle, chain cldf_solana.Chain, input DeleteChainConfigInput) (sequences.OnChainOutput, error) {
		solcommon.SetProgramID(&lombard_token_pool.ProgramID, lombard_token_pool.ParseInstructionWithoutAccounts, input.TokenPool)
		return deleteChainConfig(b, chain, input, LombardTokenPool.String(), GetAuthorityLombard, lombard_token_pool.NewDeleteChainConfigInstruction)
	},
)
