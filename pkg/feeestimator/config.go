// Package feeestimator configures the Solana compute unit price estimator.
package feeestimator

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/smartcontractkit/chainlink-common/pkg/config"
	solconfig "github.com/smartcontractkit/chainlink-solana/pkg/solana/config"
)

const (
	Fixed        = "fixed"
	BlockHistory = "blockhistory"
)

// PriceReader returns the current price in micro-lamports per compute unit.
type PriceReader interface {
	BaseComputeUnitPrice() uint64
}

// Config specifies prices in micro-lamports per compute unit.
type Config struct {
	Mode                      string          `toml:"mode,omitempty"`
	ComputeUnitPriceMin       uint64          `toml:"compute_unit_price_min,omitempty"`
	ComputeUnitPriceMax       uint64          `toml:"compute_unit_price_max,omitempty"`
	ComputeUnitPriceDefault   uint64          `toml:"compute_unit_price_default,omitempty"`
	BlockHistorySize          uint64          `toml:"block_history_size,omitempty"`
	BlockHistoryPollPeriod    config.Duration `toml:"block_history_poll_period,omitempty"`
	BlockHistoryBatchLoadSize uint64          `toml:"block_history_batch_load_size,omitempty"`
}

// ApplyTo uses the CCIP price limits and history size with the Solana polling defaults.
func (c Config) ApplyTo(cfg *solconfig.TOMLConfig) error {
	mode := cmp.Or(strings.ToLower(c.Mode), BlockHistory)
	minPrice := cmp.Or(c.ComputeUnitPriceMin, 1)
	maxPrice := cmp.Or(c.ComputeUnitPriceMax, 500_000)

	if minPrice > maxPrice {
		return fmt.Errorf("minimum CU price %d exceeds maximum %d", minPrice, maxPrice)
	}

	switch mode {
	case Fixed:
		if c.ComputeUnitPriceDefault < minPrice || c.ComputeUnitPriceDefault > maxPrice {
			return fmt.Errorf("fixed CU price %d is outside [%d, %d]", c.ComputeUnitPriceDefault, minPrice, maxPrice)
		}
	case BlockHistory:
		historySize := cmp.Or(c.BlockHistorySize, 150)
		cfg.Chain.BlockHistorySize = &historySize
		if c.BlockHistoryPollPeriod.Duration() != 0 {
			cfg.Chain.BlockHistoryPollPeriod = &c.BlockHistoryPollPeriod
		}
		if c.BlockHistoryBatchLoadSize != 0 {
			cfg.Chain.BlockHistoryBatchLoadSize = &c.BlockHistoryBatchLoadSize
		}
	default:
		return fmt.Errorf("unknown fee estimator mode %q", mode)
	}

	cfg.Chain.FeeEstimatorMode = &mode
	cfg.Chain.ComputeUnitPriceMin = &minPrice
	cfg.Chain.ComputeUnitPriceMax = &maxPrice
	cfg.Chain.ComputeUnitPriceDefault = &c.ComputeUnitPriceDefault
	return nil
}
