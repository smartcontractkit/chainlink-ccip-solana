package accessors

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"math/big"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"

	"github.com/smartcontractkit/chainlink-ccv/protocol"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/v2_0_0/fee_quoter"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/state"
)

const (
	testDestSelectorPriced   = protocol.ChainSelector(5009297550715157269)
	testDestSelectorUnpriced = protocol.ChainSelector(4949039107694359620)
)

func testPubkey(fill byte) solana.PublicKey {
	return solana.PublicKeyFromBytes(bytes.Repeat([]byte{fill}, 32))
}

func test28Bytes(t *testing.T, v *big.Int) [28]uint8 {
	t.Helper()
	require.LessOrEqual(t, v.BitLen(), 224)
	var out [28]uint8
	v.FillBytes(out[:])
	return out
}

func testAccount(t *testing.T, discriminator [8]byte, data []byte) *rpc.Account {
	t.Helper()
	return &rpc.Account{Data: rpc.DataBytesOrJSONFromBytes(append(discriminator[:], data...))}
}

func testConfigAccount(t *testing.T) *rpc.Account {
	t.Helper()
	data, err := (fee_quoter.Config{Version: 1}).Marshal()
	require.NoError(t, err)
	return testAccount(t, fee_quoter.Account_Config, data)
}

func testBillingTokenAccount(t *testing.T, mint solana.PublicKey, price *big.Int, timestamp int64) *rpc.Account {
	t.Helper()
	config := fee_quoter.BillingTokenConfigWrapper{
		Version: 1,
		Config: fee_quoter.BillingTokenConfig{
			Enabled:     true,
			Mint:        mint,
			UsdPerToken: fee_quoter.TimestampedPackedU224{Value: test28Bytes(t, price), Timestamp: timestamp},
		},
	}
	data, err := config.Marshal()
	require.NoError(t, err)
	return testAccount(t, fee_quoter.Account_BillingTokenConfigWrapper, data)
}

func testObservation(t *testing.T, selector uint64, packed *big.Int, timestamp int64) *fee_quoter.FeeQuoterDestChainV2Observation {
	t.Helper()
	return &fee_quoter.FeeQuoterDestChainV2Observation{
		ObservationVersion: 1,
		Version:            1,
		ChainSelector:      selector,
		UsdPerUnitGas:      fee_quoter.TimestampedPackedU224{Value: test28Bytes(t, packed), Timestamp: timestamp},
	}
}

func testDestChainV2Account(t *testing.T, selector uint64) *rpc.Account {
	t.Helper()
	destChain := fee_quoter.DestChainV2{Version: 1, ChainSelector: selector}
	data, err := destChain.Marshal()
	require.NoError(t, err)
	return testAccount(t, fee_quoter.Account_DestChainV2, data)
}

func testMintAccount(decimals uint8) *rpc.Account {
	data := make([]byte, 82)
	data[splMintDecimalsOffset] = decimals
	return &rpc.Account{Owner: solana.TokenProgramID, Data: rpc.DataBytesOrJSONFromBytes(data)}
}

// fakeFeeQuoterRPC serves canned accounts and records account reads.
type fakeFeeQuoterRPC struct {
	mu sync.Mutex

	accounts        map[solana.PublicKey]*rpc.Account
	programAccounts map[[8]byte][]solana.PublicKey
	// A selector with no observation makes the simulation fail on chain.
	observations map[uint64]*fee_quoter.FeeQuoterDestChainV2Observation

	requested []solana.PublicKey
	simulated []simulatedObserve
	err       error
	// simErr makes only the simulation fail at the RPC layer.
	simErr error
	// simDelay keeps each simulation open, so that the test can count the parallel calls.
	simDelay    time.Duration
	inFlight    atomic.Int32
	maxInFlight atomic.Int32
}

type simulatedObserve struct {
	commitment rpc.CommitmentType
	programID  solana.PublicKey
	payer      solana.PublicKey
	selector   uint64
	accounts   []solana.PublicKey
}

func newFakeFeeQuoterRPC() *fakeFeeQuoterRPC {
	return &fakeFeeQuoterRPC{
		accounts:        make(map[solana.PublicKey]*rpc.Account),
		programAccounts: make(map[[8]byte][]solana.PublicKey),
		observations:    make(map[uint64]*fee_quoter.FeeQuoterDestChainV2Observation),
	}
}

func (f *fakeFeeQuoterRPC) SimulateTransactionWithOpts(_ context.Context, tx *solana.Transaction, opts *rpc.SimulateTransactionOpts) (*rpc.SimulateTransactionResponse, error) {
	n := f.inFlight.Add(1)
	defer f.inFlight.Add(-1)
	for {
		m := f.maxInFlight.Load()
		if n <= m || f.maxInFlight.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(f.simDelay)

	f.mu.Lock()
	defer f.mu.Unlock()
	if err := errors.Join(f.err, f.simErr); err != nil {
		return nil, err
	}
	// The observe instruction is the last one, after the compute budget instructions.
	compiled := tx.Message.Instructions[len(tx.Message.Instructions)-1]
	programID := tx.Message.AccountKeys[compiled.ProgramIDIndex]
	if !bytes.Equal(compiled.Data[:8], fee_quoter.Instruction_ObserveDestChainV2[:]) {
		return nil, errors.New("unexpected instruction")
	}
	call := simulatedObserve{
		commitment: opts.Commitment,
		programID:  programID,
		payer:      tx.Message.AccountKeys[0],
		selector:   binary.LittleEndian.Uint64(compiled.Data[8:16]),
	}
	for _, index := range compiled.Accounts {
		call.accounts = append(call.accounts, tx.Message.AccountKeys[index])
	}
	f.simulated = append(f.simulated, call)

	observation, ok := f.observations[call.selector]
	if !ok {
		return &rpc.SimulateTransactionResponse{Value: &rpc.SimulateTransactionResult{
			Err:  map[string]any{"InstructionError": []any{2, map[string]any{"Custom": 3012}}},
			Logs: []string{"Program log: AnchorError caused by account: dest_chain_legacy. Error Code: AccountNotInitialized."},
		}}, nil
	}
	if observation == nil {
		return &rpc.SimulateTransactionResponse{Value: &rpc.SimulateTransactionResult{}}, nil
	}
	data, err := observation.Marshal()
	if err != nil {
		return nil, err
	}
	return &rpc.SimulateTransactionResponse{Value: &rpc.SimulateTransactionResult{
		Logs: []string{"Program return: " + programID.String() + " " + base64.StdEncoding.EncodeToString(data)},
	}}, nil
}

func (f *fakeFeeQuoterRPC) GetAccountInfo(_ context.Context, addr solana.PublicKey, _ rpc.CommitmentType) (*rpc.GetAccountInfoResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	if f.accounts[addr] == nil {
		return nil, rpc.ErrNotFound
	}
	return &rpc.GetAccountInfoResult{Value: f.accounts[addr]}, nil
}

func (f *fakeFeeQuoterRPC) GetProgramAccountsWithOpts(_ context.Context, _ solana.PublicKey, opts *rpc.GetProgramAccountsOpts) (rpc.GetProgramAccountsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	var discriminator [8]byte
	if len(opts.Filters) > 0 && opts.Filters[0].Memcmp != nil {
		copy(discriminator[:], opts.Filters[0].Memcmp.Bytes)
	}
	var out rpc.GetProgramAccountsResult
	for _, pubkey := range f.programAccounts[discriminator] {
		out = append(out, &rpc.KeyedAccount{Pubkey: pubkey})
	}
	return out, nil
}

func (f *fakeFeeQuoterRPC) GetMultipleAccountsWithOpts(_ context.Context, accounts []solana.PublicKey, _ *rpc.GetMultipleAccountsOpts) (*rpc.GetMultipleAccountsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.requested = append(f.requested, accounts...)
	value := make([]*rpc.Account, len(accounts))
	for i, account := range accounts {
		value[i] = f.accounts[account]
	}
	return &rpc.GetMultipleAccountsResult{Value: value}, nil
}

func (f *fakeFeeQuoterRPC) requestCount(pubkey solana.PublicKey) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, requested := range f.requested {
		if requested == pubkey {
			count++
		}
	}
	return count
}

// newTestFeeQuoterEnv returns a reader over a fee quoter with two priced fee
// tokens and two destination chains, one of them without a gas price.
func newTestFeeQuoterEnv(t *testing.T) (*SolanaFeeQuoterReader, *fakeFeeQuoterRPC, solana.PublicKey, solana.PublicKey, solana.PublicKey) {
	t.Helper()
	programID := testPubkey(9)
	linkMint, usdcMint := testPubkey(1), testPubkey(2)
	priceTimestamp := time.Now().Unix()
	gasTimestamp := priceTimestamp - 60

	configPDA, _, err := state.FindFqConfigPDA(programID)
	require.NoError(t, err)
	linkWrapper, _, err := state.FindFqBillingTokenConfigPDA(linkMint, programID)
	require.NoError(t, err)
	usdcWrapper, _, err := state.FindFqBillingTokenConfigPDA(usdcMint, programID)
	require.NoError(t, err)
	pricedDest, _, err := state.FindFqDestChainV2PDA(uint64(testDestSelectorPriced), programID)
	require.NoError(t, err)
	unpricedDest, _, err := state.FindFqDestChainV2PDA(uint64(testDestSelectorUnpriced), programID)
	require.NoError(t, err)

	executionFee, daFee := big.NewInt(780993434), big.NewInt(12345678)
	packedGas := new(big.Int).Lsh(daFee, packedGasPriceBits)
	packedGas.Or(packedGas, executionFee)

	fake := newFakeFeeQuoterRPC()
	fake.accounts[configPDA] = testConfigAccount(t)
	// LINK has 9 decimals and a $15 price: $15 * 1e18 / 1e9 per smallest unit.
	fake.accounts[linkWrapper] = testBillingTokenAccount(t, linkMint, new(big.Int).Mul(big.NewInt(15), pow10(27)), priceTimestamp)
	// USDC has 6 decimals and a $1 price: $1 * 1e18 / 1e6 per smallest unit.
	fake.accounts[usdcWrapper] = testBillingTokenAccount(t, usdcMint, pow10(30), priceTimestamp)
	fake.accounts[pricedDest] = testDestChainV2Account(t, uint64(testDestSelectorPriced))
	fake.accounts[unpricedDest] = testDestChainV2Account(t, uint64(testDestSelectorUnpriced))
	fake.observations[uint64(testDestSelectorPriced)] = testObservation(t, uint64(testDestSelectorPriced), packedGas, gasTimestamp)
	fake.observations[uint64(testDestSelectorUnpriced)] = testObservation(t, uint64(testDestSelectorUnpriced), big.NewInt(1), 0)
	fake.accounts[linkMint] = testMintAccount(9)
	fake.accounts[usdcMint] = testMintAccount(6)
	fake.programAccounts[fee_quoter.Account_BillingTokenConfigWrapper] = []solana.PublicKey{linkWrapper, usdcWrapper}
	fake.programAccounts[fee_quoter.Account_DestChainV2] = []solana.PublicKey{pricedDest, unpricedDest}

	reader, err := NewSolanaFeeQuoterReader(logger.Test(t), fake, programID)
	require.NoError(t, err)
	// The fee payer of the simulations. It is not a registered price updater.
	reader.SetServiceAddresses([]solana.PublicKey{testPubkey(6)})
	return reader, fake, programID, linkMint, usdcMint
}

func TestSolanaFeeQuoterReaderGetFQState(t *testing.T) {
	reader, _, _, linkMint, usdcMint := newTestFeeQuoterEnv(t)

	fqState, err := reader.GetFQState(context.Background())
	require.NoError(t, err)

	require.ElementsMatch(t, []protocol.FeeToken{
		{Address: linkMint.Bytes(), Decimals: 9},
		{Address: usdcMint.Bytes(), Decimals: 6},
	}, fqState.FeeTokens)

	linkPrice, ok := fqState.FeeTokenPrices[protocol.UnknownAddress(linkMint.Bytes()).String()]
	require.True(t, ok)
	require.Equal(t, new(big.Int).Mul(big.NewInt(15), big.NewInt(1e18)), linkPrice.Price.ToInt())
	require.False(t, linkPrice.UpdatedAt.IsZero())

	usdcPrice, ok := fqState.FeeTokenPrices[protocol.UnknownAddress(usdcMint.Bytes()).String()]
	require.True(t, ok)
	require.Equal(t, big.NewInt(1e18), usdcPrice.Price.ToInt())

	require.ElementsMatch(t, []protocol.ChainSelector{testDestSelectorPriced, testDestSelectorUnpriced}, fqState.DestinationChains)
	// Only the first destination has a gas price.
	require.Len(t, fqState.GasPrices, 1)
	gas := fqState.GasPrices[testDestSelectorPriced]
	require.Equal(t, big.NewInt(780993434), gas.USDGasPrice.ExecutionFee.ToInt())
	require.Equal(t, big.NewInt(12345678), gas.USDGasPrice.DAFee.ToInt())
	require.False(t, gas.UpdatedAt.IsZero())

	require.False(t, fqState.ServiceIsAuthorized, "the service address is not a registered price updater")
}

func TestSolanaFeeQuoterReaderZeroTimestampTokenHasNoPrice(t *testing.T) {
	reader, fake, programID, linkMint, usdcMint := newTestFeeQuoterEnv(t)
	usdcWrapper, _, err := state.FindFqBillingTokenConfigPDA(usdcMint, programID)
	require.NoError(t, err)
	fake.accounts[usdcWrapper] = testBillingTokenAccount(t, usdcMint, pow10(30), 0)

	fqState, err := reader.GetFQState(context.Background())
	require.NoError(t, err)

	require.ElementsMatch(t, []protocol.FeeToken{
		{Address: linkMint.Bytes(), Decimals: 9},
		{Address: usdcMint.Bytes(), Decimals: 6},
	}, fqState.FeeTokens)
	require.Contains(t, fqState.FeeTokenPrices, protocol.UnknownAddress(linkMint.Bytes()).String())
	require.NotContains(t, fqState.FeeTokenPrices, protocol.UnknownAddress(usdcMint.Bytes()).String())
}

func TestSolanaFeeQuoterReaderObserveDestChainV2Call(t *testing.T) {
	reader, fake, programID, _, _ := newTestFeeQuoterEnv(t)

	_, err := reader.GetFQState(context.Background())
	require.NoError(t, err)

	require.Len(t, fake.simulated, 2)
	for _, call := range fake.simulated {
		destChainV2, _, err := state.FindFqDestChainV2PDA(call.selector, programID)
		require.NoError(t, err)
		destChainLegacy, _, err := state.FindFqDestChainPDA(call.selector, programID)
		require.NoError(t, err)
		require.Equal(t, programID, call.programID, "the configured program, not the binding default")
		require.Equal(t, testPubkey(6), call.payer)
		require.Equal(t, rpc.CommitmentConfirmed, call.commitment)
		require.Equal(t, []solana.PublicKey{destChainV2, destChainLegacy}, call.accounts)
	}
}

func TestSolanaFeeQuoterReaderObservationFailure(t *testing.T) {
	t.Run("one simulation fails", func(t *testing.T) {
		reader, fake, _, _, _ := newTestFeeQuoterEnv(t)
		delete(fake.observations, uint64(testDestSelectorUnpriced))
		got, err := reader.GetFQState(t.Context())
		require.ErrorContains(t, err, testDestSelectorUnpriced.String())
		require.ErrorContains(t, err, "AccountNotInitialized")
		require.Equal(t, protocol.FQState{}, got)
	})

	t.Run("all simulations fail", func(t *testing.T) {
		reader, fake, _, _, _ := newTestFeeQuoterEnv(t)
		clear(fake.observations)
		got, err := reader.GetFQState(t.Context())
		require.ErrorContains(t, err, "AccountNotInitialized")
		require.Equal(t, protocol.FQState{}, got)
	})

	t.Run("missing return data", func(t *testing.T) {
		reader, fake, _, _, _ := newTestFeeQuoterEnv(t)
		fake.observations[uint64(testDestSelectorPriced)] = nil
		got, err := reader.GetFQState(t.Context())
		require.ErrorContains(t, err, "parse return value")
		require.Equal(t, protocol.FQState{}, got)
	})
}

func TestSolanaFeeQuoterReaderObservesChainsInParallel(t *testing.T) {
	reader, fake, programID, _, _ := newTestFeeQuoterEnv(t)
	fake.simDelay = 10 * time.Millisecond
	// Replace the two default chains with 3 * observeConcurrency chains.
	fake.programAccounts[fee_quoter.Account_DestChainV2] = nil
	want := make([]protocol.ChainSelector, 3*observeConcurrency)
	for i := range want {
		selector := 1000 + uint64(i)
		pda, _, err := state.FindFqDestChainV2PDA(selector, programID)
		require.NoError(t, err)
		fake.accounts[pda] = testDestChainV2Account(t, selector)
		fake.programAccounts[fee_quoter.Account_DestChainV2] = append(fake.programAccounts[fee_quoter.Account_DestChainV2], pda)
		fake.observations[selector] = testObservation(t, selector, big.NewInt(int64(selector)), time.Now().Unix())
		want[i] = protocol.ChainSelector(selector)
	}

	fqState, err := reader.GetFQState(context.Background())
	require.NoError(t, err)

	// The result keeps the scan order.
	require.Equal(t, want, fqState.DestinationChains)
	require.Len(t, fqState.GasPrices, len(want))
	for _, selector := range want {
		require.Equal(t, new(big.Int).SetUint64(uint64(selector)), fqState.GasPrices[selector].USDGasPrice.ExecutionFee.ToInt())
	}
	peak := fake.maxInFlight.Load()
	require.Greater(t, peak, int32(1), "the simulations run in parallel")
	require.LessOrEqual(t, peak, int32(observeConcurrency))
}

func TestSolanaFeeQuoterReaderBadBillingTokenConfigSkipsToken(t *testing.T) {
	reader, fake, programID, linkMint, usdcMint := newTestFeeQuoterEnv(t)
	lggr, logs := logger.TestObserved(t, zapcore.ErrorLevel)
	reader.lggr = lggr
	usdcWrapper, _, err := state.FindFqBillingTokenConfigPDA(usdcMint, programID)
	require.NoError(t, err)
	// The account has the discriminator but no data, so it does not parse.
	fake.accounts[usdcWrapper] = testAccount(t, fee_quoter.Account_BillingTokenConfigWrapper, nil)

	fqState, err := reader.GetFQState(context.Background())
	require.NoError(t, err)

	// The bad token is left out. The other token keeps its price.
	require.Equal(t, []protocol.FeeToken{{Address: linkMint.Bytes(), Decimals: 9}}, fqState.FeeTokens)
	require.Len(t, fqState.FeeTokenPrices, 1)
	require.Contains(t, fqState.FeeTokenPrices, protocol.UnknownAddress(linkMint.Bytes()).String())

	skipped := logs.FilterMessage("Skipping account: cannot parse it").All()
	require.Len(t, skipped, 1)
	require.Equal(t, usdcWrapper.String(), skipped[0].ContextMap()["account"])
}

func TestSolanaFeeQuoterReaderMissingMintSkipsToken(t *testing.T) {
	reader, fake, _, linkMint, usdcMint := newTestFeeQuoterEnv(t)
	lggr, logs := logger.TestObserved(t, zapcore.ErrorLevel)
	reader.lggr = lggr
	delete(fake.accounts, usdcMint)

	fqState, err := reader.GetFQState(context.Background())
	require.NoError(t, err)

	// Without decimals the reader cannot convert the price, so the token is left out.
	require.Equal(t, []protocol.FeeToken{{Address: linkMint.Bytes(), Decimals: 9}}, fqState.FeeTokens)
	require.Len(t, fqState.FeeTokenPrices, 1)
	require.Contains(t, fqState.FeeTokenPrices, protocol.UnknownAddress(linkMint.Bytes()).String())

	skipped := logs.FilterMessage("Skipping fee token: cannot read its mint decimals").All()
	require.Len(t, skipped, 1)
	require.Contains(t, skipped[0].ContextMap()["error"], "not found")

	// The reader does not cache a failed mint. It reads the mint again on the next call.
	fake.accounts[usdcMint] = testMintAccount(6)
	fqState, err = reader.GetFQState(context.Background())
	require.NoError(t, err)
	require.Len(t, fqState.FeeTokens, 2)
}

func TestSolanaFeeQuoterReaderSimulationRPCError(t *testing.T) {
	reader, fake, _, _, _ := newTestFeeQuoterEnv(t)
	fake.simErr = errors.New("rpc down")

	_, err := reader.GetFQState(context.Background())
	require.ErrorContains(t, err, "simulate observe_dest_chain_v2 for")
	require.ErrorContains(t, err, "rpc down")
}

func TestSolanaFeeQuoterReaderNoFeePayer(t *testing.T) {
	reader, _, _, _, _ := newTestFeeQuoterEnv(t)
	reader.SetServiceAddresses(nil)

	_, err := reader.GetFQState(context.Background())
	require.ErrorContains(t, err, "no service address is set")
}

func TestSolanaFeeQuoterReaderServiceAuthorized(t *testing.T) {
	reader, fake, programID, _, _ := newTestFeeQuoterEnv(t)
	serviceKey, otherKey := testPubkey(7), testPubkey(8)
	markerPDA, _, err := state.FindFqAllowedPriceUpdaterPDA(serviceKey, programID)
	require.NoError(t, err)

	reader.SetServiceAddresses([]solana.PublicKey{otherKey, serviceKey})
	fqState, err := reader.GetFQState(context.Background())
	require.NoError(t, err)
	require.False(t, fqState.ServiceIsAuthorized, "no marker PDA exists")

	// The marker PDA exists and the program owns it.
	marker := testAccount(t, fee_quoter.Account_AllowedPriceUpdater, nil)
	marker.Owner = programID
	fake.accounts[markerPDA] = marker
	fqState, err = reader.GetFQState(context.Background())
	require.NoError(t, err)
	require.True(t, fqState.ServiceIsAuthorized)
}

func TestSolanaFeeQuoterReaderAuthorizationRPCError(t *testing.T) {
	reader, fake, _, _, _ := newTestFeeQuoterEnv(t)
	fake.err = errors.New("rpc down")
	authorized, err := reader.serviceAuthorized(t.Context())
	require.ErrorIs(t, err, fake.err)
	require.False(t, authorized)
}

func TestSolanaFeeQuoterReaderServiceAuthorizedWrongOwner(t *testing.T) {
	reader, fake, programID, _, _ := newTestFeeQuoterEnv(t)
	serviceKey := testPubkey(7)
	markerPDA, _, err := state.FindFqAllowedPriceUpdaterPDA(serviceKey, programID)
	require.NoError(t, err)
	marker := testAccount(t, fee_quoter.Account_AllowedPriceUpdater, nil)
	marker.Owner = testPubkey(8)
	fake.accounts[markerPDA] = marker

	reader.SetServiceAddresses([]solana.PublicKey{serviceKey})
	fqState, err := reader.GetFQState(context.Background())
	require.NoError(t, err)
	require.False(t, fqState.ServiceIsAuthorized)
}

func TestSolanaFeeQuoterReaderCachesMintDecimals(t *testing.T) {
	reader, fake, _, linkMint, usdcMint := newTestFeeQuoterEnv(t)

	_, err := reader.GetFQState(context.Background())
	require.NoError(t, err)
	_, err = reader.GetFQState(context.Background())
	require.NoError(t, err)

	require.Equal(t, 1, fake.requestCount(linkMint), "mint decimals must be read once")
	require.Equal(t, 1, fake.requestCount(usdcMint), "mint decimals must be read once")
}

func TestSolanaFeeQuoterReaderConfigMissing(t *testing.T) {
	reader, err := NewSolanaFeeQuoterReader(logger.Test(t), newFakeFeeQuoterRPC(), testPubkey(9))
	require.NoError(t, err)

	_, err = reader.GetFQState(context.Background())
	require.ErrorContains(t, err, "not found")
}

func TestSolanaFeeQuoterReaderRPCError(t *testing.T) {
	fake := newFakeFeeQuoterRPC()
	fake.err = errors.New("rpc down")
	reader, err := NewSolanaFeeQuoterReader(logger.Test(t), fake, testPubkey(9))
	require.NoError(t, err)

	_, err = reader.GetFQState(context.Background())
	require.ErrorIs(t, err, fake.err)
}

func TestSolanaFeeQuoterReaderEmptyState(t *testing.T) {
	programID := testPubkey(9)
	configPDA, _, err := state.FindFqConfigPDA(programID)
	require.NoError(t, err)
	fake := newFakeFeeQuoterRPC()
	fake.accounts[configPDA] = testConfigAccount(t)
	reader, err := NewSolanaFeeQuoterReader(logger.Test(t), fake, programID)
	require.NoError(t, err)

	fqState, err := reader.GetFQState(context.Background())
	require.NoError(t, err)
	require.Empty(t, fqState.FeeTokens)
	require.Empty(t, fqState.FeeTokenPrices)
	require.Empty(t, fqState.DestinationChains)
	require.Empty(t, fqState.GasPrices)
}
