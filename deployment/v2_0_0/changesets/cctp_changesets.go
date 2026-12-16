package changesets

import (
	"errors"
	"fmt"

	"github.com/smartcontractkit/chainlink-ccip/deployment/utils/changesets"
	"github.com/smartcontractkit/chainlink-ccip/deployment/utils/mcms"
	seqcore "github.com/smartcontractkit/chainlink-ccip/deployment/utils/sequences"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	cldf "github.com/smartcontractkit/chainlink-deployments-framework/deployment"
	cldf_ops "github.com/smartcontractkit/chainlink-deployments-framework/operations"
	mcms_types "github.com/smartcontractkit/mcms/types"

	"github.com/smartcontractkit/chainlink-ccip-solana/deployment/solcommon"
	soladapters "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/adapters"
	tokenpoolops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/tokenpools"
	solseq "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/sequences"
)

// CCTPPoolAuthoritiesChangesetInput moves every authority of the chain's CCTP pool instance to NewOwner:
// the pool owner, the pool rate-limit admin, the verifier owner, the verifier allowlist admin and the
// verifier storage-location admin.
// The pool program and the USDC mint come from the datastore.
type CCTPPoolAuthoritiesChangesetInput struct {
	ChainSelector uint64 `json:"chainSelector"`
	// NewOwner is a base58 key, or a timelock datastore address ("program.seed") for its signer PDA.
	NewOwner string     `json:"newOwner"`
	MCMS     mcms.Input `json:"mcms"`
}

// TransferCCTPPoolAuthoritiesChangeset proposes NewOwner for every authority of the CCTP pool instance.
// Run it from the environment that controls the current owner, then run
// AcceptCCTPPoolAuthoritiesChangeset from the environment that controls NewOwner.
func TransferCCTPPoolAuthoritiesChangeset() cldf.ChangeSetV2[CCTPPoolAuthoritiesChangesetInput] {
	return cldf.CreateChangeSet(cctpPoolAuthoritiesApply(solseq.TransferCCTPPoolAuthorities, false), cctpPoolAuthoritiesVerify)
}

// AcceptCCTPPoolAuthoritiesChangeset accepts the authorities that TransferCCTPPoolAuthoritiesChangeset proposed.
func AcceptCCTPPoolAuthoritiesChangeset() cldf.ChangeSetV2[CCTPPoolAuthoritiesChangesetInput] {
	return cldf.CreateChangeSet(cctpPoolAuthoritiesApply(solseq.AcceptCCTPPoolAuthorities, true), cctpPoolAuthoritiesVerify)
}

func requireSolanaChain(env cldf.Environment, chainSelector uint64) error {
	if err := cldf.IsValidChainSelector(chainSelector); err != nil {
		return fmt.Errorf("invalid chain selector: %d - %w", chainSelector, err)
	}
	if !env.BlockChains.Exists(chainSelector) {
		return fmt.Errorf("chain with selector %d does not exist", chainSelector)
	}
	if _, ok := env.BlockChains.SolanaChains()[chainSelector]; !ok {
		return fmt.Errorf("chain with selector %d is not a Solana chain", chainSelector)
	}
	return nil
}

func cctpPoolAuthoritiesVerify(env cldf.Environment, input CCTPPoolAuthoritiesChangesetInput) error {
	if err := requireSolanaChain(env, input.ChainSelector); err != nil {
		return err
	}
	if _, err := cctpPoolAuthoritiesSequenceInput(env, input); err != nil {
		return err
	}
	if err := validateMCMSInput(env.Logger, input.MCMS); err != nil {
		return fmt.Errorf("invalid MCMS configuration: %w", err)
	}
	return nil
}

// cctpPoolAuthoritiesApply runs seq. When requirePending is set, it first checks that the transfer moved
// every authority to NewOwner.
func cctpPoolAuthoritiesApply(
	seq *cldf_ops.Sequence[solseq.CCTPPoolAuthoritiesInput, seqcore.OnChainOutput, cldf_solana.Chain],
	requirePending bool,
) func(cldf.Environment, CCTPPoolAuthoritiesChangesetInput) (cldf.ChangesetOutput, error) {
	return func(e cldf.Environment, input CCTPPoolAuthoritiesChangesetInput) (cldf.ChangesetOutput, error) {
		seqInput, err := cctpPoolAuthoritiesSequenceInput(e, input)
		if err != nil {
			return cldf.ChangesetOutput{}, err
		}
		chain := e.BlockChains.SolanaChains()[input.ChainSelector]
		if requirePending {
			auths, readErr := solseq.ReadCCTPPoolAuthorities(e.GetContext(), chain.Client, seqInput.Pool, seqInput.Mint)
			if readErr != nil {
				return cldf.ChangesetOutput{}, readErr
			}
			if err = auths.RequirePending(seqInput.NewOwner); err != nil {
				return cldf.ChangesetOutput{}, err
			}
		}
		report, err := cldf_ops.ExecuteSequence(e.OperationsBundle, seq, chain, seqInput)
		if err != nil {
			return cldf.ChangesetOutput{}, fmt.Errorf("%s on chain %d: %w", seq.ID(), input.ChainSelector, err)
		}
		if err := requireMCMSForBatchOps(e.Logger, input.MCMS, report.Output.BatchOps); err != nil {
			return cldf.ChangesetOutput{}, err
		}
		return changesets.NewOutputBuilder(e, changesets.GetRegistry()).
			WithReports(report.ExecutionReports).
			WithSingleBatchOpPerChain(report.Output.BatchOps).
			Build(input.MCMS)
	}
}

func cctpPoolAuthoritiesSequenceInput(e cldf.Environment, input CCTPPoolAuthoritiesChangesetInput) (solseq.CCTPPoolAuthoritiesInput, error) {
	newOwner, err := solcommon.ParseOwnerAddress(input.NewOwner)
	if err != nil {
		return solseq.CCTPPoolAuthoritiesInput{}, fmt.Errorf("invalid newOwner %q: %w", input.NewOwner, err)
	}
	pool, mint, err := (&soladapters.CCTPChainAdapter{}).PoolAndMint(e.DataStore, input.ChainSelector)
	if err != nil {
		return solseq.CCTPPoolAuthoritiesInput{}, err
	}
	return solseq.CCTPPoolAuthoritiesInput{Pool: pool, Mint: mint, NewOwner: newOwner}, nil
}

// SetCCTPPoolFundingChangesetInput sets the fund manager and the fund reclaim destination of the chain's
// CCTP pool. The fund manager can move SOL out of the pool signer PDA to the reclaim destination.
// An empty field stays as it is on chain. The pool owner signs both updates.
type SetCCTPPoolFundingChangesetInput struct {
	ChainSelector uint64 `json:"chainSelector"`
	// FundManager and ReclaimDestination are base58 keys, or a timelock datastore address ("program.seed").
	FundManager        string     `json:"fundManager,omitempty"`
	ReclaimDestination string     `json:"reclaimDestination,omitempty"`
	MCMS               mcms.Input `json:"mcms"`
}

// SetCCTPPoolFundingChangeset sets the funding roles of the CCTP pool instance.
func SetCCTPPoolFundingChangeset() cldf.ChangeSetV2[SetCCTPPoolFundingChangesetInput] {
	return cldf.CreateChangeSet(setCCTPPoolFundingApply, setCCTPPoolFundingVerify)
}

func setCCTPPoolFundingVerify(env cldf.Environment, input SetCCTPPoolFundingChangesetInput) error {
	if err := requireSolanaChain(env, input.ChainSelector); err != nil {
		return err
	}
	if _, err := setCCTPPoolFundingParams(env, input); err != nil {
		return err
	}
	if err := validateMCMSInput(env.Logger, input.MCMS); err != nil {
		return fmt.Errorf("invalid MCMS configuration: %w", err)
	}
	return nil
}

func setCCTPPoolFundingParams(env cldf.Environment, input SetCCTPPoolFundingChangesetInput) (tokenpoolops.CctpFundingParams, error) {
	if input.FundManager == "" && input.ReclaimDestination == "" {
		return tokenpoolops.CctpFundingParams{}, errors.New("set fundManager, reclaimDestination or both")
	}
	pool, mint, err := (&soladapters.CCTPChainAdapter{}).PoolAndMint(env.DataStore, input.ChainSelector)
	if err != nil {
		return tokenpoolops.CctpFundingParams{}, err
	}
	params := tokenpoolops.CctpFundingParams{TokenPool: pool, TokenMint: mint}
	if input.FundManager != "" {
		if params.FundManager, err = solcommon.ParseOwnerAddress(input.FundManager); err != nil {
			return tokenpoolops.CctpFundingParams{}, fmt.Errorf("invalid fundManager %q: %w", input.FundManager, err)
		}
	}
	if input.ReclaimDestination != "" {
		if params.ReclaimDestination, err = solcommon.ParseOwnerAddress(input.ReclaimDestination); err != nil {
			return tokenpoolops.CctpFundingParams{}, fmt.Errorf("invalid reclaimDestination %q: %w", input.ReclaimDestination, err)
		}
	}
	return params, nil
}

func setCCTPPoolFundingApply(e cldf.Environment, input SetCCTPPoolFundingChangesetInput) (cldf.ChangesetOutput, error) {
	params, err := setCCTPPoolFundingParams(e, input)
	if err != nil {
		return cldf.ChangesetOutput{}, err
	}
	chain := e.BlockChains.SolanaChains()[input.ChainSelector]
	var reports []cldf_ops.Report[any, any]
	var batchOps []mcms_types.BatchOperation
	run := func(op *cldf_ops.Operation[tokenpoolops.CctpFundingParams, seqcore.OnChainOutput, cldf_solana.Chain]) error {
		report, opErr := cldf_ops.ExecuteOperation(e.OperationsBundle, op, chain, params)
		if opErr != nil {
			return fmt.Errorf("%s on chain %d: %w", op.ID(), input.ChainSelector, opErr)
		}
		reports = append(reports, report.ToGenericReport())
		batchOps = append(batchOps, report.Output.BatchOps...)
		return nil
	}
	if !params.FundManager.IsZero() {
		if err = run(tokenpoolops.SetFundManagerCctp); err != nil {
			return cldf.ChangesetOutput{}, err
		}
	}
	if !params.ReclaimDestination.IsZero() {
		if err = run(tokenpoolops.SetFundReclaimDestinationCctp); err != nil {
			return cldf.ChangesetOutput{}, err
		}
	}
	if err = requireMCMSForBatchOps(e.Logger, input.MCMS, batchOps); err != nil {
		return cldf.ChangesetOutput{}, err
	}
	return changesets.NewOutputBuilder(e, changesets.GetRegistry()).
		WithReports(reports).
		WithSingleBatchOpPerChain(batchOps).
		Build(input.MCMS)
}
