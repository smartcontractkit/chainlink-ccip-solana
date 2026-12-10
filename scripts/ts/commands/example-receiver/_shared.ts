import { PublicKey } from '@solana/web3.js'
import { bs58 } from '@anchor-lang/core/dist/cjs/utils/bytes/index.js'
import type { Program } from '@anchor-lang/core'
import type { ExampleCcipReceiver } from '../../../../contracts/target/types/example_ccip_receiver.ts'

const BPF_LOADER_UPGRADEABLE = new PublicKey('BPFLoaderUpgradeab1e11111111111111111111111')

// Solana caps each PDA seed at 32 bytes, and the sender is used as a single seed.
const MAX_SENDER_ADDRESS_LEN = 32

/**
 * Parses a remote sender address: `0x`-prefixed hex (e.g. an EVM address) or base58 (e.g. an SVM address).
 */
export function parseRemoteSender(input: string): Buffer {
  let bytes: Buffer
  if (/^0x/i.test(input)) {
    const hex = input.slice(2)
    if (hex.length % 2 !== 0 || !/^[0-9a-f]*$/i.test(hex)) {
      throw new Error(`Invalid hex sender: ${input}`)
    }
    bytes = Buffer.from(hex, 'hex')
  } else {
    try {
      bytes = Buffer.from(bs58.decode(input))
    } catch {
      throw new Error(`Invalid sender: ${input}. Must be 0x-prefixed hex or a base58 address`)
    }
  }
  if (bytes.length === 0 || bytes.length > MAX_SENDER_ADDRESS_LEN) {
    throw new Error(`Sender must be between 1 and ${MAX_SENDER_ADDRESS_LEN} bytes, got ${bytes.length}`)
  }
  return bytes
}

export function parseChainSelector(input: string): bigint {
  if (!/^\d+$/.test(input)) {
    throw new Error(`Invalid chain selector: ${input}. Must be an unsigned integer`)
  }
  const selector = BigInt(input)
  if (selector >= 1n << 64n) {
    throw new Error(`Chain selector out of u64 range: ${input}`)
  }
  return selector
}

/** Derives the `approved_ccip_sender` PDA: [seed, chain_selector (u64 LE), sender.len() (u8), sender]. */
export function findApprovedSender(
  programId: PublicKey,
  chainSelector: bigint,
  sender: Buffer
): [PublicKey, number] {
  const selector = Buffer.alloc(8)
  selector.writeBigUInt64LE(chainSelector)
  return PublicKey.findProgramAddressSync(
    [Buffer.from('approved_ccip_sender'), selector, Buffer.from([sender.length]), sender],
    programId
  )
}

export function findProgramData(programId: PublicKey): PublicKey {
  return PublicKey.findProgramAddressSync([programId.toBuffer()], BPF_LOADER_UPGRADEABLE)[0]
}

export type ExampleReceiver = Program<ExampleCcipReceiver>
