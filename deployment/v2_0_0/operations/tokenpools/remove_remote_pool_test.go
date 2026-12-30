package tokenpools

import (
	"bytes"
	"testing"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-ccip/deployment/utils/sequences"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations/optest"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/burnmint_token_pool"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/cctp_token_pool"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/lombard_token_pool"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/tokens"
)

func testBaseChain() burnmint_token_pool.BaseChain {
	return burnmint_token_pool.BaseChain{
		Remote: burnmint_token_pool.RemoteConfig{
			PoolAddresses: []burnmint_token_pool.RemoteAddress{{Address: []byte{1, 2}}, {Address: []byte{3}}},
			TokenAddress:  burnmint_token_pool.RemoteAddress{Address: []byte{4, 5, 6}},
			Decimals:      6,
		},
		InboundRateLimit: burnmint_token_pool.RateLimitTokenBucket{
			Tokens: 10, LastUpdated: 11,
			Cfg: burnmint_token_pool.RateLimitConfig{Enabled: true, Capacity: 100, Rate: 1},
		},
		OutboundRateLimit: burnmint_token_pool.RateLimitTokenBucket{
			Tokens: 20, LastUpdated: 21,
			Cfg: burnmint_token_pool.RateLimitConfig{Enabled: true, Capacity: 200, Rate: 2},
		},
	}
}

// The CCTP and Lombard chain configs start with a version byte, so decoding them as a BurnMint
// BaseChain directly would be off by one. Decoding with their own binding and converting the base
// must give back the same BaseChain.
func TestReencodeBorsh_ChainConfigBase(t *testing.T) {
	want := testBaseChain()

	var cctpBase cctp_token_pool.BaseChain
	require.NoError(t, reencodeBorsh(want, &cctpBase))
	cctpAccount := encodeBorsh(t, cctp_token_pool.ChainConfig{Version: 1, Base: cctpBase})
	var cctpCfg cctp_token_pool.ChainConfig
	require.NoError(t, bin.NewBorshDecoder(cctpAccount).Decode(&cctpCfg))
	var gotCctp burnmint_token_pool.BaseChain
	require.NoError(t, reencodeBorsh(cctpCfg.Base, &gotCctp))
	assert.Equal(t, want, gotCctp)

	var lombardBase lombard_token_pool.BaseChain
	require.NoError(t, reencodeBorsh(want, &lombardBase))
	lombardAccount := encodeBorsh(t, lombard_token_pool.ChainConfig{Version: 1, Base: lombardBase})
	var lombardCfg lombard_token_pool.ChainConfig
	require.NoError(t, bin.NewBorshDecoder(lombardAccount).Decode(&lombardCfg))
	var gotLombard burnmint_token_pool.BaseChain
	require.NoError(t, reencodeBorsh(lombardCfg.Base, &gotLombard))
	assert.Equal(t, want, gotLombard)

	// Guard: the BurnMint binding alone misreads a CCTP chain config.
	var misread burnmint_token_pool.BaseChain
	if err := bin.NewBorshDecoder(cctpAccount).Decode(&misread); err == nil {
		assert.NotEqual(t, want, misread)
	}
}

func TestReencodeBorsh_RemoteConfig(t *testing.T) {
	want := testBaseChain().Remote

	var cctpCfg cctp_token_pool.RemoteConfig
	require.NoError(t, reencodeBorsh(want, &cctpCfg))
	assert.Equal(t, want.Decimals, cctpCfg.Decimals)
	require.Len(t, cctpCfg.PoolAddresses, 2)
	assert.Equal(t, want.PoolAddresses[1].Address, cctpCfg.PoolAddresses[1].Address)

	var lombardCfg lombard_token_pool.RemoteConfig
	require.NoError(t, reencodeBorsh(want, &lombardCfg))
	assert.Equal(t, want.TokenAddress.Address, lombardCfg.TokenAddress.Address)
}

func encodeBorsh(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, bin.NewBorshEncoder(&buf).Encode(v))
	return buf.Bytes()
}

// TestRemoveRemotePoolIdempotency covers the v1.6-parity skip behavior: a missing chain config or an
// already-absent target is a no-op, not an error.
func TestRemoveRemotePoolIdempotency(t *testing.T) {
	const remoteSelector uint64 = 16015286601757825753

	deployer := solana.NewWallet().PrivateKey

	tests := []struct {
		name     string
		chainCfg []byte // nil leaves the chain config account missing
		targets  [][]byte
		wantSent bool
	}{
		{name: "chain config absent is a no-op", chainCfg: nil, targets: [][]byte{{1}}},
		{name: "target already absent is a no-op", chainCfg: burnMintChainConfig(t, []byte{2}), targets: [][]byte{{1}}},
		{name: "target present is removed", chainCfg: burnMintChainConfig(t, []byte{1}, []byte{2}), targets: [][]byte{{1}}, wantSent: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, op := range []*operations.Operation[RemoveRemotePoolInput, sequences.OnChainOutput, cldf_solana.Chain]{
				RemoveRemotePoolBurnMint, RemoveRemotePoolLockRelease,
			} {
				f := newPoolFixture(t, deployer.PublicKey())
				stub := &rpcStub{accounts: f.programAccounts(), failing: map[solana.PublicKey]bool{}}
				stub.accounts[f.poolConfig] = stubAccount{owner: f.program, data: burnMintState(t, deployer.PublicKey(), solana.PublicKey{})}
				if tt.chainCfg != nil {
					pda, _, err := tokens.TokenPoolChainConfigPDA(remoteSelector, f.mint, f.program)
					require.NoError(t, err)
					stub.accounts[pda] = stubAccount{owner: f.program, data: tt.chainCfg}
				}
				var sent [][]solana.Instruction
				chain := opTestChain(t, stub.client(t), deployer, &sent)
				_, err := operations.ExecuteOperation(optest.NewBundle(t), op, chain, RemoveRemotePoolInput{
					TokenPool: f.program, TokenMint: f.mint, RemoteSelector: remoteSelector, RemotePoolAddresses: tt.targets,
				})
				require.NoError(t, err)
				require.Equal(t, tt.wantSent, len(sent) == 1)
			}
		})
	}
}
