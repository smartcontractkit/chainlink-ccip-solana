// Package accessors provides chainaccess.AccessorFactory for Solana chains.
// The factory creates source readers wired to logpoller-based event fetchers,
// enabling the CCV pipeline to read CCIP events from Solana.
package accessors

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	chainsel "github.com/smartcontractkit/chain-selectors"
	"github.com/smartcontractkit/chainlink-ccv/pkg/chainaccess"
	"github.com/smartcontractkit/chainlink-ccv/protocol"
	commonconfig "github.com/smartcontractkit/chainlink-common/pkg/config"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	"github.com/smartcontractkit/chainlink-common/pkg/services"
	solconfig "github.com/smartcontractkit/chainlink-solana/pkg/solana/config"
	"github.com/smartcontractkit/chainlink-solana/pkg/solana/fees"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/ccip_offramp"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/chainselector"
	ccip "github.com/smartcontractkit/chainlink-ccip-solana/pkg/config"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/destinationreader"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/feeestimator"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/logpoller"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/pricereader"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/solanarpc"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/solutil"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/sourcereader"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/transmitter"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/txservices"
)

func init() {
	chainaccess.Register(chainsel.FamilySolana, CreateAccessorFactory)
}

var (
	_ chainaccess.AccessorFactoryConstructor = CreateAccessorFactory
	_ chainaccess.AccessorFactory            = (*factory)(nil)
)

// RemoteConfig contains the contract addresses and retry settings that the caller supplies.
type RemoteConfig struct {
	FeeQuoterAddresses map[string]string
	OnRampAddresses    map[string]string
	RMNRemoteAddresses map[string]string
	DestinationChain   map[string]chainaccess.DestinationChainConfig
	MaxRetryDuration   time.Duration
}

// localConfig holds NOP-owned RPC and tuning for one chain.
type localConfig struct {
	chainID              string
	nodes                []*solconfig.Node
	rpcTimeout           time.Duration
	historyMonitorPeriod time.Duration
	logPoller            logpoller.Config
	destinationReader    destinationreader.Config
	feeEstimator         feeestimator.Config
	transmitter          txservices.Config
}

// factory implements chainaccess.AccessorFactory for Solana.
type factory struct {
	lggr         logger.Logger
	remoteConfig RemoteConfig
	localConfigs map[protocol.ChainSelector]localConfig
}

// CreateAccessorFactory combines the remote configuration with the local Solana settings.
func CreateAccessorFactory(
	lggr logger.Logger,
	genericConfig chainaccess.GenericConfig,
) (chainaccess.AccessorFactory, error) {
	localSettings, err := loadLocalChainConfigs(lggr)
	if err != nil {
		return nil, err
	}
	remoteConfig := RemoteConfig{
		FeeQuoterAddresses: genericConfig.FeeQuoterAddresses,
		OnRampAddresses:    genericConfig.OnRampAddresses,
		RMNRemoteAddresses: genericConfig.RMNRemoteAddresses,
		DestinationChain:   genericConfig.ChainConfiguration,
		MaxRetryDuration:   genericConfig.MaxRetryDuration,
	}
	if err = validateRemoteChainsHaveLocalConfig(remoteConfig, localSettings); err != nil {
		return nil, err
	}
	return NewFactory(lggr, remoteConfig, localSettings), nil
}

// loadLocalChainConfigs loads Solana chain configs from the local Solana config file.
func loadLocalChainConfigs(lggr logger.Logger) (map[protocol.ChainSelector]localConfig, error) {
	nopCfg, err := ccip.LoadConfig(lggr)
	if err != nil {
		return nil, err
	}

	configs := make(map[protocol.ChainSelector]localConfig, len(nopCfg.Chains))
	for strSelector, chain := range nopCfg.Chains {
		selector, err := chainselector.Parse(strSelector)
		if err != nil {
			return nil, err
		}

		family, err := chainsel.GetSelectorFamily(uint64(selector))
		if err != nil {
			return nil, fmt.Errorf("get selector family for %d: %w", selector, err)
		}
		if family != chainsel.FamilySolana {
			continue
		}

		// Validate here for fail-fast factory construction. solanarpc validates
		// again when constructing a client.
		if err = solanarpc.ValidateAndNormalizeNodes(chain.Nodes); err != nil {
			return nil, fmt.Errorf("chain %d: %w", selector, err)
		}
		if len(chain.Nodes) == 0 {
			return nil, fmt.Errorf("chain %d: no rpc nodes configured", selector)
		}

		chainID := chain.ChainID
		if chainID == "" {
			chainID, err = chainsel.SolanaChainIdFromSelector(uint64(selector))
			if err != nil {
				return nil, fmt.Errorf("chain %d: %w", selector, err)
			}
		}

		lpConfig := chain.Reader.WithDefaults()
		if err := lpConfig.Validate(); err != nil {
			return nil, fmt.Errorf("chain %d logpoller config: %w", selector, err)
		}

		drConfig := chain.DestinationReader.WithDefaults()
		if err := drConfig.Validate(); err != nil {
			return nil, fmt.Errorf("chain %d destination reader config: %w", selector, err)
		}

		rpcTimeout := chain.RPCRequestTimeout.Duration()
		if rpcTimeout == 0 {
			rpcTimeout = ccip.DefaultRPCRequestTimeout
		}

		historyMonitorPeriod := chain.HistoryMonitorPeriod.Duration()
		if historyMonitorPeriod == 0 {
			historyMonitorPeriod = solanarpc.DefaultHistoryMonitorPeriod
		}

		configs[selector] = localConfig{
			chainID:              chainID,
			nodes:                chain.Nodes,
			rpcTimeout:           rpcTimeout,
			historyMonitorPeriod: historyMonitorPeriod,
			logPoller:            lpConfig,
			destinationReader:    drConfig,
			feeEstimator:         chain.FeeEstimator,
			transmitter:          chain.Transmitter,
		}
	}
	if len(configs) == 0 {
		return nil, errors.New("solana local config has no chains entries")
	}
	return configs, nil
}

// validateRemoteChainsHaveLocalConfig lists all Solana chains that lack a local RPC endpoint.
func validateRemoteChainsHaveLocalConfig(
	remoteConfig RemoteConfig,
	local map[protocol.ChainSelector]localConfig,
) error {
	needsLocal := make(map[string]struct{})
	for strSelector := range remoteConfig.OnRampAddresses {
		if remoteConfig.OnRampAddresses[strSelector] != "" && remoteConfig.RMNRemoteAddresses[strSelector] != "" {
			needsLocal[strSelector] = struct{}{}
		}
	}
	for selector, address := range remoteConfig.FeeQuoterAddresses {
		if address != "" {
			needsLocal[selector] = struct{}{}
		}
	}
	for strSelector := range remoteConfig.DestinationChain {
		needsLocal[strSelector] = struct{}{}
	}

	var missing []string
	for strSelector := range needsLocal {
		sel, err := chainselector.Parse(strSelector)
		if err != nil {
			return fmt.Errorf("chain selector in remote config %q: %w", strSelector, err)
		}
		family, err := chainsel.GetSelectorFamily(uint64(sel))
		if err != nil {
			return fmt.Errorf("get selector family for %d: %w", sel, err)
		}
		if family != chainsel.FamilySolana {
			continue
		}
		cfg, ok := local[sel]
		if !ok || len(cfg.nodes) == 0 {
			missing = append(missing, strSelector)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("solana NOP config missing RPC for chains in remote config: %v", missing)
	}
	return nil
}

// defaultMaxRetryDuration mirrors executor.maxRetryDurationDefault. The attempt cache
// must cover the executor's retry window also when the caller omits the duration.
const defaultMaxRetryDuration = 8 * time.Hour

// applyRetryFloor raises the attempt cache TTL to the configured MaxRetryDuration when
// that is longer. The cache must cover the executor's full retry window.
func applyRetryFloor(drConfig destinationreader.Config, retry time.Duration) destinationreader.Config {
	if retry > drConfig.AttemptCacheTTL.Duration() {
		drConfig.AttemptCacheTTL = *commonconfig.MustNewDuration(retry)
	}
	return drConfig
}

// NewFactory creates a Solana AccessorFactory.
func NewFactory(
	lggr logger.Logger,
	remoteConfig RemoteConfig,
	localSettings map[protocol.ChainSelector]localConfig,
) chainaccess.AccessorFactory {
	if remoteConfig.MaxRetryDuration == 0 {
		remoteConfig.MaxRetryDuration = defaultMaxRetryDuration
	}
	return &factory{
		lggr:         lggr,
		remoteConfig: remoteConfig,
		localConfigs: localSettings,
	}
}

// GetAccessor creates a chainaccess.Accessor for the given Solana chain.
func (f *factory) GetAccessor(ctx context.Context, chainSelector protocol.ChainSelector) (_ chainaccess.Accessor, err error) {
	family, err := chainsel.GetSelectorFamily(uint64(chainSelector))
	if err != nil {
		return nil, fmt.Errorf("failed to get selector family for %d - update chain-selectors library?: %w", chainSelector, err)
	}
	if family != chainsel.FamilySolana {
		return nil, fmt.Errorf("skipping chain, only solana is supported for chain %d, family %s", chainSelector, family)
	}

	strSelector := chainselector.Format(chainSelector)
	settings, ok := f.localConfigs[chainSelector]
	if !ok || len(settings.nodes) == 0 {
		return nil, fmt.Errorf("no RPC nodes available for chain %d", chainSelector)
	}

	destCfg, err := f.remoteConfig.destinationConfig(strSelector)
	if err != nil {
		return nil, fmt.Errorf("invalid configuration for chain %d: %w", chainSelector, err)
	}

	// Each accessor owns a newly constructed RPC client.
	client, err := solanarpc.NewClient(ctx, solanarpc.Config{
		ChainID:              settings.chainID,
		Nodes:                settings.nodes,
		RPCTimeout:           settings.rpcTimeout,
		HistoryMonitorPeriod: settings.historyMonitorPeriod,
	}, f.lggr)
	if err != nil {
		return nil, fmt.Errorf("create RPC transport for chain %d: %w", chainSelector, err)
	}

	// Attach the chain selector once here. Each component adds its own name with Named.
	lggr := logger.With(f.lggr, "chainSelector", chainSelector)

	a := &accessor{
		lggr:          lggr,
		chainSelector: chainSelector,
		chainID:       settings.chainID,
		rpc:           client,
		txConfig:      settings.transmitter,
		keyName:       destCfg.TransmitterKeyName,
	}
	success := false
	defer func() {
		if success {
			return
		}
		if closeErr := a.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close accessor after construction failure: %w", closeErr))
		}
	}()

	if f.hasSourceConfig(strSelector) {
		sourceReader, lp, err := f.newSourceReader(lggr, chainSelector, strSelector, settings, client)
		if err != nil {
			return nil, err
		}

		a.sourceLogPoller = lp
		a.sourceReader = sourceReader
		if startErr := lp.Start(ctx); startErr != nil {
			return nil, fmt.Errorf("start logpoller: %w", startErr)
		}
	}

	if a.keyName != "" {
		estimator, err := newFeeEstimator(settings, client, lggr)
		if err != nil {
			return nil, fmt.Errorf("create fee estimator for chain %d: %w", chainSelector, err)
		}
		a.feeEstimator = estimator
		if err = estimator.Start(ctx); err != nil {
			return nil, fmt.Errorf("start fee estimator: %w", err)
		}
	}

	if f.remoteConfig.FeeQuoterAddresses[strSelector] != "" {
		a.gasPriceReader = pricereader.NewGasPriceReader(a.feeEstimator)
	}
	if destCfg.OffRampAddress != "" {
		destReader, err := f.newDestinationComponents(lggr, chainSelector, settings, client, destCfg, a)
		if err != nil {
			return nil, err
		}
		a.destinationReader = destReader
	}
	success = true
	return a, nil
}

func (c RemoteConfig) destinationConfig(selector string) (chainaccess.DestinationChainConfig, error) {
	dest, configured := c.DestinationChain[selector]
	feeQuoter := c.FeeQuoterAddresses[selector]
	if !configured && feeQuoter == "" {
		return dest, nil
	}

	if feeQuoter == "" {
		if dest.OffRampAddress == "" {
			return chainaccess.DestinationChainConfig{}, errors.New("set off_ramp_address for execution or fee_quoter_addresses for pricing")
		}
		dest.TransmitterKeyName = cmp.Or(dest.TransmitterKeyName, transmitter.DefaultKeyName)
		return dest, nil
	}

	addr, err := solutil.PublicKeyFromHex(feeQuoter)
	if err != nil {
		return chainaccess.DestinationChainConfig{}, fmt.Errorf("invalid address in fee_quoter_addresses: %w", err)
	}
	if addr.IsZero() {
		return chainaccess.DestinationChainConfig{}, errors.New("the address in fee_quoter_addresses must not be zero")
	}
	if strings.TrimSpace(dest.TransmitterKeyName) == "" {
		return chainaccess.DestinationChainConfig{}, errors.New("the pricer requires an explicit transmitter_key_name")
	}
	return dest, nil
}

func newFeeEstimator(settings localConfig, client *solanarpc.Client, lggr logger.Logger) (fees.Estimator, error) {
	cfg := solconfig.Defaults()
	if err := settings.feeEstimator.ApplyTo(&cfg); err != nil {
		return nil, err
	}
	if cfg.FeeEstimatorMode() == feeestimator.Fixed {
		return fees.NewFixedPriceEstimator(&cfg)
	}
	return fees.NewBlockHistoryEstimator(client.Select, &cfg, lggr, settings.chainID)
}

func (f *factory) hasSourceConfig(strSelector string) bool {
	return f.remoteConfig.OnRampAddresses[strSelector] != "" && f.remoteConfig.RMNRemoteAddresses[strSelector] != ""
}

func (f *factory) newSourceReader(
	lggr logger.Logger,
	chainSelector protocol.ChainSelector,
	strSelector string,
	settings localConfig,
	rpcClient *solanarpc.Client,
) (chainaccess.SourceReader, logpoller.Service, error) {
	onRampAddress, err := solutil.PublicKeyFromHex(f.remoteConfig.OnRampAddresses[strSelector])
	if err != nil {
		return nil, nil, fmt.Errorf("invalid onRamp address for chain %s: %w", strSelector, err)
	}

	rmnAddress, err := solutil.PublicKeyFromHex(f.remoteConfig.RMNRemoteAddresses[strSelector])
	if err != nil {
		return nil, nil, fmt.Errorf("invalid rmnRemote address for chain %s: %w", strSelector, err)
	}

	onrampLPConfig := settings.logPoller
	onrampLPConfig.IncludeReverted = false // reverted ccipSend txs must not reach the source reader
	lp, err := logpoller.NewService(
		rpcClient,
		onRampAddress,
		settings.chainID,
		lggr,
		onrampLPConfig,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("create logpoller service: %w", err)
	}

	reader, rerr := sourcereader.NewSolanaSourceReader(
		onRampAddress,
		rmnAddress,
		chainSelector,
		rpcClient,
		lp,
		lggr,
		sourcereader.DefaultMessageSentEventParser,
	)
	if rerr != nil {
		return nil, nil, fmt.Errorf("create source reader: %w", rerr)
	}

	return reader, lp, nil
}

func (f *factory) newDestinationComponents(
	lggr logger.Logger,
	chainSelector protocol.ChainSelector,
	settings localConfig,
	rpcClient *solanarpc.Client,
	destCfg chainaccess.DestinationChainConfig,
	a *accessor,
) (dr chainaccess.DestinationReader, err error) {
	offRampProgramID, err := solutil.PublicKeyFromHex(destCfg.OffRampAddress)
	if err != nil {
		return nil, fmt.Errorf("invalid off_ramp_address for chain %d: %w", chainSelector, err)
	}

	if destCfg.RmnAddress == "" {
		return nil, fmt.Errorf("chain %d requires rmn_address when off_ramp_address is set", chainSelector)
	}
	rmnRemoteAddr, err := solutil.PublicKeyFromHex(destCfg.RmnAddress)
	if err != nil {
		return nil, fmt.Errorf("invalid rmn_address for destination chain %d: %w", chainSelector, err)
	}

	// Reconfigure gobindings to use the correct offramp program ID
	solutil.SetProgramID(&ccip_offramp.ProgramID, ccip_offramp.ParseInstructionWithoutAccounts, offRampProgramID)

	offrampLPConfig := settings.logPoller
	offrampLPConfig.IncludeReverted = true // execution-attempt poller needs failed txs for HasHonestAttempt
	lp, err := logpoller.NewService(
		rpcClient,
		offRampProgramID,
		settings.chainID,
		lggr,
		offrampLPConfig,
	)
	if err != nil {
		return nil, fmt.Errorf("offramp logpoller for chain %d: %w", chainSelector, err)
	}

	defer func() {
		if err == nil {
			return
		}
		// clean up resources on error
		if dr != nil {
			if closer, ok := dr.(services.Service); ok {
				_ = closer.Close()
			}
			return
		}
		_ = lp.Close()
	}()

	drConfig := applyRetryFloor(settings.destinationReader, f.remoteConfig.MaxRetryDuration)

	// note: we don't start logpoller here because dest reader owns its Start/Close lifecycle
	dr, err = destinationreader.NewDestinationReader(destinationreader.Params{
		Lggr:             lggr,
		ChainSelector:    chainSelector,
		OfframpProgramID: offRampProgramID,
		RMNRemoteAddress: rmnRemoteAddr,
		RPC:              rpcClient,
		LogPoller:        lp,
		Config:           drConfig,
		FeeEstimator:     a.feeEstimator,
	})
	if err != nil {
		return nil, fmt.Errorf("destination reader for chain %d: %w", chainSelector, err)
	}

	a.offrampProgramID = offRampProgramID

	return dr, nil
}
