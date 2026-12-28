package tokenpools

import (
	"math/big"
	"testing"

	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"

	tokenapi "github.com/smartcontractkit/chainlink-ccip/deployment/tokens"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations/optest"
)

// TestUpsertRateLimitsValidatesInput covers the v2 capacity/rate validations for both BurnMint and
// LockRelease. Every case fails before any RPC.
func TestUpsertRateLimitsValidatesInput(t *testing.T) {
	tooBig := new(big.Int).Lsh(big.NewInt(1), 64)
	pool := solana.NewWallet().PublicKey()
	base := func() RemoteChainConfig {
		return RemoteChainConfig{
			TokenPool:                 pool,
			TokenMint:                 pool,
			TokenProgramID:            pool,
			RemoteSelector:            1,
			InboundRateLimiterConfig:  tokenapi.RateLimiterConfig{Capacity: big.NewInt(100), Rate: big.NewInt(10)},
			OutboundRateLimiterConfig: tokenapi.RateLimiterConfig{Capacity: big.NewInt(100), Rate: big.NewInt(10)},
		}
	}
	tests := []struct {
		name string
		mut  func(*RemoteChainConfig)
		want string
	}{
		{"inbound capacity above uint64", func(c *RemoteChainConfig) { c.InboundRateLimiterConfig.Capacity = tooBig }, "invalid inbound capacity/inbound rate"},
		{"inbound rate above uint64", func(c *RemoteChainConfig) { c.InboundRateLimiterConfig.Rate = tooBig }, "invalid inbound capacity/inbound rate"},
		{"inbound rate above capacity", func(c *RemoteChainConfig) { c.InboundRateLimiterConfig.Rate = big.NewInt(200) }, "inbound rate > capacity"},
		{"outbound capacity above uint64", func(c *RemoteChainConfig) { c.OutboundRateLimiterConfig.Capacity = tooBig }, "invalid outbound capacity/outbound rate"},
		{"outbound rate above uint64", func(c *RemoteChainConfig) { c.OutboundRateLimiterConfig.Rate = tooBig }, "invalid outbound capacity/outbound rate"},
		{"outbound rate above capacity", func(c *RemoteChainConfig) { c.OutboundRateLimiterConfig.Rate = big.NewInt(200) }, "outbound rate > capacity"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := base()
			tc.mut(&input)
			_, err := operations.ExecuteOperation(optest.NewBundle(t), UpsertRateLimitsBurnMint, cldf_solana.Chain{Selector: 1}, input)
			require.ErrorContains(t, err, tc.want)
			_, err = operations.ExecuteOperation(optest.NewBundle(t), UpsertRateLimitsLockRelease, cldf_solana.Chain{Selector: 1}, input)
			require.ErrorContains(t, err, tc.want)
		})
	}
}
