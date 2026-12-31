package pricereader

import (
	"context"
	"math"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

type testEstimator struct{ price uint64 }

func (e *testEstimator) BaseComputeUnitPrice() uint64 { return e.price }

func TestGetGasPrice(t *testing.T) {
	for _, price := range []uint64{1, 50_000, 500_000, math.MaxUint64} {
		r := NewGasPriceReader(&testEstimator{price: price})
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
	r := NewGasPriceReader(&testEstimator{})
	_, err := r.GetGasPrice(t.Context())
	require.ErrorContains(t, err, "price is zero")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = r.GetGasPrice(ctx)
	require.ErrorIs(t, err, context.Canceled)
}

func TestGetGasPriceReadsCurrentEstimate(t *testing.T) {
	estimator := &testEstimator{price: 1}
	reader := NewGasPriceReader(estimator)
	first, err := reader.GetGasPrice(t.Context())
	require.NoError(t, err)
	estimator.price = 2
	second, err := reader.GetGasPrice(t.Context())
	require.NoError(t, err)
	require.Equal(t, "1000000000000000000000", first.ExecutionFee.ToInt().String())
	require.Equal(t, "2000000000000000000000", second.ExecutionFee.ToInt().String())
}
