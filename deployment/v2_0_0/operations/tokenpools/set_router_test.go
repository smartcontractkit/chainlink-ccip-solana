package tokenpools

import (
	"testing"

	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-ccip/deployment/utils/sequences"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations/optest"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/burnmint_token_pool"
)

func burnMintStateWithRouter(t *testing.T, owner, router solana.PublicKey) []byte {
	t.Helper()
	return encodeAccount(t, burnmint_token_pool.Account_State, burnmint_token_pool.State{
		Version: 1,
		Config:  burnmint_token_pool.BaseConfig{Owner: owner, Router: router},
	})
}

// TestSetRouter covers set_router's read-compare no-op, the owner==upgrade-authority guard, and the
// direct-vs-MCMS choice for BurnMint and LockRelease.
func TestSetRouter(t *testing.T) {
	newRouter := solana.NewWallet().PublicKey()
	timelock := solana.NewWallet().PublicKey()
	deployer := solana.NewWallet().PrivateKey

	tests := []struct {
		name             string
		upgradeAuthority solana.PublicKey
		poolOwner        solana.PublicKey
		poolRouter       solana.PublicKey
		poolStateFails   bool
		wantErr          string
		wantSent         bool
		wantBatch        bool
	}{
		{name: "router already set is a no-op", upgradeAuthority: deployer.PublicKey(), poolOwner: deployer.PublicKey(), poolRouter: newRouter},
		{name: "owner must be the upgrade authority", upgradeAuthority: timelock, poolOwner: deployer.PublicKey(), wantErr: "requires the pool owner"},
		{name: "deployer-owned and upgradeable is sent directly", upgradeAuthority: deployer.PublicKey(), poolOwner: deployer.PublicKey(), wantSent: true},
		{name: "timelock-owned and upgradeable is batched", upgradeAuthority: timelock, poolOwner: timelock, wantBatch: true},
		{name: "rpc failure is an error", upgradeAuthority: deployer.PublicKey(), poolOwner: deployer.PublicKey(), poolStateFails: true, wantErr: "failed to read pool config"},
	}
	ops := []struct {
		name string
		op   *operations.Operation[SetPoolRouterInput, sequences.OnChainOutput, cldf_solana.Chain]
	}{
		{"burnmint", SetRouterBurnMint},
		{"lockrelease", SetRouterLockRelease},
	}
	for _, tt := range tests {
		for _, o := range ops {
			t.Run(tt.name+"/"+o.name, func(t *testing.T) {
				f := newPoolFixture(t, tt.upgradeAuthority)
				stub := &rpcStub{accounts: f.programAccounts(), failing: map[solana.PublicKey]bool{}}
				stub.accounts[f.poolConfig] = stubAccount{owner: f.program, data: burnMintStateWithRouter(t, tt.poolOwner, tt.poolRouter)}
				if tt.poolStateFails {
					stub.failing[f.poolConfig] = true
				}
				var sent [][]solana.Instruction
				chain := opTestChain(t, stub.client(t), deployer, &sent)
				report, err := operations.ExecuteOperation(optest.NewBundle(t), o.op, chain, SetPoolRouterInput{
					TokenPool: f.program, TokenMint: f.mint, Router: newRouter,
				})
				if tt.wantErr != "" {
					require.ErrorContains(t, err, tt.wantErr)
					return
				}
				require.NoError(t, err)
				require.Equal(t, tt.wantSent, len(sent) == 1)
				require.Equal(t, tt.wantBatch, len(report.Output.BatchOps) == 1)
			})
		}
	}
}
