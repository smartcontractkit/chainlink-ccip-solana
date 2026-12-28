package testutils

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/smartcontractkit/chainlink-testing-framework/framework/components/blockchain"
	"github.com/smartcontractkit/freeport"
)

// DefaultValidatorFlags are shared by contract tests and integration tests.
// The phased devenv starts its validator through CTF directly; set its flags in devenv/env-phased.toml.
var DefaultValidatorFlags = []string{
	"--alpenglow",            // Activate Alpenglow consensus at genesis.
	"--ticks-per-slot", "16", // 100ms slots. Alpenglow needs more than 56ms slot time; 8 ticks is 50ms.
	"--limit-ledger-size", "200000000", // Retain blocks for backfill and finality checks.
}

// CTF v0.17.0 rewrites a package-level config template during Solana startup.
var validatorStart sync.Mutex

// NewLocalValidator starts a local Solana validator via CTF Docker.
// It injects DefaultValidatorFlags and fixes the CTF ChainID propagation bug.
// Shared by contract tests (DeployAllPrograms) and integration tests.
func NewLocalValidator(ctx context.Context, input *blockchain.Input) (*blockchain.Output, error) {
	input.Type = "solana"
	if input.Image == "" {
		// Match the native image built by make build-solana-validator-image.
		input.Image = "solana-validator:agave-4.4.1"
	}
	input.DockerCmdParamsOverrides = append(DefaultValidatorFlags, input.DockerCmdParamsOverrides...)

	// Assign a random free port when not explicitly set to avoid collisions
	// when multiple tests run in parallel (CTF defaults to a fixed port 8999).
	// Reserve 2 ports: CTF binds both the RPC port (N) and WebSocket port (N+1).
	if input.Port == "" {
		ports, err := freeport.Take(2)
		if err != nil {
			return nil, fmt.Errorf("allocate free port: %w", err)
		}
		input.Port = strconv.Itoa(ports[0])
	}

	validatorStart.Lock()
	out, err := blockchain.NewBlockchainNetwork(input)
	validatorStart.Unlock()
	if err != nil {
		return nil, fmt.Errorf("failed to create Solana blockchain network: %w", err)
	}
	// CTF's newSolana does not propagate ChainID to the Output, fix it here.
	if out.ChainID == "" {
		out.ChainID = input.ChainID
	}
	return out, nil
}

// SetupLocalSolNode starts a local Solana validator via CTF Docker and returns the RPC URL.
// No programs are loaded; use DeployAllPrograms when Anchor programs are needed.
func SetupLocalSolNode(t *testing.T) string {
	t.Helper()
	ctx := t.Context()

	net, err := NewLocalValidator(ctx, &blockchain.Input{
		ContractsDir: t.TempDir(),
		PublicKey:    blockchain.DefaultSolanaPublicKey,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		if net.Container != nil {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := net.Container.Terminate(cleanupCtx); err != nil {
				t.Logf("warning: failed to terminate container: %v", err)
			}
		}
	})

	return net.Nodes[0].ExternalHTTPUrl
}
