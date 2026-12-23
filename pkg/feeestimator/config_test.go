package feeestimator

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-common/pkg/config"
	solconfig "github.com/smartcontractkit/chainlink-solana/pkg/solana/config"
)

func TestApplyTo(t *testing.T) {
	cfg := solconfig.Defaults()
	cfg.SetDefaults()
	require.NoError(t, (Config{}).ApplyTo(&cfg))
	require.Equal(t, BlockHistory, cfg.FeeEstimatorMode())
	require.Equal(t, uint64(1), cfg.ComputeUnitPriceMin())
	require.Equal(t, uint64(500_000), cfg.ComputeUnitPriceMax())
	require.Zero(t, cfg.ComputeUnitPriceDefault())
	require.Equal(t, uint64(150), cfg.BlockHistorySize())
	require.Equal(t, 5*time.Second, cfg.BlockHistoryPollPeriod())
	require.Equal(t, uint64(20), cfg.BlockHistoryBatchLoadSize())

	overrides := Config{
		Mode: "BlockHistory", ComputeUnitPriceMin: 5, ComputeUnitPriceMax: 100, ComputeUnitPriceDefault: 10,
		BlockHistorySize: 50, BlockHistoryPollPeriod: *config.MustNewDuration(time.Second), BlockHistoryBatchLoadSize: 8,
	}
	require.NoError(t, overrides.ApplyTo(&cfg))
	require.Equal(t, BlockHistory, cfg.FeeEstimatorMode())
	require.Equal(t, uint64(5), cfg.ComputeUnitPriceMin())
	require.Equal(t, uint64(100), cfg.ComputeUnitPriceMax())
	require.Equal(t, uint64(10), cfg.ComputeUnitPriceDefault())
	require.Equal(t, uint64(50), cfg.BlockHistorySize())
	require.Equal(t, time.Second, cfg.BlockHistoryPollPeriod())
	require.Equal(t, uint64(8), cfg.BlockHistoryBatchLoadSize())
}

func TestInvalidConfig(t *testing.T) {
	for _, c := range []Config{
		{Mode: "other"},
		{ComputeUnitPriceMin: 10, ComputeUnitPriceMax: 9},
		{Mode: Fixed},
		{Mode: Fixed, ComputeUnitPriceDefault: 500_001},
	} {
		cfg := solconfig.Defaults()
		require.Error(t, c.ApplyTo(&cfg))
	}
}
