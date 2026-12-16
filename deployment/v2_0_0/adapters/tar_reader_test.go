package adapters

import (
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"

	chainsel "github.com/smartcontractkit/chain-selectors"
	cldf_chain "github.com/smartcontractkit/chainlink-deployments-framework/chain"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	"github.com/smartcontractkit/chainlink-deployments-framework/datastore"
	"github.com/smartcontractkit/chainlink-deployments-framework/deployment"

	routerops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/router"
)

// The Router is upgraded in place, so an in-place 2.x upgrade replaces the 2.0.0 ref. The reader must
// keep resolving afterwards; an exact version match would stop finding the Router.
func TestGetTokenAdminRegistryRefAfterInPlaceUpgrade(t *testing.T) {
	sel := chainsel.SOLANA_DEVNET.Selector
	programID := solana.NewWallet().PublicKey().String()

	env := func(versions ...string) deployment.Environment {
		ds := datastore.NewMemoryDataStore()
		for _, version := range versions {
			require.NoError(t, ds.Addresses().Add(datastore.AddressRef{
				ChainSelector: sel,
				Type:          datastore.ContractType(routerops.ContractType),
				Version:       semver.MustParse(version),
				Address:       programID,
			}))
		}
		return deployment.Environment{
			DataStore: ds.Seal(),
			BlockChains: cldf_chain.NewBlockChainsFromSlice([]cldf_chain.BlockChain{
				cldf_solana.Chain{Selector: sel},
			}),
		}
	}

	for _, version := range []string{"2.0.0", "2.0.1", "2.1.0"} {
		t.Run("router at "+version, func(t *testing.T) {
			ref, err := (&SolanaAdminRegistryManager{}).GetTokenAdminRegistryRef(env(version), sel)
			require.NoError(t, err)
			require.Equal(t, version, ref.Version.String())
			require.Equal(t, programID, ref.Address)
		})
	}

	// Mid-upgrade the old and new refs can coexist. The program ID is unchanged, so the newest version
	// wins and the adapter selection stays on the current 2.x line.
	t.Run("old and new refs coexist mid-upgrade, newest wins", func(t *testing.T) {
		ref, err := (&SolanaAdminRegistryManager{}).GetTokenAdminRegistryRef(env("2.0.0", "2.1.0"), sel)
		require.NoError(t, err)
		require.Equal(t, "2.1.0", ref.Version.String())
		require.Equal(t, programID, ref.Address)
	})

	t.Run("no router errors", func(t *testing.T) {
		_, err := (&SolanaAdminRegistryManager{}).GetTokenAdminRegistryRef(env(), sel)
		require.ErrorContains(t, err, "router not found")
	})
}
