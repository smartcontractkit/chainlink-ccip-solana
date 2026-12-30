package changesets

import (
	"fmt"
	"strings"

	"github.com/gagliardetto/solana-go"

	chain_selectors "github.com/smartcontractkit/chain-selectors"
	"github.com/smartcontractkit/chainlink-deployments-framework/datastore"
	cldf "github.com/smartcontractkit/chainlink-deployments-framework/deployment"
	cldf_ops "github.com/smartcontractkit/chainlink-deployments-framework/operations"

	"github.com/smartcontractkit/chainlink-ccip-solana/deployment/solcommon"
	offrampops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/offramp"
	routerops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/router"
)

// UpgradeAllowedOfframpsChangesetInput selects the chain to backfill.
type UpgradeAllowedOfframpsChangesetInput struct {
	ChainSelector uint64 `json:"chainSelector"`
	// AdditionalOffRamps are base58 offramps to try that the datastore doesn't hold.
	AdditionalOffRamps []string `json:"additionalOffRamps,omitempty"`
	// AdditionalSourceChainSelectors are selectors to try besides the known ones.
	AdditionalSourceChainSelectors []uint64 `json:"additionalSourceChainSelectors,omitempty"`
}

// UpgradeAllowedOfframpsChangeset upgrades the Router's discriminator-only AllowedOfframps. Their seeds
// are recovered by deriving every candidate pair of the chain's OffRamps and the known selectors, plus
// the Additional* inputs. The deployer signs, as the instruction is permissionless. It fails, after
// upgrading the rest, if an account matches no candidate.
func UpgradeAllowedOfframpsChangeset() cldf.ChangeSetV2[UpgradeAllowedOfframpsChangesetInput] {
	return cldf.CreateChangeSet(upgradeAllowedOfframpsApply, upgradeAllowedOfframpsVerify)
}

func upgradeAllowedOfframpsVerify(env cldf.Environment, input UpgradeAllowedOfframpsChangesetInput) error {
	if err := cldf.IsValidChainSelector(input.ChainSelector); err != nil {
		return fmt.Errorf("invalid chain selector %d: %w", input.ChainSelector, err)
	}
	if _, ok := env.BlockChains.SolanaChains()[input.ChainSelector]; !ok {
		return fmt.Errorf("chain with selector %d is not a Solana chain in this environment", input.ChainSelector)
	}
	for _, offRamp := range input.AdditionalOffRamps {
		if _, err := solana.PublicKeyFromBase58(offRamp); err != nil {
			return fmt.Errorf("invalid additional offramp %q: %w", offRamp, err)
		}
	}
	if _, err := solcommon.FindLatestRef(env.DataStore, datastore.AddressRef{Type: datastore.ContractType(routerops.ContractType)}, input.ChainSelector); err != nil {
		return fmt.Errorf("find router on chain %d: %w", input.ChainSelector, err)
	}
	return nil
}

func upgradeAllowedOfframpsApply(e cldf.Environment, input UpgradeAllowedOfframpsChangesetInput) (cldf.ChangesetOutput, error) {
	chain := e.BlockChains.SolanaChains()[input.ChainSelector]
	routerRef, err := solcommon.FindLatestRef(e.DataStore, datastore.AddressRef{Type: datastore.ContractType(routerops.ContractType)}, input.ChainSelector)
	if err != nil {
		return cldf.ChangesetOutput{}, fmt.Errorf("find router on chain %d: %w", input.ChainSelector, err)
	}
	router, err := solana.PublicKeyFromBase58(routerRef.Address)
	if err != nil {
		return cldf.ChangesetOutput{}, fmt.Errorf("parse router address %q: %w", routerRef.Address, err)
	}

	legacy, err := routerops.ListLegacyAllowedOfframps(e.GetContext(), chain.Client, router)
	if err != nil {
		return cldf.ChangesetOutput{}, err
	}
	if len(legacy) == 0 {
		e.Logger.Infow("No legacy AllowedOfframp accounts left", "router", router, "chainSelector", input.ChainSelector)
		return cldf.ChangesetOutput{}, nil
	}

	refs := e.DataStore.Addresses().Filter()
	offRamps, err := candidateOffRamps(refs, input)
	if err != nil {
		return cldf.ChangesetOutput{}, err
	}
	selectors := candidateSourceChainSelectors(refs, e.BlockChains.ListChainSelectors(), input.AdditionalSourceChainSelectors)
	matched, unmatched, err := routerops.MatchAllowedOfframps(router, legacy, selectors, offRamps)
	if err != nil {
		return cldf.ChangesetOutput{}, err
	}
	e.Logger.Infow("Matched legacy AllowedOfframp accounts", "router", router, "legacy", len(legacy),
		"matched", len(matched), "unmatched", len(unmatched), "candidateOffRamps", len(offRamps), "candidateSelectors", len(selectors))

	report, err := cldf_ops.ExecuteOperation(e.OperationsBundle, routerops.UpgradeAllowedOfframps, chain, routerops.UpgradeAllowedOfframpsParams{
		Router: router,
		Seeds:  matched,
	})
	if err != nil {
		return cldf.ChangesetOutput{}, fmt.Errorf("upgrade AllowedOfframps: %w", err)
	}
	if len(unmatched) > 0 {
		addresses := make([]string, 0, len(unmatched))
		for _, a := range unmatched {
			addresses = append(addresses, a.String())
		}
		return cldf.ChangesetOutput{Reports: []cldf_ops.Report[any, any]{report.ToGenericReport()}},
			fmt.Errorf("upgraded %d AllowedOfframp accounts, but no candidate (offramp, source chain selector) pair matches %d legacy ones: %s; "+
				"find their seeds in the Router's OfframpAdded events and pass them as additionalOffRamps / additionalSourceChainSelectors",
				len(report.Output.Upgraded), len(unmatched), strings.Join(addresses, ", "))
	}
	return cldf.ChangesetOutput{Reports: []cldf_ops.Report[any, any]{report.ToGenericReport()}}, nil
}

// candidateOffRamps returns the chain's OffRamps of any version, plus the additional ones.
func candidateOffRamps(refs []datastore.AddressRef, input UpgradeAllowedOfframpsChangesetInput) ([]solana.PublicKey, error) {
	var offRamps []solana.PublicKey
	for _, ref := range refs {
		if ref.ChainSelector != input.ChainSelector || ref.Type != datastore.ContractType(offrampops.ContractType) {
			continue
		}
		key, err := solana.PublicKeyFromBase58(ref.Address)
		if err != nil {
			return nil, fmt.Errorf("parse OffRamp address %q in the datastore: %w", ref.Address, err)
		}
		offRamps = append(offRamps, key)
	}
	for _, offRamp := range input.AdditionalOffRamps {
		key, err := solana.PublicKeyFromBase58(offRamp)
		if err != nil {
			return nil, fmt.Errorf("invalid additional offramp %q: %w", offRamp, err)
		}
		offRamps = append(offRamps, key)
	}
	if len(offRamps) == 0 {
		return nil, fmt.Errorf("no OffRamp found in the datastore for chain %d, and no additional offramps given", input.ChainSelector)
	}
	return offRamps, nil
}

// candidateSourceChainSelectors includes the environment's and datastore's selectors, as local
// environments may use selectors the library doesn't know.
func candidateSourceChainSelectors(refs []datastore.AddressRef, envSelectors []uint64, additional []uint64) []uint64 {
	selectors := chain_selectors.AllSelectors()
	selectors = append(selectors, envSelectors...)
	for _, ref := range refs {
		selectors = append(selectors, ref.ChainSelector)
	}
	return append(selectors, additional...)
}
