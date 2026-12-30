package sequences

import (
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/stretchr/testify/require"

	tokenapi "github.com/smartcontractkit/chainlink-ccip/deployment/tokens"
	cldf_chain "github.com/smartcontractkit/chainlink-deployments-framework/chain"
	"github.com/smartcontractkit/chainlink-deployments-framework/datastore"
	cldf_ops "github.com/smartcontractkit/chainlink-deployments-framework/operations"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations/optest"
)

// Without a TokenPoolVersion the gate resolves the version from the pool type's refs at this address. An
// address holding both a 1.x and a 2.x instance does not identify the pool, and taking the latest would set
// interface_version=2 on a legacy pool, so it must be refused before anything is written. No chains are
// provided, so reaching past the resolution fails on the chain lookup instead.
func TestConfigureTokenForTransfersPoolVersionFallback(t *testing.T) {
	const selector = uint64(16423721717087811551)
	const pool = "41FGToCmdaWa1dgZLKFAjvmx6e6AjVTX7SVRibvsMGVB"
	const poolType = "BurnMintTokenPool"

	apply := func(versions ...string) error {
		ds := datastore.NewMemoryDataStore()
		for _, version := range versions {
			require.NoError(t, ds.Addresses().Add(datastore.AddressRef{
				ChainSelector: selector,
				Type:          datastore.ContractType(poolType),
				Version:       semver.MustParse(version),
				Qualifier:     "pool",
				Address:       pool,
			}))
		}
		_, err := cldf_ops.ExecuteSequence(
			optest.NewBundle(t), (&SolanaAdapter{}).ConfigureTokenForTransfersSequence(),
			cldf_chain.NewBlockChains(nil),
			tokenapi.ConfigureTokenForTransfersInput{
				ChainSelector:     selector,
				TokenPoolAddress:  pool,
				PoolType:          poolType,
				ExistingDataStore: ds.Seal(),
			})
		return err
	}

	t.Run("several versions at one address are refused", func(t *testing.T) {
		err := apply("1.6.1", "2.0.0")
		require.ErrorContains(t, err, "does not identify the pool instance")
		require.ErrorContains(t, err, "1.6.1, 2.0.0")
	})

	t.Run("no versioned ref at the address is refused", func(t *testing.T) {
		err := apply()
		require.ErrorContains(t, err, "no BurnMintTokenPool pool ref with a version found")
	})

	t.Run("a single version is accepted", func(t *testing.T) {
		err := apply("2.1.0")
		require.ErrorContains(t, err, "not defined") // past the resolution, at the chain lookup
	})
}
