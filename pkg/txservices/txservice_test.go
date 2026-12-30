package txservices

import (
	"context"
	"testing"
	"time"

	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-common/keystore"
	txmmocks "github.com/smartcontractkit/chainlink-solana/pkg/solana/txm/mocks"
	txmutils "github.com/smartcontractkit/chainlink-solana/pkg/solana/txm/utils"

	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/feeestimator"
)

func TestTXMFeeConfig(t *testing.T) {
	cfg := newTXMConfig(DefaultConfig())
	require.Equal(t, feeestimator.Fixed, cfg.FeeEstimatorMode())
	require.Zero(t, cfg.FeeBumpPeriod())
	require.False(t, cfg.TxExpirationRebroadcast())
	_, err := New(t.Context(), Params{})
	require.ErrorContains(t, err, "fee estimator is required")
}

type testPrice uint64

func (p testPrice) BaseComputeUnitPrice() uint64 { return uint64(p) }

func TestFeePayerReturnsCopy(t *testing.T) {
	t.Parallel()
	payer := solana.NewWallet().PublicKey()
	svc := &TxServices{feePayer: payer}
	got := svc.FeePayer()
	got[0] ^= 1
	require.NotEqual(t, got, svc.FeePayer())
	require.Equal(t, payer, svc.FeePayer())
}

func TestEnqueueOverridesCallerPriceAndFeeBump(t *testing.T) {
	t.Parallel()
	manager := txmmocks.NewTxManager(t)
	payer := solana.NewWallet().PublicKey()
	tx := &solana.Transaction{}
	id := "test"
	var got txmutils.TxConfig
	manager.EXPECT().Enqueue(mock.Anything, payer.String(), tx, &id, uint64(42), mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, _ string, _ *solana.Transaction, _ *string, _ uint64, opts ...txmutils.SetTxConfig) error {
			for _, opt := range opts {
				opt(&got)
			}
			return nil
		}).Once()
	svc := &TxServices{manager: manager, feePayer: payer, feeEstimator: testPrice(50_000)}
	err := svc.Enqueue(t.Context(), tx, &id, 42, func(cfg *txmutils.TxConfig) {
		cfg.BaseComputeUnitPrice = 1
		cfg.ComputeUnitPriceMin = 2
		cfg.ComputeUnitPriceMax = 3
		cfg.FeeBumpPeriod = time.Second
		cfg.ComputeUnitLimit = 200_000
	})
	require.NoError(t, err)
	require.Equal(t, uint64(50_000), got.BaseComputeUnitPrice)
	require.Equal(t, got.BaseComputeUnitPrice, got.ComputeUnitPriceMin)
	require.Equal(t, got.BaseComputeUnitPrice, got.ComputeUnitPriceMax)
	require.Zero(t, got.FeeBumpPeriod)
	require.Equal(t, uint32(200_000), got.ComputeUnitLimit)
}

const testKeyName = "solana/tx/test"

func newTestTransmitterKeystore(t *testing.T) keystore.Keystore {
	t.Helper()
	ctx := context.Background()
	ks, err := keystore.LoadKeystore(ctx, keystore.NewMemoryStorage(), "test-password", keystore.WithScryptParams(keystore.FastScryptParams))
	require.NoError(t, err)
	_, err = ks.CreateKeys(ctx, keystore.CreateKeysRequest{
		Keys: []keystore.CreateKeyRequest{{
			KeyName: testKeyName,
			KeyType: keystore.Ed25519,
		}},
	})
	require.NoError(t, err)
	return ks
}

func TestLoadTransmitterKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ks := newTestTransmitterKeystore(t)

	pubkey, coreKs, err := loadTransmitterKey(ctx, ks, testKeyName)
	require.NoError(t, err)
	require.False(t, pubkey.IsZero())

	accounts, err := coreKs.Accounts(ctx)
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	require.Equal(t, pubkey.String(), accounts[0])

	data := []byte("test message to sign")
	coreSig, err := coreKs.Sign(ctx, pubkey.String(), data)
	require.NoError(t, err)
	require.True(t, pubkey.Verify(data, solana.SignatureFromBytes(coreSig)))
}

func TestLoadTransmitterKey_unknownKeyName(t *testing.T) {
	t.Parallel()
	_, _, err := loadTransmitterKey(context.Background(), newTestTransmitterKeystore(t), "missing/key")
	require.Error(t, err)
}
