package adapters

import (
	"fmt"

	"github.com/smartcontractkit/chainlink-ccip/deployment/fees"
	datastore_utils "github.com/smartcontractkit/chainlink-ccip/deployment/utils/datastore"
	cldf_chain "github.com/smartcontractkit/chainlink-deployments-framework/chain"
	"github.com/smartcontractkit/chainlink-deployments-framework/datastore"
	cldf_ops "github.com/smartcontractkit/chainlink-deployments-framework/operations"

	routerops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/router"
)

var _ fees.FeeResolver = (*SolanaFeeResolver)(nil)

type SolanaFeeResolver struct{}

func (a *SolanaFeeResolver) GetOnRampRef(_ cldf_ops.Bundle, chains cldf_chain.BlockChains, ds datastore.DataStore, src uint64, dst uint64) (datastore.AddressRef, error) {
	if _, ok := chains.SolanaChains()[src]; !ok {
		return datastore.AddressRef{}, fmt.Errorf("solana chain not found for selector %d", src)
	}

	routerRef, err := resolveRouterRef(ds, src)
	if err != nil {
		return datastore.AddressRef{}, fmt.Errorf("failed to get Router address ref for src %d and dst %d: %w", src, dst, err)
	}

	return routerRef, nil
}

func resolveRouterRef(ds datastore.DataStore, selector uint64) (datastore.AddressRef, error) {
	refs := ds.Addresses().Filter(
		datastore.AddressRefByChainSelector(selector),
		datastore.AddressRefByType(datastore.ContractType(routerops.ContractType)),
	)
	if len(refs) == 0 {
		return datastore.AddressRef{}, fmt.Errorf("no Router ref for chain selector %d", selector)
	}

	// A Router upgrade keeps the program ID, so versions cannot disambiguate different programs.
	for _, ref := range refs[1:] {
		if ref.Address != refs[0].Address {
			return datastore.AddressRef{}, fmt.Errorf("ambiguous Router refs for chain selector %d: distinct program IDs %s and %s", selector, refs[0].Address, ref.Address)
		}
	}

	return datastore_utils.FindLatestVersionRef(refs)
}
