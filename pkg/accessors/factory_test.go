package accessors

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gagliardetto/solana-go"
	"github.com/stretchr/testify/require"

	chainsel "github.com/smartcontractkit/chain-selectors"
	"github.com/smartcontractkit/chainlink-ccv/pkg/chainaccess"
	"github.com/smartcontractkit/chainlink-ccv/protocol"
	"github.com/smartcontractkit/chainlink-common/keystore"
	"github.com/smartcontractkit/chainlink-common/pkg/config"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	commontests "github.com/smartcontractkit/chainlink-common/pkg/utils/tests"
	solconfig "github.com/smartcontractkit/chainlink-solana/pkg/solana/config"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/ccip_offramp"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/committee_verifier"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/fee_quoter"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/chainselector"
	ccip "github.com/smartcontractkit/chainlink-ccip-solana/pkg/config"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/destinationreader"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/feeestimator"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/solanarpc"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/solutil"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/transmitter"
)

func testSolSelector() protocol.ChainSelector {
	return protocol.ChainSelector(chainsel.TEST_22222222222222222222222222222222222222222222.Selector)
}

func mustNodes(t *testing.T, urls ...string) []*solconfig.Node {
	t.Helper()
	nodes := make([]*solconfig.Node, 0, len(urls))
	for _, u := range urls {
		name := "primary"
		nodes = append(nodes, &solconfig.Node{Name: &name, URL: config.MustParseURL(u)})
	}
	require.NoError(t, solanarpc.ValidateAndNormalizeNodes(nodes))
	return nodes
}

func testSolLocalSetting(t *testing.T) (protocol.ChainSelector, string, localConfig) {
	t.Helper()
	sel := testSolSelector()
	return sel, chainselector.Format(sel), localConfig{
		chainID:              "ccip-solana-factory-test",
		nodes:                mustNodes(t, "http://127.0.0.1:9"),
		rpcTimeout:           ccip.DefaultRPCRequestTimeout,
		historyMonitorPeriod: solanarpc.DefaultHistoryMonitorPeriod,
	}
}

// accessorFixture holds inputs to NewFactory plus the selector passed to GetAccessor.
type accessorFixture struct {
	sel           protocol.ChainSelector
	remoteConfig  RemoteConfig
	localSettings map[protocol.ChainSelector]localConfig
}

func TestGetAccessor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	evmSel := protocol.ChainSelector(chainsel.ETHEREUM_MAINNET.Selector)
	evmRPCURL := "http://127.0.0.1:9"

	tests := []struct {
		name         string
		fixture      func(t *testing.T) accessorFixture
		wantErr      bool
		errSubstring string
		assertAcc    func(t *testing.T, acc chainaccess.Accessor)
	}{
		{
			name: "non_solana_selector_rejected",
			fixture: func(t *testing.T) accessorFixture {
				t.Helper()
				return accessorFixture{
					sel: evmSel,
					localSettings: map[protocol.ChainSelector]localConfig{
						evmSel: {chainID: "1", nodes: mustNodes(t, evmRPCURL)},
					},
				}
			},
			wantErr:      true,
			errSubstring: "only solana is supported",
		},
		{
			name: "missing_rpc_url",
			fixture: func(t *testing.T) accessorFixture {
				t.Helper()
				sel, strSel, settings := testSolLocalSetting(t)
				settings.nodes = nil
				return accessorFixture{
					sel: sel,
					remoteConfig: RemoteConfig{
						OnRampAddresses: map[string]string{
							strSel: solutil.PublicKeyToHex(ccip_offramp.ProgramID),
						},
						RMNRemoteAddresses: map[string]string{
							strSel: solutil.PublicKeyToHex(committee_verifier.ProgramID),
						},
					},
					localSettings: map[protocol.ChainSelector]localConfig{sel: settings},
				}
			},
			wantErr:      true,
			errSubstring: "no RPC nodes available",
		},
		{
			name: "missing_chain_settings",
			fixture: func(t *testing.T) accessorFixture {
				t.Helper()
				sel, strSel, _ := testSolLocalSetting(t)
				return accessorFixture{
					sel: sel,
					remoteConfig: RemoteConfig{
						OnRampAddresses: map[string]string{
							strSel: solutil.PublicKeyToHex(ccip_offramp.ProgramID),
						},
						RMNRemoteAddresses: map[string]string{
							strSel: solutil.PublicKeyToHex(committee_verifier.ProgramID),
						},
					},
					localSettings: map[protocol.ChainSelector]localConfig{},
				}
			},
			wantErr:      true,
			errSubstring: "no RPC nodes available",
		},
		{
			name: "invalid_onRamp_address",
			fixture: func(t *testing.T) accessorFixture {
				t.Helper()
				sel, strSel, settings := testSolLocalSetting(t)
				return accessorFixture{
					sel: sel,
					remoteConfig: RemoteConfig{
						OnRampAddresses: map[string]string{
							strSel: "not-valid-hex",
						},
						RMNRemoteAddresses: map[string]string{
							strSel: solutil.PublicKeyToHex(committee_verifier.ProgramID),
						},
					},
					localSettings: map[protocol.ChainSelector]localConfig{sel: settings},
				}
			},
			wantErr:      true,
			errSubstring: "invalid onRamp address",
		},
		{
			name: "invalid_rmnRemote_address",
			fixture: func(t *testing.T) accessorFixture {
				t.Helper()
				sel, strSel, settings := testSolLocalSetting(t)
				return accessorFixture{
					sel: sel,
					remoteConfig: RemoteConfig{
						OnRampAddresses: map[string]string{
							strSel: solutil.PublicKeyToHex(ccip_offramp.ProgramID),
						},
						RMNRemoteAddresses: map[string]string{
							strSel: "0xdead",
						},
					},
					localSettings: map[protocol.ChainSelector]localConfig{sel: settings},
				}
			},
			wantErr:      true,
			errSubstring: "invalid rmnRemote address",
		},
		{
			name: "destination_invalid_offRamp_hex",
			fixture: func(t *testing.T) accessorFixture {
				t.Helper()
				sel, strSel, settings := testSolLocalSetting(t)
				return accessorFixture{
					sel: sel,
					remoteConfig: RemoteConfig{
						DestinationChain: map[string]chainaccess.DestinationChainConfig{
							strSel: {OffRampAddress: "not-32-bytes"},
						},
					},
					localSettings: map[protocol.ChainSelector]localConfig{sel: settings},
				}
			},
			wantErr:      true,
			errSubstring: "invalid off_ramp_address",
		},
		{
			name: "destination_no_rpc_url_on_chain_info",
			fixture: func(t *testing.T) accessorFixture {
				t.Helper()
				sel, strSel, _ := testSolLocalSetting(t)
				settingsNoURL := localConfig{
					chainID: "ccip-solana-factory-test-no-url",
				}
				return accessorFixture{
					sel: sel,
					remoteConfig: RemoteConfig{
						DestinationChain: map[string]chainaccess.DestinationChainConfig{
							strSel: {},
						},
					},
					localSettings: map[protocol.ChainSelector]localConfig{sel: settingsNoURL},
				}
			},
			wantErr:      true,
			errSubstring: "no RPC nodes available",
		},
		{
			name: "source_only_wires_source_reader",
			fixture: func(t *testing.T) accessorFixture {
				t.Helper()
				sel, strSel, settings := testSolLocalSetting(t)
				return accessorFixture{
					sel: sel,
					remoteConfig: RemoteConfig{
						OnRampAddresses: map[string]string{
							strSel: solutil.PublicKeyToHex(ccip_offramp.ProgramID),
						},
						RMNRemoteAddresses: map[string]string{
							strSel: solutil.PublicKeyToHex(committee_verifier.ProgramID),
						},
					},
					localSettings: map[protocol.ChainSelector]localConfig{sel: settings},
				}
			},
			wantErr: false,
			assertAcc: func(t *testing.T, acc chainaccess.Accessor) {
				t.Helper()
				t.Cleanup(func() { require.NoError(t, acc.Close()) })

				sr, sErr := acc.SourceReader()
				require.NoError(t, sErr)
				require.NotNil(t, sr)

				_, dErr := acc.DestinationReader()
				require.Error(t, dErr)
				require.Contains(t, dErr.Error(), "not configured")

				_, cErr := acc.ContractTransmitter()
				require.Error(t, cErr)
				require.Contains(t, cErr.Error(), "not configured")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fx := tc.fixture(t)
			f := NewFactory(logger.Nop(), fx.remoteConfig, fx.localSettings)
			acc, err := f.GetAccessor(ctx, fx.sel)
			if tc.wantErr {
				require.Error(t, err)
				if tc.errSubstring != "" {
					require.Contains(t, err.Error(), tc.errSubstring)
				}
				require.Nil(t, acc)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, acc)
			if tc.assertAcc != nil {
				tc.assertAcc(t, acc)
			}
		})
	}
}

func TestCreateAccessorFactory_loadsLocalConfig(t *testing.T) {
	ctx := context.Background()

	sel, strSel, _ := testSolLocalSetting(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "solana-config.toml")
	require.NoError(t, os.WriteFile(path, []byte(`
[chains."`+strSel+`"]
[[chains."`+strSel+`".nodes]]
name = "primary"
url = "http://127.0.0.1:9"
`), 0o600))
	t.Setenv(ccip.SolanaConfigPathEnv, path)

	fac, err := CreateAccessorFactory(logger.Nop(), chainaccess.GenericConfig{
		CommitteeConfig: chainaccess.CommitteeConfig{
			OnRampAddresses: map[string]string{
				strSel: solutil.PublicKeyToHex(ccip_offramp.ProgramID),
			},
			RMNRemoteAddresses: map[string]string{
				strSel: solutil.PublicKeyToHex(committee_verifier.ProgramID),
			},
		},
	})
	require.NoError(t, err)

	acc, err := fac.GetAccessor(ctx, sel)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, acc.Close()) })

	sr, err := acc.SourceReader()
	require.NoError(t, err)
	require.NotNil(t, sr)
}

func TestGetAccessorCreatesIndependentClients(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sel, strSel, settings := testSolLocalSetting(t)
	f := NewFactory(
		logger.Nop(),
		RemoteConfig{
			OnRampAddresses: map[string]string{
				strSel: solutil.PublicKeyToHex(ccip_offramp.ProgramID),
			},
			RMNRemoteAddresses: map[string]string{
				strSel: solutil.PublicKeyToHex(committee_verifier.ProgramID),
			},
		},
		map[protocol.ChainSelector]localConfig{sel: settings},
	)

	first, err := f.GetAccessor(ctx, sel)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, first.Close()) })

	second, err := f.GetAccessor(ctx, sel)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, second.Close()) })

	firstAccessor := first.(*accessor)
	secondAccessor := second.(*accessor)
	require.NotSame(t, firstAccessor.rpc, secondAccessor.rpc)
	require.NoError(t, first.Close())
	require.NoError(t, second.Close())
}

// TestNewFactory_DefaultsMaxRetryDuration pins the factory boundary default: an omitted
// retry duration must give the executor's default retry window, so the attempt cache
// does not shrink to the poller lookback. The pattern mirrors the pinned EVM factory.
func TestNewFactory_DefaultsMaxRetryDuration(t *testing.T) {
	t.Parallel()

	sel, strSel, settings := testSolLocalSetting(t)
	remoteConfig := RemoteConfig{
		OnRampAddresses: map[string]string{
			strSel: solutil.PublicKeyToHex(ccip_offramp.ProgramID),
		},
		RMNRemoteAddresses: map[string]string{
			strSel: solutil.PublicKeyToHex(committee_verifier.ProgramID),
		},
	}

	t.Run("omitted_duration_gets_executor_default", func(t *testing.T) {
		t.Parallel()
		f := NewFactory(logger.Test(t), remoteConfig, map[protocol.ChainSelector]localConfig{sel: settings})
		require.Equal(t, defaultMaxRetryDuration, f.(*factory).remoteConfig.MaxRetryDuration)
	})

	t.Run("explicit_duration_is_kept", func(t *testing.T) {
		t.Parallel()
		explicit := remoteConfig
		explicit.MaxRetryDuration = 2 * time.Hour
		f := NewFactory(logger.Test(t), explicit, map[protocol.ChainSelector]localConfig{sel: settings})
		require.Equal(t, 2*time.Hour, f.(*factory).remoteConfig.MaxRetryDuration)
	})
}

// TestApplyRetryFloor pins the retry floor: the attempt cache TTL must cover the
// configured MaxRetryDuration, and a longer configured TTL must survive.
func TestApplyRetryFloor(t *testing.T) {
	t.Parallel()

	base := destinationreader.DefaultConfig() // TTL = 15m lookback

	t.Run("longer_retry_raises_ttl", func(t *testing.T) {
		t.Parallel()
		got := applyRetryFloor(base, 8*time.Hour)
		require.Equal(t, 8*time.Hour, got.AttemptCacheTTL.Duration())
	})

	t.Run("shorter_retry_keeps_configured_ttl", func(t *testing.T) {
		t.Parallel()
		cfg := base
		cfg.AttemptCacheTTL = *config.MustNewDuration(24 * time.Hour)
		got := applyRetryFloor(cfg, 8*time.Hour)
		require.Equal(t, 24*time.Hour, got.AttemptCacheTTL.Duration())
	})

	t.Run("zero_retry_keeps_configured_ttl", func(t *testing.T) {
		t.Parallel()
		got := applyRetryFloor(base, 0)
		require.Equal(t, base.AttemptCacheTTL, got.AttemptCacheTTL)
	})
}

func TestValidateRemoteChainsHaveLocalConfig(t *testing.T) {
	t.Parallel()

	sel, strSel, settings := testSolLocalSetting(t)
	sel333 := protocol.ChainSelector(chainsel.TEST_33333333333333333333333333333333333333333333.Selector)
	strSel333 := chainselector.Format(sel333)
	evmSel := protocol.ChainSelector(chainsel.ETHEREUM_MAINNET.Selector)

	tests := []struct {
		name         string
		remoteConfig RemoteConfig
		local        map[protocol.ChainSelector]localConfig
		wantErr      bool
		errContains  string
	}{
		{
			name: "ignores_partial_source_config",
			remoteConfig: RemoteConfig{
				OnRampAddresses: map[string]string{strSel: solutil.PublicKeyToHex(ccip_offramp.ProgramID)},
			},
			local: map[protocol.ChainSelector]localConfig{},
		},
		{
			name: "missing_source_config_when_both_addresses_set",
			remoteConfig: RemoteConfig{
				OnRampAddresses: map[string]string{
					strSel: solutil.PublicKeyToHex(ccip_offramp.ProgramID),
				},
				RMNRemoteAddresses: map[string]string{
					strSel: solutil.PublicKeyToHex(committee_verifier.ProgramID),
				},
			},
			local:       map[protocol.ChainSelector]localConfig{},
			wantErr:     true,
			errContains: "missing RPC for chains in remote config",
		},
		{
			name: "missing_pricer_config",
			remoteConfig: RemoteConfig{
				FeeQuoterAddresses: map[string]string{strSel: solutil.PublicKeyToHex(fee_quoter.ProgramID)},
			},
			wantErr:     true,
			errContains: strSel,
		},
		{
			name: "missing_destination_config",
			remoteConfig: RemoteConfig{
				DestinationChain: map[string]chainaccess.DestinationChainConfig{
					strSel: {OffRampAddress: solutil.PublicKeyToHex(ccip_offramp.ProgramID)},
				},
			},
			local:       map[protocol.ChainSelector]localConfig{},
			wantErr:     true,
			errContains: "missing RPC for chains in remote config",
		},
		{
			name: "matching_local_config",
			remoteConfig: RemoteConfig{
				DestinationChain: map[string]chainaccess.DestinationChainConfig{
					strSel: {OffRampAddress: solutil.PublicKeyToHex(ccip_offramp.ProgramID)},
				},
			},
			local: map[protocol.ChainSelector]localConfig{sel: settings},
		},
		{
			name: "skips_non_solana_selectors",
			remoteConfig: RemoteConfig{
				DestinationChain: map[string]chainaccess.DestinationChainConfig{
					chainselector.Format(evmSel): {},
				},
			},
			local: map[protocol.ChainSelector]localConfig{},
		},
		{
			name: "non_canonical_job_selector",
			remoteConfig: RemoteConfig{
				DestinationChain: map[string]chainaccess.DestinationChainConfig{"0" + strSel: {}},
			},
			local:       map[protocol.ChainSelector]localConfig{sel: settings},
			wantErr:     true,
			errContains: "non-canonical decimal string",
		},
		{
			name: "invalid_job_selector",
			remoteConfig: RemoteConfig{
				DestinationChain: map[string]chainaccess.DestinationChainConfig{
					"not-a-selector": {},
				},
			},
			local:       map[protocol.ChainSelector]localConfig{},
			wantErr:     true,
			errContains: "chain selector in remote config",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := validateRemoteChainsHaveLocalConfig(tc.remoteConfig, tc.local)
			if tc.wantErr {
				require.Error(t, err)
				if tc.errContains != "" {
					require.Contains(t, err.Error(), tc.errContains)
				}
				return
			}
			require.NoError(t, err)
		})
	}

	t.Run("lists_all_missing_selectors", func(t *testing.T) {
		t.Parallel()
		err := validateRemoteChainsHaveLocalConfig(RemoteConfig{
			OnRampAddresses: map[string]string{
				strSel:    solutil.PublicKeyToHex(ccip_offramp.ProgramID),
				strSel333: solutil.PublicKeyToHex(ccip_offramp.ProgramID),
			},
			RMNRemoteAddresses: map[string]string{
				strSel:    solutil.PublicKeyToHex(committee_verifier.ProgramID),
				strSel333: solutil.PublicKeyToHex(committee_verifier.ProgramID),
			},
		}, map[protocol.ChainSelector]localConfig{})
		require.Error(t, err)
		require.Contains(t, err.Error(), strSel)
		require.Contains(t, err.Error(), strSel333)
	})
}

func TestCreateAccessorFactoryRejectsNonCanonicalLocalSelector(t *testing.T) {
	_, strSel, _ := testSolLocalSetting(t)
	path := filepath.Join(t.TempDir(), "solana-config.toml")
	require.NoError(t, os.WriteFile(path, []byte(`
[chains."`+strSel+`"]
[[chains."`+strSel+`".nodes]]
name = "primary"
url = "http://127.0.0.1:9"
[chains."0`+strSel+`"]
[[chains."0`+strSel+`".nodes]]
name = "other"
url = "http://127.0.0.1:10"
`), 0o600))
	t.Setenv(ccip.SolanaConfigPathEnv, path)
	_, err := CreateAccessorFactory(logger.Nop(), chainaccess.GenericConfig{})
	require.ErrorContains(t, err, "non-canonical decimal string")
}

func TestLoadLocalChainConfigsHistoryMonitorPeriodDefault(t *testing.T) {
	sel, strSel, _ := testSolLocalSetting(t)
	path := filepath.Join(t.TempDir(), "solana-config.toml")
	require.NoError(t, os.WriteFile(path, []byte(`
[chains."`+strSel+`"]
[[chains."`+strSel+`".nodes]]
name = "primary"
url = "http://127.0.0.1:9"
`), 0o600))
	t.Setenv(ccip.SolanaConfigPathEnv, path)

	configs, err := loadLocalChainConfigs(logger.Nop())
	require.NoError(t, err)
	require.Equal(t, solanarpc.DefaultHistoryMonitorPeriod, configs[sel].historyMonitorPeriod)
}

func TestPricerFactoryWithSigningKey(t *testing.T) {
	commontests.VerifyNoLeaks(t)
	sel, selector, _ := testSolLocalSetting(t)
	path := filepath.Join(t.TempDir(), "solana-config.toml")
	require.NoError(t, os.WriteFile(path, []byte(`
[[chains."`+selector+`".nodes]]
name = "primary"
url = "http://127.0.0.1:9"
[chains."`+selector+`".fee_estimator]
mode = "fixed"
compute_unit_price_default = 50000
`), 0o600))
	t.Setenv(ccip.SolanaConfigPathEnv, path)
	var remoteConfig chainaccess.GenericConfig
	remoteConfig.FeeQuoterAddresses = map[string]string{selector: solutil.PublicKeyToHex(fee_quoter.ProgramID)}
	remoteConfig.ChainConfiguration = map[string]chainaccess.DestinationChainConfig{
		selector: {
			TransmitterKeyName: "pricer",
			RmnAddress:         solutil.PublicKeyToHex(committee_verifier.ProgramID),
		},
	}
	factory, err := CreateAccessorFactory(logger.Nop(), remoteConfig)
	require.NoError(t, err)
	acc, err := factory.GetAccessor(t.Context(), sel)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, acc.Close()) })
	a := acc.(*accessor)
	reader, err := acc.GasPriceReader()
	require.NoError(t, err)
	price, err := reader.GetGasPrice(t.Context())
	require.NoError(t, err)
	require.Equal(t, "50000000000000000000000000", price.ExecutionFee.ToInt().String())
	require.Zero(t, price.DAFee.ToInt().Sign())
	require.Nil(t, a.txServices)
	ks, err := keystore.LoadKeystore(t.Context(), keystore.NewMemoryStorage(), "test-password", keystore.WithScryptParams(keystore.FastScryptParams))
	require.NoError(t, err)
	require.Error(t, a.SetKeystore(t.Context(), ks))
	require.Nil(t, a.txServices)
	created, err := ks.CreateKeys(t.Context(), keystore.CreateKeysRequest{Keys: []keystore.CreateKeyRequest{{KeyName: "pricer", KeyType: keystore.Ed25519}}})
	require.NoError(t, err)
	require.NoError(t, a.SetKeystore(t.Context(), ks))
	require.NotNil(t, a.txServices)
	require.Equal(t, created.Keys[0].KeyInfo.PublicKey, a.txServices.FeePayer().Bytes())
	require.NoError(t, a.txServices.Ready())
	require.ErrorContains(t, a.SetKeystore(t.Context(), ks), "already set")
	_, err = acc.DestinationReader()
	require.Error(t, err)
	_, err = acc.ContractTransmitter()
	require.Error(t, err)
}

func TestInvalidDestinationConfig(t *testing.T) {
	sel, selector, settings := testSolLocalSetting(t)
	local := map[protocol.ChainSelector]localConfig{sel: settings}
	offRamp := solutil.PublicKeyToHex(ccip_offramp.ProgramID)
	rmn := solutil.PublicKeyToHex(committee_verifier.ProgramID)
	fq := solutil.PublicKeyToHex(fee_quoter.ProgramID)

	empty := &chainaccess.DestinationChainConfig{}
	keyOnly := &chainaccess.DestinationChainConfig{TransmitterKeyName: "pricer"}
	blankKey := &chainaccess.DestinationChainConfig{TransmitterKeyName: " "}
	executor := &chainaccess.DestinationChainConfig{OffRampAddress: offRamp, RmnAddress: rmn}
	rmnOnly := &chainaccess.DestinationChainConfig{RmnAddress: rmn, TransmitterKeyName: "pricer"}
	offRampOnly := &chainaccess.DestinationChainConfig{OffRampAddress: offRamp, TransmitterKeyName: "pricer"}

	for _, tc := range []struct {
		name      string
		dest      *chainaccess.DestinationChainConfig
		feeQuoter string
		want      string
	}{
		{"empty destination", empty, "", "set off_ramp_address"},
		{"key only", keyOnly, "", "set off_ramp_address"},
		{"missing chain configuration", nil, fq, "explicit transmitter_key_name"},
		{"blank pricer key", blankKey, fq, "explicit transmitter_key_name"},
		{"no executor key fallback", executor, fq, "explicit transmitter_key_name"},
		{"RMN without a Fee Quoter or OffRamp", rmnOnly, "", "set off_ramp_address"},
		{"missing RMN", offRampOnly, fq, "requires rmn_address"},
		{"invalid Fee Quoter", nil, "invalid", "invalid address in fee_quoter_addresses"},
		{"zero Fee Quoter", nil, solutil.PublicKeyToHex(solana.PublicKey{}), "must not be zero"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var remote RemoteConfig
			if tc.dest != nil {
				remote.DestinationChain = map[string]chainaccess.DestinationChainConfig{selector: *tc.dest}
			}
			if tc.feeQuoter != "" {
				remote.FeeQuoterAddresses = map[string]string{selector: tc.feeQuoter}
			}
			acc, err := NewFactory(logger.Nop(), remote, local).GetAccessor(t.Context(), sel)
			if acc != nil {
				t.Cleanup(func() { require.NoError(t, acc.Close()) })
			}
			require.ErrorContains(t, err, selector)
			require.ErrorContains(t, err, tc.want)
			require.Nil(t, acc)
		})
	}
}

func TestDestinationRequiresValidFeeConfig(t *testing.T) {
	sel, selector, settings := testSolLocalSetting(t)
	settings.feeEstimator = feeestimator.Config{Mode: feeestimator.Fixed}
	remote := RemoteConfig{DestinationChain: map[string]chainaccess.DestinationChainConfig{
		selector: {OffRampAddress: solutil.PublicKeyToHex(ccip_offramp.ProgramID), RmnAddress: solutil.PublicKeyToHex(committee_verifier.ProgramID)},
	}}
	factory := NewFactory(logger.Nop(), remote, map[protocol.ChainSelector]localConfig{sel: settings})
	acc, err := factory.GetAccessor(t.Context(), sel)
	require.ErrorContains(t, err, "fixed CU price 0")
	require.Nil(t, acc)
}

func TestExecutorWithoutFeeQuoter(t *testing.T) {
	sel, selector, settings := testSolLocalSetting(t)
	settings.feeEstimator = feeestimator.Config{Mode: feeestimator.Fixed, ComputeUnitPriceDefault: 50_000}
	remote := RemoteConfig{DestinationChain: map[string]chainaccess.DestinationChainConfig{
		selector: {
			OffRampAddress: solutil.PublicKeyToHex(ccip_offramp.ProgramID),
			RmnAddress:     solutil.PublicKeyToHex(committee_verifier.ProgramID),
		},
	}}
	f := NewFactory(logger.Nop(), remote, map[protocol.ChainSelector]localConfig{sel: settings})
	acc, err := f.GetAccessor(t.Context(), sel)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, acc.Close()) })

	a := acc.(*accessor)
	_, err = acc.GasPriceReader()
	require.ErrorContains(t, err, "gas price reader is not configured")
	require.Equal(t, transmitter.DefaultKeyName, a.keyName)
	require.Equal(t, uint64(50_000), a.feeEstimator.BaseComputeUnitPrice())
	require.NotNil(t, a.destinationReader)
	require.Nil(t, a.txServices)
}

func TestSharedFeeEstimator(t *testing.T) {
	sel, selector, settings := testSolLocalSetting(t)
	settings.feeEstimator = feeestimator.Config{Mode: feeestimator.BlockHistory, ComputeUnitPriceDefault: 50_000}
	f := NewFactory(logger.Nop(), RemoteConfig{
		FeeQuoterAddresses: map[string]string{selector: solutil.PublicKeyToHex(fee_quoter.ProgramID)},
		DestinationChain: map[string]chainaccess.DestinationChainConfig{selector: {
			OffRampAddress:     solutil.PublicKeyToHex(ccip_offramp.ProgramID),
			RmnAddress:         solutil.PublicKeyToHex(committee_verifier.ProgramID),
			TransmitterKeyName: "executor",
		}},
	}, map[protocol.ChainSelector]localConfig{sel: settings})
	acc, err := f.GetAccessor(t.Context(), sel)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, acc.Close()) })
	a := acc.(*accessor)
	estimator := a.feeEstimator
	require.NotNil(t, estimator)
	reader, err := acc.GasPriceReader()
	require.NoError(t, err)
	ks, err := keystore.LoadKeystore(t.Context(), keystore.NewMemoryStorage(), "test-password", keystore.WithScryptParams(keystore.FastScryptParams))
	require.NoError(t, err)
	_, err = ks.CreateKeys(t.Context(), keystore.CreateKeysRequest{Keys: []keystore.CreateKeyRequest{{KeyName: "executor", KeyType: keystore.Ed25519}}})
	require.NoError(t, err)
	require.NoError(t, a.SetKeystore(t.Context(), ks))
	_, err = acc.ContractTransmitter()
	require.NoError(t, err)
	require.NotNil(t, a.txServices)
	require.NoError(t, a.txServices.Ready())
	require.Same(t, estimator, a.feeEstimator)
	again, err := acc.GasPriceReader()
	require.NoError(t, err)
	require.Same(t, reader, again)
	price, err := reader.GetGasPrice(t.Context())
	require.NoError(t, err)
	require.Equal(t, "50000000000000000000000000", price.ExecutionFee.ToInt().String())
	require.Equal(t, uint64(50_000), estimator.BaseComputeUnitPrice())
	require.NoError(t, a.Close())
	require.Error(t, a.txServices.Ready())
	require.ErrorContains(t, a.SetKeystore(t.Context(), ks), "closed")
}
