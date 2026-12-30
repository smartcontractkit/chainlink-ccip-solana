// Goroutine leak tests use go.uber.org/goleak and chainlink-common/pkg/utils/tests.VerifyNoLeaks.
//
// Do NOT add t.Parallel() to any test in this file. goleak checks goroutines for the
// currently running test; t.Parallel() in the same package can cause false positives
// or negatives when other tests start background workers.
package accessors

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/smartcontractkit/chainlink-ccv/pkg/chainaccess"
	"github.com/smartcontractkit/chainlink-ccv/protocol"
	"github.com/smartcontractkit/chainlink-common/pkg/config"
	"github.com/smartcontractkit/chainlink-common/pkg/logger"
	commontests "github.com/smartcontractkit/chainlink-common/pkg/utils/tests"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/ccip_offramp"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/committee_verifier"
	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/solutil"
)

func newSourceOnlyAccessor(t *testing.T) chainaccess.Accessor {
	t.Helper()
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
	acc, err := f.GetAccessor(ctx, sel)
	require.NoError(t, err)
	a := acc.(*accessor)
	require.Nil(t, a.feeEstimator)
	require.NoError(t, a.SetKeystore(ctx, nil))
	require.Nil(t, a.txServices)
	_, err = acc.SourceReader()
	require.NoError(t, err)
	return acc
}

// TestGoleak_detectsUnclosedSourceLogpoller asserts goleak.Find reports extra goroutines
// when GetAccessor starts the source logpoller but accessor.Close is not called (red path).
func TestGoleak_detectsUnclosedSourceLogpoller(t *testing.T) {
	// Do not add t.Parallel(): see file comment.
	baseline := goleak.IgnoreCurrent()

	acc := newSourceOnlyAccessor(t)
	t.Cleanup(func() { require.NoError(t, acc.Close()) })

	err := goleak.Find(baseline)
	require.Error(t, err, "goleak should detect goroutines left by unclosed source logpoller")
	require.Contains(t, err.Error(), "found unexpected goroutines")
}

// TestGetAccessor_sourceOnly_noLeaks verifies GetAccessor + accessor.Close leave no
// background goroutines when only the source logpoller is wired.
func TestGetAccessor_sourceOnly_noLeaks(t *testing.T) {
	// Do not add t.Parallel(): see file comment.
	commontests.VerifyNoLeaks(t)

	acc := newSourceOnlyAccessor(t)
	t.Cleanup(func() { require.NoError(t, acc.Close()) })
	require.Nil(t, acc.(*accessor).feeEstimator)
}

// TestGetAccessor_destFailureAfterSourceStart_noLeaks verifies destination wiring
// failure rolls back a started source logpoller (no accessor returned, no leak).
// Uses invalid offRamp hex so newDestinationComponents fails before offramp logpoller creation.
func TestGetAccessor_destFailureAfterSourceStart_noLeaks(t *testing.T) {
	// Do not add t.Parallel(): see file comment.
	commontests.VerifyNoLeaks(t)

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
			DestinationChain: map[string]chainaccess.DestinationChainConfig{
				strSel: {OffRampAddress: "not-valid-hex"},
			},
		},
		map[protocol.ChainSelector]localConfig{sel: settings},
	)

	acc, err := f.GetAccessor(ctx, sel)
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid off_ramp_address")
	require.Nil(t, acc)
}

func TestBlockHistoryEstimatorClose(t *testing.T) {
	commontests.VerifyNoLeaks(t)
	sel, selector, settings := testSolLocalSetting(t)
	settings.chainID = ccip_offramp.ProgramID.String()
	settings.feeEstimator.BlockHistoryPollPeriod = *config.MustNewDuration(20 * time.Millisecond)
	var polled atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var result any
		switch req.Method {
		case "getGenesisHash":
			result = settings.chainID
		case "getVersion":
			result = map[string]string{"solana-core": "test"}
		case "getSlot":
			result = 42
		case "getFirstAvailableBlock":
			result = 0
		case "getBlocksWithLimit":
			polled.Store(true)
			result = []uint64{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(server.Close)
	settings.nodes = mustNodes(t, server.URL)
	f := NewFactory(logger.Nop(), RemoteConfig{
		FeeQuoterAddresses: map[string]string{selector: solutil.PublicKeyToHex(ccip_offramp.ProgramID)},
		DestinationChain:   map[string]chainaccess.DestinationChainConfig{selector: {TransmitterKeyName: "pricer"}},
	}, map[protocol.ChainSelector]localConfig{sel: settings})
	acc, err := f.GetAccessor(t.Context(), sel)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, acc.Close()) })
	a := acc.(*accessor)
	require.NotNil(t, a.feeEstimator)
	require.Equal(t, uint64(1), a.feeEstimator.BaseComputeUnitPrice())
	require.ErrorContains(t, a.SetKeystore(t.Context(), nil), "missing signing configuration")
	require.Nil(t, a.txServices)
	require.Eventually(t, polled.Load, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, acc.Close())
}
