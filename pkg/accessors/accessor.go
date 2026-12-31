package accessors

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/gagliardetto/solana-go"

	"github.com/smartcontractkit/chainlink-ccv/bootstrap"
	"github.com/smartcontractkit/chainlink-ccv/pkg/chainaccess"
	"github.com/smartcontractkit/chainlink-ccv/protocol"
	"github.com/smartcontractkit/chainlink-common/keystore"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	"github.com/smartcontractkit/chainlink-solana/pkg/solana/fees"

	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/destinationreader"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/logpoller"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/solanarpc"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/transmitter"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/txservices"
)

var (
	_ chainaccess.Accessor     = (*accessor)(nil)
	_ bootstrap.KeystoreSetter = (*accessor)(nil)
)

// accessor wraps the concrete chain access components available for a Solana chain.
type accessor struct {
	sourceReader        chainaccess.SourceReader
	destinationReader   chainaccess.DestinationReader
	contractTransmitter chainaccess.ContractTransmitter
	sourceLogPoller     logpoller.Service
	gasPriceReader      chainaccess.GasPriceReader
	feeEstimator        fees.Estimator
	txServices          *txservices.TxServices

	// SetKeystore starts signing services after the factory creates the accessor.
	lggr             logger.Logger
	chainSelector    protocol.ChainSelector
	chainID          string
	offrampProgramID solana.PublicKey
	rpc              *solanarpc.Client
	keyName          string
	txConfig         txservices.Config
	setupErr         error
	mu               sync.Mutex
	closed           bool
	closeOnce        sync.Once
	closeErr         error
}

func (a *accessor) SetKeystore(ctx context.Context, ks keystore.Keystore) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.closed {
		return errors.New("accessor is closed")
	}
	if a.txServices != nil {
		return errors.New("transaction services already set")
	}
	if a.keyName == "" {
		return nil
	}
	if ks == nil || a.rpc == nil || a.chainID == "" {
		return errors.New("missing signing configuration")
	}
	tx, err := txservices.New(ctx, txservices.Params{
		FeeEstimator: a.feeEstimator,
		Lggr:         a.lggr,
		ChainID:      a.chainID,
		RPC:          a.rpc,
		Keystore:     ks,
		KeyName:      a.keyName,
		Config:       a.txConfig,
	})
	if err != nil {
		a.setupErr = fmt.Errorf("start transaction services for chain %d: %w", a.chainSelector, err)
		return a.setupErr
	}
	a.setupErr = nil
	if a.destinationReader == nil {
		a.txServices = tx
		return nil
	}

	ct, err := transmitter.NewSolanaContractTransmitter(ctx, transmitter.Params{
		Lggr:             a.lggr,
		ChainSelector:    a.chainSelector,
		OfframpProgramID: a.offrampProgramID,
		RPC:              a.rpc,
		TxServices:       tx,
	})
	if err != nil {
		a.setupErr = errors.Join(err, tx.Close())
		return fmt.Errorf("create contract transmitter for chain %d: %w", a.chainSelector, a.setupErr)
	}
	a.txServices = tx
	a.contractTransmitter = ct

	// The destination reader simulates the offramp get_ccvs_for_msg instruction, which Solana
	// rejects with an unfunded fee payer. Reuse the funded transmitter key as that fee payer.
	if dr, ok := a.destinationReader.(*destinationreader.DestinationReader); ok {
		dr.SetSimulationFeePayer(tx.FeePayer())
	}
	return nil
}

func (a *accessor) SourceReader() (chainaccess.SourceReader, error) {
	if a.sourceReader == nil {
		return nil, errors.New("solana source reader is not configured")
	}
	return a.sourceReader, nil
}

func (a *accessor) DestinationReader() (chainaccess.DestinationReader, error) {
	if a.destinationReader == nil {
		return nil, errors.New("solana destination reader is not configured")
	}
	return a.destinationReader, nil
}

func (a *accessor) ContractTransmitter() (chainaccess.ContractTransmitter, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.setupErr != nil {
		return nil, fmt.Errorf("solana contract transmitter setup failed: %w", a.setupErr)
	}
	if a.contractTransmitter == nil {
		return nil, errors.New("solana contract transmitter is not configured")
	}
	return a.contractTransmitter, nil
}

func (a *accessor) FeeQuoterReader() (chainaccess.FeeQuoterReader, error) {
	return nil, errors.New("solana fee quoter reader is not configured")
}

func (a *accessor) FeeQuoterWriter() (chainaccess.FeeQuoterWriter, error) {
	return nil, errors.New("solana fee quoter writer is not configured")
}

func (a *accessor) GasPriceReader() (chainaccess.GasPriceReader, error) {
	if a.gasPriceReader == nil {
		return nil, errors.New("solana gas price reader is not configured")
	}
	return a.gasPriceReader, nil
}

func (a *accessor) Close() error {
	a.closeOnce.Do(func() {
		a.mu.Lock()
		a.closed = true
		ct := a.contractTransmitter
		tx := a.txServices
		a.mu.Unlock()

		var errs []error
		if a.sourceLogPoller != nil {
			if err := a.sourceLogPoller.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close source logpoller: %w", err))
			}
		}
		if closer, ok := ct.(io.Closer); ok {
			if err := closer.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close contract transmitter: %w", err))
			}
		}

		if tx != nil {
			if err := tx.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close transaction services: %w", err))
			}
		}
		if a.feeEstimator != nil {
			if err := a.feeEstimator.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close fee estimator: %w", err))
			}
		}
		if a.rpc != nil {
			if err := a.rpc.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close solana rpc client: %w", err))
			}
		}
		a.closeErr = errors.Join(errs...)
	})
	return a.closeErr
}
