// Package pricereader provides Solana price readers for CCV.
package pricereader

import (
	"context"
	"errors"
	"math/big"

	"github.com/smartcontractkit/chainlink-ccv/pkg/chainaccess"
	"github.com/smartcontractkit/chainlink-ccv/protocol"
)

var _ chainaccess.GasPriceReader = (*GasPriceReader)(nil)

// One SOL contains 10^15 micro-lamports. CCV uses 10^36 units per SOL.
var microLamportScale = new(big.Int).Exp(big.NewInt(10), big.NewInt(21), nil)

type ComputeUnitPriceReader interface {
	BaseComputeUnitPrice() uint64
}

type GasPriceReader struct {
	estimator ComputeUnitPriceReader
}

func NewGasPriceReader(estimator ComputeUnitPriceReader) *GasPriceReader {
	return &GasPriceReader{estimator: estimator}
}

func (r *GasPriceReader) GetGasPrice(ctx context.Context) (protocol.NativeGasPrice, error) {
	if err := ctx.Err(); err != nil {
		return protocol.NativeGasPrice{}, err
	}
	price := r.estimator.BaseComputeUnitPrice()
	if price == 0 {
		return protocol.NativeGasPrice{}, errors.New("the compute unit price is zero")
	}
	execution := new(big.Int).SetUint64(price)
	execution.Mul(execution, microLamportScale)
	return protocol.NativeGasPrice{
		ExecutionFee: (*protocol.WholeNativeTokenPerGasUnit)(execution),
		DAFee:        new(protocol.WholeNativeTokenPerGasUnit),
	}, nil
}
