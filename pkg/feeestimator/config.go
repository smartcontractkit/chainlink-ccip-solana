// Package feeestimator configures the Solana compute unit price estimator.
package feeestimator

import (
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
	c.Mode = strings.ToLower(c.Mode)
	if c.Mode == "" {
		c.Mode = BlockHistory
	}
	if c.ComputeUnitPriceMin == 0 {
		c.ComputeUnitPriceMin = 1
	}
	if c.ComputeUnitPriceMax == 0 {
		c.ComputeUnitPriceMax = 500_000
	}
	if c.ComputeUnitPriceMin > c.ComputeUnitPriceMax {
		return fmt.Errorf("minimum CU price %d exceeds maximum %d", c.ComputeUnitPriceMin, c.ComputeUnitPriceMax)
	}
	switch c.Mode {
	case Fixed:
		if c.ComputeUnitPriceDefault < c.ComputeUnitPriceMin || c.ComputeUnitPriceDefault > c.ComputeUnitPriceMax {
			return fmt.Errorf("fixed CU price %d is outside [%d, %d]", c.ComputeUnitPriceDefault, c.ComputeUnitPriceMin, c.ComputeUnitPriceMax)
		}
	case BlockHistory:
		if c.BlockHistorySize == 0 {
			c.BlockHistorySize = 150
		}
		cfg.Chain.BlockHistorySize = &c.BlockHistorySize
		if c.BlockHistoryPollPeriod.Duration() != 0 {
			cfg.Chain.BlockHistoryPollPeriod = &c.BlockHistoryPollPeriod
		}
		if c.BlockHistoryBatchLoadSize != 0 {
			cfg.Chain.BlockHistoryBatchLoadSize = &c.BlockHistoryBatchLoadSize
		}
	default:
		return fmt.Errorf("unknown fee estimator mode %q", c.Mode)
	}
	cfg.Chain.FeeEstimatorMode = &c.Mode
	cfg.Chain.ComputeUnitPriceMin = &c.ComputeUnitPriceMin
	cfg.Chain.ComputeUnitPriceMax = &c.ComputeUnitPriceMax
	cfg.Chain.ComputeUnitPriceDefault = &c.ComputeUnitPriceDefault
	return nil
}
