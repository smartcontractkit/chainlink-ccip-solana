package changesets

import (
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"

	chain_selectors "github.com/smartcontractkit/chain-selectors"
	cldf_chain "github.com/smartcontractkit/chainlink-deployments-framework/chain"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	"github.com/smartcontractkit/chainlink-deployments-framework/datastore"
	cldf "github.com/smartcontractkit/chainlink-deployments-framework/deployment"

	offrampops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/offramp"
	routerops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/router"
)

func TestCandidateOffRamps(t *testing.T) {
	const chain, otherChain uint64 = 100, 200
	offRamp16 := solana.NewWallet().PublicKey()
	offRamp20 := solana.NewWallet().PublicKey()
	otherChainOffRamp := solana.NewWallet().PublicKey()
	extra := solana.NewWallet().PublicKey()
	offRampType := datastore.ContractType(offrampops.ContractType)
	refs := []datastore.AddressRef{
		{ChainSelector: chain, Type: offRampType, Version: semver.MustParse("1.6.0"), Address: offRamp16.String()},
		{ChainSelector: chain, Type: offRampType, Version: semver.MustParse("2.0.0"), Address: offRamp20.String()},
		{ChainSelector: chain, Type: datastore.ContractType(routerops.ContractType), Version: semver.MustParse("2.0.0"), Address: solana.NewWallet().PublicKey().String()},
		{ChainSelector: otherChain, Type: offRampType, Version: semver.MustParse("2.0.0"), Address: otherChainOffRamp.String()},
	}

	got, err := candidateOffRamps(refs, UpgradeAllowedOfframpsChangesetInput{ChainSelector: chain, AdditionalOffRamps: []string{extra.String()}})
	require.NoError(t, err)
	require.ElementsMatch(t, []solana.PublicKey{offRamp16, offRamp20, extra}, got)

	_, err = candidateOffRamps(refs, UpgradeAllowedOfframpsChangesetInput{ChainSelector: 300})
	require.ErrorContains(t, err, "no OffRamp found")

	_, err = candidateOffRamps(refs, UpgradeAllowedOfframpsChangesetInput{ChainSelector: chain, AdditionalOffRamps: []string{"not-base58"}})
	require.Error(t, err)
}

func TestCandidateSourceChainSelectors(t *testing.T) {
	const madeUp, fromEnv, fromRef uint64 = 1001, 1002, 1003
	got := candidateSourceChainSelectors(
		[]datastore.AddressRef{{ChainSelector: fromRef}},
		[]uint64{fromEnv},
		[]uint64{madeUp},
	)
	require.Subset(t, got, chain_selectors.AllSelectors())
	require.Subset(t, got, []uint64{madeUp, fromEnv, fromRef})
}

func TestUpgradeAllowedOfframpsVerify(t *testing.T) {
	selector := chain_selectors.SOLANA_DEVNET.Selector

	noChains := cldf.Environment{BlockChains: cldf_chain.NewBlockChains(map[uint64]cldf_chain.BlockChain{})}
	err := upgradeAllowedOfframpsVerify(noChains, UpgradeAllowedOfframpsChangesetInput{ChainSelector: selector})
	require.ErrorContains(t, err, "not a Solana chain in this environment")

	noRouter := cldf.Environment{
		BlockChains: cldf_chain.NewBlockChains(map[uint64]cldf_chain.BlockChain{selector: cldf_solana.Chain{Selector: selector}}),
		DataStore:   datastore.NewMemoryDataStore().Seal(),
	}
	err = upgradeAllowedOfframpsVerify(noRouter, UpgradeAllowedOfframpsChangesetInput{ChainSelector: selector, AdditionalOffRamps: []string{"not-base58"}})
	require.ErrorContains(t, err, "invalid additional offramp")
	err = upgradeAllowedOfframpsVerify(noRouter, UpgradeAllowedOfframpsChangesetInput{ChainSelector: selector})
	require.ErrorContains(t, err, "find router")
}
