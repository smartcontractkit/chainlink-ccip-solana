package contracts

import (
	"testing"

	"github.com/gagliardetto/solana-go"
	addresslookuptable "github.com/gagliardetto/solana-go/programs/address-lookup-table"
	"github.com/gagliardetto/solana-go/programs/system"
	"github.com/gagliardetto/solana-go/rpc"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/tests/testutils"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/common"
)

func TestSVMLookupTables(t *testing.T) {
	ctx := t.Context()
	url := testutils.SetupLocalSolNode(t)
	c := rpc.New(url)

	sender, err := solana.NewRandomPrivateKey()
	require.NoError(t, err)
	require.NoError(t, testutils.FundAccounts(ctx, []solana.PrivateKey{sender}, c))

	// transfer instructions
	pubkeys := make(solana.PublicKeySlice, 0, 32)
	instructions := make([]solana.Instruction, 0, 32)
	for range 32 {
		k, kerr := solana.NewRandomPrivateKey()
		require.NoError(t, kerr)
		pubkeys = append(pubkeys, k.PublicKey())
		instructions = append(instructions, system.NewTransferInstruction(1_000_000_000, sender.PublicKey(), k.PublicKey()).Build())
	}

	// Use two separate tables and leave additional addresses outside the tables.
	table0, err := common.SetupLookupTable(ctx, c, sender, pubkeys[0:15])
	require.NoError(t, err)
	entries := pubkeys[15:30:30]
	entries = append(entries, solana.SystemProgramID)
	table1, err := common.SetupLookupTable(ctx, c, sender, entries)
	require.NoError(t, err)
	require.NotEqual(t, table0, table1)

	opts := &rpc.GetAccountInfoOpts{Commitment: rpc.CommitmentFinalized}
	t0data, err := addresslookuptable.GetAddressLookupTableStateWithOpts(ctx, c, table0, opts)
	require.NoError(t, err)
	require.Equal(t, pubkeys[:15], t0data.Addresses)
	t1data, err := addresslookuptable.GetAddressLookupTableStateWithOpts(ctx, c, table1, opts)
	require.NoError(t, err)
	require.Equal(t, entries, t1data.Addresses)

	// tx should fail without lookup tables (too large)
	blockhash, err := c.GetLatestBlockhash(ctx, rpc.CommitmentFinalized)
	require.NoError(t, err)
	tx, err := solana.NewTransaction(
		instructions,
		blockhash.Value.Blockhash,
		solana.TransactionPayer(sender.PublicKey()),
	)
	require.NoError(t, err)
	_, err = tx.Sign(func(_ solana.PublicKey) *solana.PrivateKey {
		return &sender
	})
	require.NoError(t, err)
	_, err = c.SendTransactionWithOpts(ctx, tx, rpc.TransactionOpts{
		PreflightCommitment: rpc.CommitmentProcessed,
	})
	require.ErrorContains(t, err, "VersionedTransaction too large: 2312 bytes")

	// The same instructions fit once the table entries are available.
	tx, err = solana.NewTransaction(
		instructions,
		blockhash.Value.Blockhash,
		solana.TransactionAddressTables(map[solana.PublicKey]solana.PublicKeySlice{
			table0: t0data.Addresses,
			table1: t1data.Addresses,
		}),
		solana.TransactionPayer(sender.PublicKey()),
	)
	require.NoError(t, err)
	_, err = tx.Sign(func(_ solana.PublicKey) *solana.PrivateKey {
		return &sender
	})
	require.NoError(t, err)
	_, err = c.SendTransactionWithOpts(ctx, tx, rpc.TransactionOpts{
		PreflightCommitment: rpc.CommitmentProcessed,
	})
	require.NoError(t, err)
}
