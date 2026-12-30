#!/usr/bin/env bash
# Explicit release artifact allowlist. Keep this list limited to independently
# deployable programs; helper crates such as base_token_pool and ccip_common are
# implementation libraries, not release artifacts. New programs are not added
# automatically: update this list deliberately when release support is intended.
#
# usage: list_programs.sh [staging-build]
# "staging-build" leaves out the programs that shared staging does not deploy.
# lombard_token_pool is one of them; its own `staging` feature selects a Lombard environment.
set -euo pipefail

case "${1:-}" in
  "") exclude='^$' ;;
  staging-build) exclude='^(arbitrary_cpi_proxy|lombard_token_pool|test_.*)$' ;;
  *) echo "usage: $0 [staging-build]" >&2; exit 2 ;;
esac

grep -vE "$exclude" <<'PROGRAMS'
arbitrary_cpi_proxy
burnmint_token_pool
ccip_offramp
ccip_router
cctp_token_pool
committee_verifier
example_ccip_receiver
example_ccip_receiver_v2
example_ccip_sender
example_ccip_sender_v2
executor
fee_quoter
lockrelease_token_pool
lombard_token_pool
rmn_remote
test_ccip_invalid_receiver
test_ccip_receiver
test_program
PROGRAMS
