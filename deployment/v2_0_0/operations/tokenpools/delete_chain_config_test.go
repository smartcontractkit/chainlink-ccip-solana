package tokenpools

import (
	"testing"

	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-ccip/deployment/utils/sequences"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations/optest"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/cctp_token_pool"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/lombard_token_pool"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/tokens"
)

// CCTP and Lombard chain configs start with an extra version byte, so they must be encoded with their
// own binding. Decoding them with the BurnMint binding would misread every field.
func cctpChainConfig(t *testing.T) []byte {
	t.Helper()
	var base cctp_token_pool.BaseChain
	require.NoError(t, reencodeBorsh(testBaseChain(), &base))
	return encodeAccount(t, cctp_token_pool.Account_ChainConfig, cctp_token_pool.ChainConfig{Version: 1, Base: base})
}

func lombardChainConfig(t *testing.T) []byte {
	t.Helper()
	var base lombard_token_pool.BaseChain
	require.NoError(t, reencodeBorsh(testBaseChain(), &base))
	return encodeAccount(t, lombard_token_pool.Account_ChainConfig, lombard_token_pool.ChainConfig{Version: 1, Base: base})
}

// TestDeleteChainConfig covers the wipe op for every pool type: an absent config is a no-op, a present
// one is deleted. Each pool type is encoded with its own binding so the version-byte layout is covered.
func TestDeleteChainConfig(t *testing.T) {
	deployer := solana.NewWallet().PrivateKey
	const remoteSelector uint64 = 16015286601757825753

	ops := []struct {
		name     string
		op       *operations.Operation[DeleteChainConfigInput, sequences.OnChainOutput, cldf_solana.Chain]
		chainCfg func(t *testing.T) []byte
	}{
		{"burnmint", DeleteChainConfigBurnMint, func(t *testing.T) []byte { return burnMintChainConfig(t, []byte{1}) }},
		{"lockrelease", DeleteChainConfigLockRelease, func(t *testing.T) []byte { return burnMintChainConfig(t, []byte{1}) }},
		{"cctp", DeleteChainConfigCctp, cctpChainConfig},
		{"lombard", DeleteChainConfigLombard, lombardChainConfig},
	}

	for _, o := range ops {
		for _, absent := range []bool{false, true} {
			name := "present is deleted"
			if absent {
				name = "absent is a no-op"
			}
			t.Run(o.name+"/"+name, func(t *testing.T) {
				f := newPoolFixture(t, deployer.PublicKey())
				stub := &rpcStub{accounts: f.programAccounts(), failing: map[solana.PublicKey]bool{}}
				stub.accounts[f.poolConfig] = stubAccount{owner: f.program, data: burnMintState(t, deployer.PublicKey(), solana.PublicKey{})}
				if !absent {
					pda, _, err := tokens.TokenPoolChainConfigPDA(remoteSelector, f.mint, f.program)
					require.NoError(t, err)
					stub.accounts[pda] = stubAccount{owner: f.program, data: o.chainCfg(t)}
				}
				var sent [][]solana.Instruction
				chain := opTestChain(t, stub.client(t), deployer, &sent)
				_, err := operations.ExecuteOperation(optest.NewBundle(t), o.op, chain, DeleteChainConfigInput{
					TokenPool: f.program, TokenMint: f.mint, RemoteSelector: remoteSelector,
				})
				require.NoError(t, err)
				require.Equal(t, !absent, len(sent) == 1)
			})
		}
	}
}
