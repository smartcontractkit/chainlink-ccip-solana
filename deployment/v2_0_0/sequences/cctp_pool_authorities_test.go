package sequences

import (
	"testing"

	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"

	cldf_ops "github.com/smartcontractkit/chainlink-deployments-framework/operations"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations/optest"

	cctpverifierops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/cctpverifier"
)

// An accept with an explicit admin shares a proposal with its transfer, so it builds with no RPC read:
// the chain has no client, and a read would panic.
func TestAcceptStorageLocationAdminBuildsWithoutRead(t *testing.T) {
	deployer := solana.NewWallet().PrivateKey
	chain := ownershipTestChains(&deployer, nil, nil).SolanaChains()[mcmsReaderTestSelector]
	program, admin := solana.NewWallet().PublicKey(), solana.NewWallet().PublicKey()

	out, err := cldf_ops.ExecuteOperation(optest.NewBundle(t), cctpverifierops.AcceptStorageLocationAdmin, chain, cctpverifierops.AcceptStorageLocationAdminParams{
		CctpVerifier:                 program,
		ProposedStorageLocationAdmin: admin,
	})
	require.NoError(t, err)
	require.Len(t, out.Output.BatchOps, 1)
	require.Len(t, out.Output.BatchOps[0].Transactions, 1)
	require.Equal(t, program.String(), out.Output.BatchOps[0].Transactions[0].To)
}
