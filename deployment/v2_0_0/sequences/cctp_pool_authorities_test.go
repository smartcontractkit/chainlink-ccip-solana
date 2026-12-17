package sequences

import (
	"testing"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-ccip/deployment/utils/sequences"
	cldf_ops "github.com/smartcontractkit/chainlink-deployments-framework/operations"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations/optest"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/cctp_token_pool"
	cctpverifierops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/cctpverifier"
)

// An accept with an explicit admin shares a proposal with its transfer, so it builds while the old admin
// still holds the role, and skips on a re-run once the new admin holds it.
func TestAcceptStorageLocationAdminSkipsWhenHeld(t *testing.T) {
	deployer := solana.NewWallet().PrivateKey
	program, admin := solana.NewWallet().PublicKey(), solana.NewWallet().PublicKey()
	accept := func(holder solana.PublicKey) sequences.OnChainOutput {
		data, err := bin.MarshalBorsh(cctp_token_pool.Config{StorageLocationAdmin: holder})
		require.NoError(t, err)
		chain := ownershipTestChains(&deployer, rpcStub(t, append(cctp_token_pool.Account_Config[:], data...), program), nil).SolanaChains()[mcmsReaderTestSelector]
		out, err := cldf_ops.ExecuteOperation(optest.NewBundle(t), cctpverifierops.AcceptStorageLocationAdmin, chain, cctpverifierops.AcceptStorageLocationAdminParams{
			CctpVerifier:                 program,
			ProposedStorageLocationAdmin: admin,
		})
		require.NoError(t, err)
		return out.Output
	}

	built := accept(deployer.PublicKey())
	require.Len(t, built.BatchOps, 1)
	require.Len(t, built.BatchOps[0].Transactions, 1)
	require.Equal(t, program.String(), built.BatchOps[0].Transactions[0].To)

	require.Empty(t, accept(admin).BatchOps)
}
