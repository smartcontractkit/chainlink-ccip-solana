package accessors

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sync"
	"time"

	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"

	"github.com/smartcontractkit/chainlink-common/pkg/logger"

	"github.com/smartcontractkit/chainlink-ccv/pkg/chainaccess"
	"github.com/smartcontractkit/chainlink-ccv/protocol"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/v2_0_0/fee_quoter"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/common"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/state"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/solanarpc"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/solutil"
)

const (
	// packedGasPriceBits is Internal.GAS_PRICE_BITS in the EVM fee quoter. The Solana
	// fee quoter uses the same layout: DA in the high bits, execution in the low bits.
	packedGasPriceBits = 112
	// usdPrecisionDecimals is the precision of the USD prices (1e18).
	usdPrecisionDecimals = 18
	// splMintDecimalsOffset is the offset of the decimals byte in the SPL mint layout.
	splMintDecimalsOffset = 44
)

var (
	_ chainaccess.FeeQuoterReader = (*SolanaFeeQuoterReader)(nil)
	_ feeQuoterRPC                = (*solanarpc.Client)(nil)
)

// errObserveFailed marks an observe_dest_chain_v2 failure for one destination chain.
// The reader skips that chain. An RPC failure does not have this mark.
var errObserveFailed = errors.New("observe_dest_chain_v2 failed")

// feeQuoterRPC is the RPC surface the Fee Quoter reader needs.
type feeQuoterRPC interface {
	solanarpc.AccountReader
	solanarpc.Simulator
	solutil.ProgramAccountsReader
}

// SolanaFeeQuoterReader reads the state of a Solana Fee Quoter program.
type SolanaFeeQuoterReader struct {
	lggr      logger.Logger
	rpc       feeQuoterRPC
	programID solana.PublicKey
	tokens    *TokenMetadataCache

	mu   sync.Mutex
	self []solana.PublicKey
}

// SetServiceAddresses sets the service keys that GetFQState checks against the
// allowed price updater PDAs. The first key is also the fee payer of the
// read-only simulations, because Solana rejects an unfunded payer even when
// SigVerify is false. // TODO set this in the accessor factory with the transmitter key
func (f *SolanaFeeQuoterReader) SetServiceAddresses(self []solana.PublicKey) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.self = slices.Clone(self)
}

// ReaderOption configures a SolanaFeeQuoterReader.
type ReaderOption func(*SolanaFeeQuoterReader)

// WithReaderTokenCache makes the reader use a token metadata cache shared with other components.
func WithReaderTokenCache(cache *TokenMetadataCache) ReaderOption {
	return func(f *SolanaFeeQuoterReader) { f.tokens = cache }
}

// NewSolanaFeeQuoterReader creates a Fee Quoter reader. It does not call the chain.
func NewSolanaFeeQuoterReader(lggr logger.Logger, rpcClient feeQuoterRPC, programID solana.PublicKey, opts ...ReaderOption) (*SolanaFeeQuoterReader, error) {
	if lggr == nil {
		return nil, errors.New("logger is nil")
	}
	if rpcClient == nil {
		return nil, errors.New("rpc client is nil")
	}
	f := &SolanaFeeQuoterReader{
		lggr:      lggr,
		rpc:       rpcClient,
		programID: programID,
		tokens:    NewTokenMetadataCache(),
	}
	for _, opt := range opts {
		opt(f)
	}
	return f, nil
}

// GetFQState reads the Fee Quoter config, all billing token configs, and the
// gas price of each 2.0 destination chain, then the mint decimals of the billing
// tokens. It also checks whether any service address is a registered price updater.
//
// The gas price comes from the observe_dest_chain_v2 view, so the program
// decides which account holds the live gas price.
func (f *SolanaFeeQuoterReader) GetFQState(ctx context.Context) (protocol.FQState, error) {
	if err := f.checkConfig(ctx); err != nil {
		return protocol.FQState{}, err
	}
	feeTokens, feeTokenPrices, err := f.readFeeTokens(ctx)
	if err != nil {
		return protocol.FQState{}, err
	}
	authorized, err := f.serviceAuthorized(ctx)
	if err != nil {
		return protocol.FQState{}, err
	}
	destChains, gasPrices, err := f.readGasPrices(ctx)
	if err != nil {
		return protocol.FQState{}, err
	}
	return protocol.FQState{
		FeeTokens:           feeTokens,
		FeeTokenPrices:      feeTokenPrices,
		DestinationChains:   destChains,
		GasPrices:           gasPrices,
		ServiceIsAuthorized: authorized,
	}, nil
}

// readFeeTokens reads all billing token configs and the mint decimals of their
// tokens. It returns each fee token that it can read, and the price of each token that has one.
// If the reader cannot parse a config or read a mint, it logs the failure and leaves the token out.
// The 1.6 accessor also skips a token with bad data: chainlink-solana/pkg/solana/ccip/chainaccessor/solana_accessor.go:659.
func (f *SolanaFeeQuoterReader) readFeeTokens(ctx context.Context) ([]protocol.FeeToken, map[string]protocol.FeeTokenPrice, error) {
	wrappers, err := scanProgramAccounts(ctx, f, fee_quoter.Account_BillingTokenConfigWrapper,
		"billing token config", fee_quoter.ParseAccount_BillingTokenConfigWrapper)
	if err != nil {
		return nil, nil, err
	}
	mints := make([]solana.PublicKey, 0, len(wrappers))
	for _, wrapper := range wrappers {
		mints = append(mints, wrapper.Config.Mint)
	}
	decimals, err := f.mintDecimals(ctx, mints)
	if err != nil {
		return nil, nil, err
	}

	tokens := make([]protocol.FeeToken, 0, len(wrappers))
	prices := make(map[string]protocol.FeeTokenPrice, len(wrappers))
	for _, wrapper := range wrappers {
		mint, price := wrapper.Config.Mint, wrapper.Config.UsdPerToken
		mintDecimal, ok := decimals[mint]
		if !ok {
			// mintDecimals logged the failure.
			continue
		}
		address := protocol.UnknownAddress(mint.Bytes())
		tokens = append(tokens, protocol.FeeToken{Address: address, Decimals: mintDecimal})
		// A zero timestamp means that the token has no price on chain.
		if price.Timestamp == 0 {
			continue
		}
		prices[address.String()] = protocol.FeeTokenPrice{
			Price:     onChainTokenPriceToUSDPerWholeToken(price.Value, mintDecimal),
			UpdatedAt: time.Unix(price.Timestamp, 0),
		}
	}
	return tokens, prices, nil
}

// readGasPrices lists the 2.0 destination chains, then reads the gas price of each
// one with the observe_dest_chain_v2 view (contracts/programs/fee-quoter/src/instructions_v2/observe.rs:79).
// It returns each destination chain that it can observe, and the gas price of each chain that has one.
// If the view fails for a chain, the reader logs the failure and leaves the chain out.
// The 1.6 accessor also skips a chain with bad data: chainlink-solana/pkg/solana/ccip/chainaccessor/solana_accessor.go:578.
func (f *SolanaFeeQuoterReader) readGasPrices(ctx context.Context) ([]protocol.ChainSelector, map[protocol.ChainSelector]protocol.GasTokenPrice, error) {
	destChainsV2, err := scanProgramAccounts(ctx, f, fee_quoter.Account_DestChainV2,
		"destination chain v2", fee_quoter.ParseAccount_DestChainV2)
	if err != nil {
		return nil, nil, err
	}
	selectors := make([]protocol.ChainSelector, 0, len(destChainsV2))
	prices := make(map[protocol.ChainSelector]protocol.GasTokenPrice, len(destChainsV2))
	if len(destChainsV2) == 0 {
		return selectors, prices, nil
	}
	payer, err := f.simulationFeePayer()
	if err != nil {
		return nil, nil, err
	}

	for _, destChain := range destChainsV2 {
		observation, err := f.observeDestChainV2(ctx, payer, destChain.ChainSelector)
		if errors.Is(err, errObserveFailed) {
			f.lggr.Errorw("Skipping destination chain: cannot read its gas price",
				"chainSelector", destChain.ChainSelector, "error", err)
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		selector := protocol.ChainSelector(destChain.ChainSelector)
		selectors = append(selectors, selector)
		// A zero timestamp means that the chain has no gas price on chain.
		gas := observation.UsdPerUnitGas
		if gas.Timestamp == 0 {
			continue
		}
		prices[selector] = protocol.GasTokenPrice{
			USDGasPrice: unpackGasPrice(gas.Value),
			UpdatedAt:   time.Unix(gas.Timestamp, 0),
		}
	}
	return selectors, prices, nil
}

// scanProgramAccounts reads all program accounts with the given discriminator and
// parses each one. It skips the accounts that the RPC does not return.
// It logs and skips the accounts that it cannot parse, as the 1.6 accessor does.
func scanProgramAccounts[T any](
	ctx context.Context,
	f *SolanaFeeQuoterReader,
	discriminator [8]byte,
	kind string,
	parse func([]byte) (*T, error),
) ([]*T, error) {
	accounts, err := solutil.ScanProgramAccountsByDiscriminator(ctx, f.rpc, f.programID, discriminator, 0)
	if err != nil {
		return nil, fmt.Errorf("scan %s accounts: %w", kind, err)
	}
	out := make([]*T, 0, len(accounts))
	for _, account := range accounts {
		if account.Account == nil {
			continue
		}
		parsed, err := parse(account.Account.Data.GetBinary())
		if err != nil {
			f.lggr.Errorw("Skipping account: cannot parse it",
				"kind", kind, "account", account.Pubkey, "error", err)
			continue
		}
		out = append(out, parsed)
	}
	return out, nil
}

// simulationFeePayer returns the first service address. A simulation needs a funded fee payer otherwise simulation will fail during the lamport balance check.
func (f *SolanaFeeQuoterReader) simulationFeePayer() (solana.PublicKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.self) == 0 {
		return solana.PublicKey{}, errors.New("no service address is set: the observe_dest_chain_v2 simulation needs a funded fee payer")
	}
	return f.self[0], nil
}

// observeDestChainV2 simulates the observe_dest_chain_v2 view for one destination chain.
func (f *SolanaFeeQuoterReader) observeDestChainV2(ctx context.Context, payer solana.PublicKey, selector uint64) (*fee_quoter.FeeQuoterDestChainV2Observation, error) {
	destChainV2, _, err := state.FindFqDestChainV2PDA(selector, f.programID)
	if err != nil {
		return nil, fmt.Errorf("derive destination chain v2 PDA for %d: %w", selector, err)
	}
	destChainLegacy, _, err := state.FindFqDestChainPDA(selector, f.programID)
	if err != nil {
		return nil, fmt.Errorf("derive destination chain PDA for %d: %w", selector, err)
	}
	bound, err := fee_quoter.NewObserveDestChainV2Instruction(selector, destChainV2, destChainLegacy)
	if err != nil {
		return nil, fmt.Errorf("build observe_dest_chain_v2 for %d: %w", selector, err)
	}
	data, err := bound.Data()
	if err != nil {
		return nil, fmt.Errorf("encode observe_dest_chain_v2 for %d: %w", selector, err)
	}
	// The binding uses its package program ID. Send the instruction to the configured program.
	ix := solana.NewInstruction(f.programID, bound.Accounts(), data)

	tx, opts, err := common.BuildReadOnlySimulationTx(payer, ix)
	if err != nil {
		return nil, fmt.Errorf("build observe_dest_chain_v2 simulation for %d: %w", selector, err)
	}
	res, err := f.rpc.SimulateTransactionWithOpts(ctx, tx, opts)
	if err != nil {
		return nil, fmt.Errorf("simulate observe_dest_chain_v2 for %d: %w", selector, err)
	}
	if res == nil || res.Value == nil {
		return nil, fmt.Errorf("simulate observe_dest_chain_v2 for %d: empty response", selector)
	}
	if res.Value.Err != nil {
		// The logs carry the on-chain error, for example a missing dest_chain account.
		return nil, fmt.Errorf("%w for %d: %v, logs: %q", errObserveFailed, selector, res.Value.Err, res.Value.Logs)
	}
	observation, err := common.ExtractAnchorTypedReturnValue[fee_quoter.FeeQuoterDestChainV2Observation](
		ctx, res.Value.Logs, f.programID.String())
	if err != nil {
		return nil, fmt.Errorf("%w for %d: parse return value: %w", errObserveFailed, selector, err)
	}
	return observation, nil
}

// checkConfig fails fast when the program has no initialized Fee Quoter config.
func (f *SolanaFeeQuoterReader) checkConfig(ctx context.Context) error {
	pda, _, err := state.FindFqConfigPDA(f.programID)
	if err != nil {
		return fmt.Errorf("derive fee quoter config PDA: %w", err)
	}
	res, err := f.rpc.GetAccountInfo(ctx, pda, rpc.CommitmentConfirmed)
	if err != nil {
		return fmt.Errorf("read fee quoter config %s: %w", pda, err)
	}
	if res == nil || res.Value == nil {
		return fmt.Errorf("fee quoter config %s not found", pda)
	}
	if _, err = fee_quoter.ParseAccount_Config(res.Value.Data.GetBinary()); err != nil {
		return fmt.Errorf("parse fee quoter config %s: %w", pda, err)
	}
	return nil
}

// serviceAuthorized reports whether one of the service addresses is registered
// as a price updater: the marker PDA exists and the program owns it.
func (f *SolanaFeeQuoterReader) serviceAuthorized(ctx context.Context) (bool, error) {
	f.mu.Lock()
	self := slices.Clone(f.self)
	f.mu.Unlock()

	for _, key := range self {
		pda, _, err := state.FindFqAllowedPriceUpdaterPDA(key, f.programID)
		if err != nil {
			return false, fmt.Errorf("derive allowed price updater PDA for %s: %w", key, err)
		}
		res, err := f.rpc.GetAccountInfo(ctx, pda, rpc.CommitmentConfirmed)
		if err != nil {
			return false, fmt.Errorf("read allowed price updater %s: %w", pda, err)
		}
		if res != nil && res.Value != nil && res.Value.Owner.Equals(f.programID) {
			return true, nil
		}
	}
	return false, nil
}

// mintDecimals returns the decimals of the given mints. It reads only the
// mints that are not in the cache, in batches, and adds them to the cache.
// It logs and leaves out a mint that it cannot read. An RPC failure is an error.
func (f *SolanaFeeQuoterReader) mintDecimals(ctx context.Context, mints []solana.PublicKey) (map[solana.PublicKey]uint8, error) {
	out := make(map[solana.PublicKey]uint8, len(mints))
	missing := make([]solana.PublicKey, 0, len(mints))
	for _, mint := range mints {
		if _, ok := out[mint]; ok {
			continue
		}
		if decimals, ok := f.tokens.getDecimals(mint); ok {
			out[mint] = decimals
			continue
		}
		missing = append(missing, mint)
	}

	accounts, err := solutil.GetMultipleAccountsInBatches(ctx, f.rpc, missing, 0)
	if err != nil {
		return nil, fmt.Errorf("read mint accounts: %w", err)
	}
	for i, account := range accounts {
		decimals, err := splMintDecimals(missing[i], account)
		if err != nil {
			f.lggr.Errorw("Skipping fee token: cannot read its mint decimals",
				"mint", missing[i], "error", err)
			continue
		}
		f.tokens.setDecimals(missing[i], decimals)
		out[missing[i]] = decimals
	}
	return out, nil
}

// splMintDecimals reads the decimals byte of an SPL Token or Token-2022 mint account.
func splMintDecimals(mint solana.PublicKey, account *rpc.Account) (uint8, error) {
	if account == nil {
		return 0, fmt.Errorf("mint account %s not found", mint)
	}
	data := account.Data.GetBinary()
	if len(data) <= splMintDecimalsOffset {
		return 0, fmt.Errorf("mint account %s has %d bytes, want more than %d", mint, len(data), splMintDecimalsOffset)
	}
	return data[splMintDecimalsOffset], nil
}

// onChainTokenPriceToUSDPerWholeToken converts USD per 1e18 smallest units (1e18
// precision) to USD per whole token (1e18 precision): price * 10^decimals / 1e18.
func onChainTokenPriceToUSDPerWholeToken(value [28]uint8, decimals uint8) *protocol.USDPerWholeToken {
	scaled := new(big.Int).Mul(new(big.Int).SetBytes(value[:]), pow10(uint(decimals)))
	return (*protocol.USDPerWholeToken)(scaled.Div(scaled, pow10(usdPrecisionDecimals)))
}

// unpackGasPrice splits a packed gas price: the DA part is in the high bits, the
// execution part is in the low bits.
func unpackGasPrice(value [28]uint8) protocol.USDGasPrice {
	packed := new(big.Int).SetBytes(value[:])
	mask := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), packedGasPriceBits), big.NewInt(1))
	return protocol.USDGasPrice{
		ExecutionFee: (*protocol.USDPerGasUnit)(new(big.Int).And(packed, mask)),
		DAFee:        (*protocol.USDPerGasUnit)(new(big.Int).Rsh(packed, packedGasPriceBits)),
	}
}

func pow10(n uint) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), new(big.Int).SetUint64(uint64(n)), nil)
}
