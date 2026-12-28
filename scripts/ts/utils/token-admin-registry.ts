import { BorshAccountsCoder, convertIdlToCamelCase, type IdlAccounts } from '@anchor-lang/core'

import type { CcipRouter } from '../../../contracts/target/types/ccip_router.ts'
import routerIdl from '../../../contracts/target/idl/ccip_router.json' with { type: 'json' }

export type TokenAdminRegistry = IdlAccounts<CcipRouter>['tokenAdminRegistry']

/** Account sizes (discriminator included) of the TokenAdminRegistry layouts, see ccip-common. */
const TAR_V2_SIZE = 170
const TAR_V3_SIZE = 172
const TAR_LATEST_SIZE = 173
/** Offset of the `accountResolutionEnabled` byte. */
const TAR_RESOLUTION_OFFSET = 169

const tarCoder = new BorshAccountsCoder(convertIdlToCamelCase(routerIdl as CcipRouter))

/**
 * Decode a TokenAdminRegistry account of any layout version, independently of `--ccip-version`: a
 * mint has a single registry, shared by its 1.6 and 2.0 lanes, and its layout depends only on when
 * it was last written.
 *
 * Each layout appends fields to the previous one, so older accounts are zero-padded to the latest
 * size, applying the same defaults as the program does.
 */
export function decodeTokenAdminRegistry(data: Buffer): TokenAdminRegistry {
  const padded = Buffer.alloc(Math.max(data.length, TAR_LATEST_SIZE))
  data.copy(padded)

  // v3 stored an enum in the resolution byte, where 2 means enabled without the extra LUT entries
  const isV3Skip = data.length === TAR_V3_SIZE && data[TAR_RESOLUTION_OFFSET] === 2
  if (isV3Skip) padded[TAR_RESOLUTION_OFFSET] = 1

  const tar = tarCoder.decode<TokenAdminRegistry>('tokenAdminRegistry', padded)
  if (isV3Skip) tar.skipLookupTableAdditionalEntries = true
  if (data.length <= TAR_V2_SIZE) tar.interfaceVersion = 1
  return tar
}
