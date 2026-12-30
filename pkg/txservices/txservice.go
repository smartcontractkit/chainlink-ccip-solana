package txservices

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gagliardetto/solana-go"

	"github.com/smartcontractkit/chainlink-common/keystore"
	commonconfig "github.com/smartcontractkit/chainlink-common/pkg/config"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	"github.com/smartcontractkit/chainlink-common/pkg/services"
	commontypes "github.com/smartcontractkit/chainlink-common/pkg/types"
	"github.com/smartcontractkit/chainlink-common/pkg/types/core"
	solconfig "github.com/smartcontractkit/chainlink-solana/pkg/solana/config"
	solkeys "github.com/smartcontractkit/chainlink-solana/pkg/solana/keys"
	"github.com/smartcontractkit/chainlink-solana/pkg/solana/monitor"
	soltxm "github.com/smartcontractkit/chainlink-solana/pkg/solana/txm"
	txmutils "github.com/smartcontractkit/chainlink-solana/pkg/solana/txm/utils"
	"github.com/smartcontractkit/chainlink-solana/pkg/solana/utils"

	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/feeestimator"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/solanarpc"
)

// TxServices holds the transaction manager and balance monitor for one signing key.
type TxServices struct {
	cfg            BufferedConfig
	manager        soltxm.TxManager
	feePayer       solana.PublicKey
	feeEstimator   feeestimator.PriceReader
	balanceMonitor services.Service
	closeOnce      sync.Once
	closeErr       error
}

type Params struct {
	Lggr         logger.Logger
	ChainID      string
	RPC          *solanarpc.Client
	Keystore     keystore.Keystore
	KeyName      string
	Config       Config
	FeeEstimator feeestimator.PriceReader
}

func newTXMConfig(cfg Config) *solconfig.TOMLConfig {
	tomlCfg := solconfig.Defaults()
	// The chainlink-solana TXM creates its own estimator. Keep it fixed to avoid a second block history poller.
	// TxServices.Enqueue overrides the TXM default with the shared estimate for each transaction.
	tomlCfg.Chain.FeeEstimatorMode = new(feeestimator.Fixed)
	// Disable replacement on expiration. The TXM handles chain reorganizations separately.
	tomlCfg.Chain.TxExpirationRebroadcast = new(false)
	// A fee bump creates a new signature. Both versions can land and incur fees.
	// Buffer cleanup also requires that no other version can still write to the buffer.
	tomlCfg.Chain.FeeBumpPeriod = commonconfig.MustNewDuration(0)
	tomlCfg.Chain.TxRetentionTimeout = &cfg.TxRetentionTimeout
	tomlCfg.Chain.BalancePollPeriod = commonconfig.MustNewDuration(time.Minute)
	return &tomlCfg
}

func New(ctx context.Context, p Params) (*TxServices, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg := p.Config.WithDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid transmitter config: %w", err)
	}
	if p.FeeEstimator == nil {
		return nil, errors.New("fee estimator is required")
	}
	if p.Keystore == nil {
		return nil, errors.New("keystore is required")
	}

	if p.RPC == nil {
		return nil, errors.New("rpc is required")
	}

	if strings.TrimSpace(p.KeyName) == "" {
		return nil, errors.New("signing key name is required")
	}

	feePayerPubKey, ks, err := loadTransmitterKey(ctx, p.Keystore, p.KeyName)
	if err != nil {
		return nil, err
	}

	tomlCfg := newTXMConfig(cfg)
	txmInst, err := soltxm.NewTxm(p.ChainID, utils.NewOnceLoader(p.RPC.Select), p.RPC.Send, tomlCfg, ks, p.Lggr)
	if err != nil {
		return nil, fmt.Errorf("new txm: %w", err)
	}
	balanceMonitor, err := monitor.NewBalanceMonitor(p.ChainID, tomlCfg, p.Lggr, ks,
		utils.NewOnceLoader(func(ctx context.Context) (monitor.BalanceClient, error) { return p.RPC.Select(ctx) }))
	if err != nil {
		return nil, fmt.Errorf("new balance monitor: %w", err)
	}
	if err = errors.Join(txmInst.Start(ctx), balanceMonitor.Start(ctx), ctx.Err()); err != nil {
		// Close to release resources from Start before returning.
		if cerr := errors.Join(balanceMonitor.Close(), txmInst.Close()); cerr != nil {
			p.Lggr.Warnw("failed to close txm and balance monitor after startup failed", "error", cerr)
		}
		return nil, fmt.Errorf("start transaction services: %w", err)
	}

	return &TxServices{
		manager:        txmInst,
		balanceMonitor: balanceMonitor,
		feePayer:       feePayerPubKey,
		feeEstimator:   p.FeeEstimator,
		cfg:            cfg.BufferedConfig,
	}, nil
}

// NewForTest lets transmitter tests supply a mock TXM without starting any services.
func NewForTest(manager soltxm.TxManager, estimator feeestimator.PriceReader, cfg BufferedConfig) *TxServices {
	if !testing.Testing() {
		panic("txservices.NewForTest requires a test binary")
	}
	return &TxServices{manager: manager, feeEstimator: estimator, cfg: cfg}
}

// FeePayer returns a copy of the signing key's public address.
func (s *TxServices) FeePayer() solana.PublicKey { return s.feePayer }

// BufferedConfig returns the timeouts for buffered execution.
func (s *TxServices) BufferedConfig() BufferedConfig { return s.cfg }

// Enqueue sets the compute unit price once for each transaction.
func (s *TxServices) Enqueue(ctx context.Context, tx *solana.Transaction, txID *string, lastValid uint64, opts ...txmutils.SetTxConfig) error {
	// The shared estimator already applies the chain limits. Keep this price for all retries.
	price := s.feeEstimator.BaseComputeUnitPrice()
	opts = append(opts, func(cfg *txmutils.TxConfig) {
		cfg.BaseComputeUnitPrice = price
		cfg.ComputeUnitPriceMin = price
		cfg.ComputeUnitPriceMax = price
		cfg.FeeBumpPeriod = 0
	})
	return s.manager.Enqueue(ctx, s.feePayer.String(), tx, txID, lastValid, opts...)
}

// GetTransactionStatus returns the status of a transaction by its TXM ID.
func (s *TxServices) GetTransactionStatus(ctx context.Context, txID string) (commontypes.TransactionStatus, error) {
	return s.manager.GetTransactionStatus(ctx, txID)
}

// Ready reports whether the transaction manager is ready.
func (s *TxServices) Ready() error {
	if s.manager == nil {
		return errors.New("transaction manager is required")
	}
	return s.manager.Ready()
}

func (s *TxServices) Close() error {
	s.closeOnce.Do(func() {
		if s.balanceMonitor != nil {
			s.closeErr = s.balanceMonitor.Close()
		}
		s.closeErr = errors.Join(s.closeErr, s.manager.Close())
	})
	return s.closeErr
}

// loadTransmitterKey resolves the signing key from the bootstrap keystore and
// returns the fee-payer public key and txm core.Keystore adapter.
func loadTransmitterKey(ctx context.Context, ks keystore.Keystore, keyName string) (solana.PublicKey, core.Keystore, error) {
	txKeys, err := solkeys.GetTxKeys(ctx, ks, []string{keyName}, solkeys.WithNoPrefix())
	if err != nil {
		return solana.PublicKey{}, nil, fmt.Errorf("get transmitter tx keys: %w", err)
	}
	if len(txKeys) != 1 {
		return solana.PublicKey{}, nil, fmt.Errorf("expected 1 transmitter key, got %d", len(txKeys))
	}

	txKey := txKeys[0]
	keyPath := txKey.KeyPath().String()
	pubkey := txKey.Address()
	coreKs := solkeys.NewTxKeyCoreKeystore(ks, solkeys.WithAllowedKeyNames([]string{keyPath}))
	return pubkey, coreKs, nil
}
