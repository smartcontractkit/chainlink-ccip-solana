package pricereader

import (
	"context"
	"math"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

type testPrice uint64

func (p testPrice) BaseComputeUnitPrice() uint64 { return uint64(p) }

func TestGetGasPrice(t *testing.T) {
	for _, price := range []uint64{1, 50_000, 500_000, math.MaxUint64} {
		r := NewGasPriceReader(testPrice(price))
		got, err := r.GetGasPrice(t.Context())
		require.NoError(t, err)
		want := strconv.FormatUint(price, 10) + "000000000000000000000"
		require.Equal(t, want, got.ExecutionFee.ToInt().String())
		require.Zero(t, got.DAFee.ToInt().Sign())

		got.ExecutionFee.ToInt().SetInt64(0)
		got.DAFee.ToInt().SetInt64(1)
		next, err := r.GetGasPrice(t.Context())
		require.NoError(t, err)
		require.Equal(t, want, next.ExecutionFee.ToInt().String())
		require.Zero(t, next.DAFee.ToInt().Sign())
	}
}

func TestGetGasPriceErrors(t *testing.T) {
	r := NewGasPriceReader(testPrice(0))
	_, err := r.GetGasPrice(t.Context())
	require.ErrorContains(t, err, "price is zero")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = r.GetGasPrice(ctx)
	require.ErrorIs(t, err, context.Canceled)
}
