package adapters

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Masterminds/semver/v3"
	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"
	"github.com/stretchr/testify/require"

	common_utils "github.com/smartcontractkit/chainlink-ccip/deployment/utils"
	ccvadapters "github.com/smartcontractkit/chainlink-ccv/deployment/adapters"
	cldf_solana "github.com/smartcontractkit/chainlink-deployments-framework/chain/solana"
	"github.com/smartcontractkit/chainlink-deployments-framework/datastore"
	"github.com/smartcontractkit/chainlink-deployments-framework/operations"
	"github.com/smartcontractkit/chainlink-deployments-framework/pkg/logger"

	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/gobindings/v2/latest/committee_verifier"
	"github.com/smartcontractkit/chainlink-ccip-solana/contracts/utils/state"
	"github.com/smartcontractkit/chainlink-ccip-solana/deployment/solcommon"
	cvops "github.com/smartcontractkit/chainlink-ccip-solana/deployment/v2_0_0/operations/committeeverifier"
)

const handoverTestSelector uint64 = 16423721717087811551

func handoverTestBundle(t *testing.T) operations.Bundle {
	t.Helper()
	return operations.NewBundle(t.Context, logger.Test(t), operations.NewMemoryReporter())
}

type handoverStubAccount struct {
	owner solana.PublicKey
	data  []byte
}

// handoverRPCStub answers getAccountInfo for the configured accounts, a JSON-RPC error for the
// failing keys, and a missing account otherwise.
func handoverRPCStub(
	t *testing.T,
	accounts map[solana.PublicKey]handoverStubAccount,
	failing map[solana.PublicKey]bool,
) *rpc.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage   `json:"id"`
			Params []json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Params) == 0 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		var keyStr string
		if err := json.Unmarshal(req.Params[0], &keyStr); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		key := solana.MustPublicKeyFromBase58(keyStr)

		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		account, found := accounts[key]
		switch {
		case failing[key]:
			resp["error"] = map[string]any{"code": -32000, "message": "node is unhealthy"}
		case !found:
			resp["result"] = map[string]any{"context": map[string]any{"slot": 1}, "value": nil}
		default:
			resp["result"] = map[string]any{
				"context": map[string]any{"slot": 1},
				"value": map[string]any{
					"data":       []string{base64.StdEncoding.EncodeToString(account.data), "base64"},
					"executable": false,
					"lamports":   1_000_000,
					"owner":      account.owner.String(),
					"rentEpoch":  0,
					"space":      len(account.data),
				},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(server.Close)
	return rpc.New(server.URL)
}

func handoverTimelockRef(t *testing.T) (datastore.AddressRef, solana.PublicKey) {
	t.Helper()
	ref := datastore.AddressRef{
		ChainSelector: handoverTestSelector,
		Type:          datastore.ContractType(common_utils.RBACTimelock),
		Version:       semver.MustParse("1.6.0"),
		Qualifier:     common_utils.CLLQualifier,
		Address:       solana.NewWallet().PublicKey().String() + ".timelock",
	}
	signer, found, err := solcommon.FindTimelockSignerPDA([]datastore.AddressRef{ref}, handoverTestSelector, common_utils.CLLQualifier)
	require.NoError(t, err)
	require.True(t, found)
	return ref, signer
}

func verifierConfigAccount(t *testing.T, program, owner solana.PublicKey) handoverStubAccount {
	t.Helper()
	var buf bytes.Buffer
	buf.Write(committee_verifier.Account_Config[:])
	require.NoError(t, committee_verifier.Config{
		Version: 1,
		Bump:    1,
		Owner:   owner,
	}.MarshalWithEncoder(bin.NewBorshEncoder(&buf)))

	return handoverStubAccount{owner: program, data: buf.Bytes()}
}

func verifierRef(program solana.PublicKey) datastore.AddressRef {
	return datastore.AddressRef{
		ChainSelector: handoverTestSelector,
		Type:          datastore.ContractType(cvops.ContractType),
		Version:       cvops.Version,
		Address:       program.String(),
	}
}

func TestVerifierRefsForHandover_RequiresTimelock(t *testing.T) {
	_, err := verifierRefsForHandover(handoverTestBundle(t), cldf_solana.Chain{},
		ccvadapters.CommitteeVerifierDeployInput{ChainSelector: handoverTestSelector}, nil)
	require.ErrorContains(t, err, "deploy MCMS first, or set DeployerKeyOwned")
}

func TestVerifierRefsForHandover_SkipsOtherContracts(t *testing.T) {
	timelock, _ := handoverTimelockRef(t)
	other := datastore.AddressRef{ChainSelector: handoverTestSelector, Type: "Router", Address: solana.NewWallet().PublicKey().String()}

	refs, err := verifierRefsForHandover(handoverTestBundle(t), cldf_solana.Chain{},
		ccvadapters.CommitteeVerifierDeployInput{ChainSelector: handoverTestSelector, ExistingAddresses: []datastore.AddressRef{timelock}},
		[]datastore.AddressRef{other})
	require.NoError(t, err)
	require.Empty(t, refs, "only committee verifier programs are handed over here")
}

func TestVerifierRefsForHandover_FiltersByTimelockOwnership(t *testing.T) {
	t.Parallel()
	timelockRef, timelockSigner := handoverTimelockRef(t)
	deployer := solana.NewWallet().PrivateKey

	deployerOwnedProgram := solana.NewWallet().PublicKey()
	timelockOwnedProgram := solana.NewWallet().PublicKey()
	accounts := map[solana.PublicKey]handoverStubAccount{}
	for _, tc := range []struct {
		program solana.PublicKey
		owner   solana.PublicKey
	}{
		{program: deployerOwnedProgram, owner: deployer.PublicKey()},
		{program: timelockOwnedProgram, owner: timelockSigner},
	} {
		configPDA, _, err := state.FindConfigPDA(tc.program)
		require.NoError(t, err)
		accounts[configPDA] = verifierConfigAccount(t, tc.program, tc.owner)
	}

	chain := cldf_solana.Chain{
		Selector:    handoverTestSelector,
		Client:      handoverRPCStub(t, accounts, nil),
		DeployerKey: &deployer,
	}
	deployerRef := verifierRef(deployerOwnedProgram)
	timelockRefVerifier := verifierRef(timelockOwnedProgram)

	refs, err := verifierRefsForHandover(handoverTestBundle(t), chain,
		ccvadapters.CommitteeVerifierDeployInput{
			ChainSelector:     handoverTestSelector,
			ExistingAddresses: []datastore.AddressRef{timelockRef},
		},
		[]datastore.AddressRef{deployerRef, timelockRefVerifier})
	require.NoError(t, err)
	require.Equal(t, []datastore.AddressRef{deployerRef}, refs,
		"deployer-owned verifiers are handed over, timelock-owned verifiers are not")
}

func TestVerifierRefsForHandover_PropagatesErrors(t *testing.T) {
	t.Parallel()
	timelockRef, _ := handoverTimelockRef(t)

	t.Run("invalid verifier address", func(t *testing.T) {
		t.Parallel()
		badRef := verifierRef(solana.NewWallet().PublicKey())
		badRef.Address = "not-a-public-key"

		_, err := verifierRefsForHandover(handoverTestBundle(t), cldf_solana.Chain{},
			ccvadapters.CommitteeVerifierDeployInput{
				ChainSelector:     handoverTestSelector,
				ExistingAddresses: []datastore.AddressRef{timelockRef},
			},
			[]datastore.AddressRef{badRef})
		require.ErrorContains(t, err, "parse CommitteeVerifier address")
	})

	t.Run("rpc failure reading verifier config", func(t *testing.T) {
		t.Parallel()
		program := solana.NewWallet().PublicKey()
		configPDA, _, err := state.FindConfigPDA(program)
		require.NoError(t, err)
		chain := cldf_solana.Chain{
			Selector: handoverTestSelector,
			Client:   handoverRPCStub(t, map[solana.PublicKey]handoverStubAccount{}, map[solana.PublicKey]bool{configPDA: true}),
		}

		_, err = verifierRefsForHandover(handoverTestBundle(t), chain,
			ccvadapters.CommitteeVerifierDeployInput{
				ChainSelector:     handoverTestSelector,
				ExistingAddresses: []datastore.AddressRef{timelockRef},
			},
			[]datastore.AddressRef{verifierRef(program)})
		require.ErrorContains(t, err, "node is unhealthy")
	})
}
