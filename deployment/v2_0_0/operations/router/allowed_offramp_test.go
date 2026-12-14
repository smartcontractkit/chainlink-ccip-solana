package router

import (
	"testing"

	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/ccip_router"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/state"
)

func TestAllowedOfframpSizeMatchesBindings(t *testing.T) {
	data, err := (&ccip_router.AllowedOfframp{}).Marshal()
	require.NoError(t, err)
	require.Equal(t, AllowedOfframpSize, LegacyAllowedOfframpSize+len(data))
}

func TestMatchAllowedOfframps(t *testing.T) {
	router := solana.NewWallet().PublicKey()
	offRamp16 := solana.NewWallet().PublicKey()
	offRamp20 := solana.NewWallet().PublicKey()
	pda := func(selector uint64, offRamp solana.PublicKey) solana.PublicKey {
		p, err := state.FindAllowedOfframpPDA(selector, offRamp, router)
		require.NoError(t, err)
		return p
	}
	stray := solana.NewWallet().PublicKey() // matches no candidate

	legacy := []solana.PublicKey{pda(7, offRamp20), stray, pda(5, offRamp16), pda(5, offRamp20)}
	selectors := []uint64{1, 5, 7, 5, 9} // duplicates are fine
	offRamps := []solana.PublicKey{offRamp20, offRamp16, offRamp20}

	matched, unmatched, err := MatchAllowedOfframps(router, legacy, selectors, offRamps)
	require.NoError(t, err)

	want := []AllowedOfframpSeeds{
		{SourceChainSelector: 5, OffRamp: offRamp16},
		{SourceChainSelector: 5, OffRamp: offRamp20},
		{SourceChainSelector: 7, OffRamp: offRamp20},
	}
	if offRamp20.String() < offRamp16.String() {
		want[0], want[1] = want[1], want[0]
	}
	require.Equal(t, want, matched)
	require.Equal(t, []solana.PublicKey{stray}, unmatched)

	t.Run("nothing legacy", func(t *testing.T) {
		matched, unmatched, err := MatchAllowedOfframps(router, nil, selectors, offRamps)
		require.NoError(t, err)
		require.Empty(t, matched)
		require.Empty(t, unmatched)
	})

	t.Run("a PDA of another router doesn't match", func(t *testing.T) {
		otherRouter := solana.NewWallet().PublicKey()
		matched, unmatched, err := MatchAllowedOfframps(otherRouter, []solana.PublicKey{pda(5, offRamp16)}, selectors, offRamps)
		require.NoError(t, err)
		require.Empty(t, matched)
		require.Len(t, unmatched, 1)
	})
}

func TestNewUpgradeAllowedOfframpInstruction(t *testing.T) {
	router := solana.NewWallet().PublicKey()
	authority := solana.NewWallet().PublicKey()
	seeds := AllowedOfframpSeeds{SourceChainSelector: 42, OffRamp: solana.NewWallet().PublicKey()}

	ix, err := NewUpgradeAllowedOfframpInstruction(router, authority, seeds)
	require.NoError(t, err)
	require.Equal(t, router, ix.ProgramID(), "addresses the given router, not the bindings' program ID")

	configPDA, _, err := state.FindConfigPDA(router)
	require.NoError(t, err)
	allowedOfframpPDA, err := state.FindAllowedOfframpPDA(seeds.SourceChainSelector, seeds.OffRamp, router)
	require.NoError(t, err)
	eventAuthority, _, err := state.FindEventAuthorityPDA(router)
	require.NoError(t, err)

	accounts := ix.Accounts()
	keys := make([]solana.PublicKey, 0, len(accounts))
	for _, a := range accounts {
		keys = append(keys, a.PublicKey)
	}
	require.Equal(t, []solana.PublicKey{configPDA, allowedOfframpPDA, authority, solana.SystemProgramID, eventAuthority, router}, keys)
	require.True(t, accounts[1].IsWritable)
	require.True(t, accounts[2].IsSigner)
	require.True(t, accounts[2].IsWritable)

	data, err := ix.Data()
	require.NoError(t, err)
	require.Equal(t, ccip_router.Instruction_UpgradeAllowedOfframp[:], data[:8])
}
