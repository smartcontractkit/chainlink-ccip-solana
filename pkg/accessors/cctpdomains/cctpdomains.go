// Package cctpdomains registers the Solana CCTP domain table so validate-config can check Solana chains offline.
// Only the token verifier binary imports it.
package cctpdomains

import (
	chainsel "github.com/smartcontractkit/chain-selectors"
	"github.com/smartcontractkit/chainlink-ccv/verifier/pkg/token/cctp"

	"github.com/smartcontractkit/chainlink-ccip-solana/pkg/accessors"
)

func init() {
	cctp.RegisterBaseDomainTable(chainsel.FamilySolana, accessors.CCTPDomain)
}
