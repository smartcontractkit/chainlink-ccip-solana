package sequences

import (
	"testing"

	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/cctp_token_pool"
)

func TestCCTPPoolAuthoritiesRequirePending(t *testing.T) {
	deployer, timelock, other := solana.NewWallet().PublicKey(), solana.NewWallet().PublicKey(), solana.NewWallet().PublicKey()
	heldBy := func(holder solana.PublicKey) CCTPPoolAuthorities {
		return CCTPPoolAuthorities{
			Pool:     cctp_token_pool.BaseConfig{Owner: holder, RateLimitAdmin: holder},
			Verifier: cctp_token_pool.Config{Owner: holder, AllowlistAdmin: holder, StorageLocationAdmin: holder},
		}
	}
	pending := heldBy(deployer)
	pending.Pool.RateLimitAdmin = timelock
	pending.Verifier.AllowlistAdmin = timelock
	pending.Pool.ProposedOwner = timelock
	pending.Verifier.ProposedOwner = timelock
	pending.Verifier.ProposedStorageLocationAdmin = timelock

	require.NoError(t, pending.RequirePending(timelock))
	require.NoError(t, heldBy(timelock).RequirePending(timelock), "a repeated accept is valid")
	require.ErrorContains(t, heldBy(deployer).RequirePending(timelock), "rate-limit admin", "nothing was transferred")

	allowlistNotSet := pending
	allowlistNotSet.Verifier.AllowlistAdmin = deployer
	require.ErrorContains(t, allowlistNotSet.RequirePending(timelock), "allowlist admin")

	noProposal := heldBy(timelock)
	noProposal.Verifier.Owner = deployer
	require.ErrorContains(t, noProposal.RequirePending(timelock), "verifier owner")

	otherPending := pending
	otherPending.Verifier.ProposedStorageLocationAdmin = other
	require.ErrorContains(t, otherPending.RequirePending(timelock), "storage-location admin")
}
