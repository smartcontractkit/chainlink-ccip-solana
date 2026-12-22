package main

import (
	"fmt"
	"os"

	"github.com/smartcontractkit/chainlink-ccv/bootstrap"
	cmd "github.com/smartcontractkit/chainlink-ccv/cmd/verifier"
	"github.com/smartcontractkit/chainlink-ccv/verifier/pkg/vsecrets"

	// The solana accessor also implements the CCTP chain codec for Solana.
	_ "github.com/smartcontractkit/chainlink-ccip-solana/pkg/accessors"             // solana accessor driver
	_ "github.com/smartcontractkit/chainlink-ccip-solana/pkg/accessors/cctpdomains" // solana base CCTP domains, for validate-config
)

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "ccv" {
		// The CLI loads the verifier secrets itself from the token verifier's path (it runs before
		// bootstrap.Run, so the service factory has not loaded them yet).
		cmd.RunCCVCLI(os.Args[1:], vsecrets.TokenVerifierSecretsPathEnv, vsecrets.DefaultTokenVerifierSecretsPath)
		return
	}

	if len(os.Args) >= 2 && os.Args[1] == "validate-config" {
		cmd.RunValidateConfig(os.Args[2:], cmd.NewTokenVerifierServiceFactory())
		return
	}

	err := bootstrap.Run(
		"TokenVerifier",
		cmd.NewTokenVerifierServiceFactory(),
	)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Failed to run token verifier: %v\n", err)
		os.Exit(1)
	}
}
