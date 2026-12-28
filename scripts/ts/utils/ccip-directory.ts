/**
 * Client for the API behind the CCIP Directory (https://ccip.chain.link).
 *
 * Chain selectors are kept as strings everywhere: they are u64 values and
 * exceed `Number.MAX_SAFE_INTEGER`.
 */

const API_URL = 'https://api.ccip.chain.link/v2'
const DIRECTORY_URL = 'https://ccip.chain.link'
const TIMEOUT_MS = 15_000

export type Chain = {
  name: string
  displayName: string
  chainSelector: string
  chainId: string
  chainFamily: string
  environment: string
  deprecated: boolean
}

export type ContractVersion = {
  address: string
  type?: string | null
  version?: string | null
  isActive: boolean
}

type Contracts = ContractVersion[] | null

export type FeeToken = {
  tokenAddress: string
  tokenSymbol: string | null
}

export type ChainDetail = {
  chain: Chain
  // Which contracts are present depends on the chain family.
  chainConfig: {
    router?: Contracts
    rmn?: Contracts
    feeQuoter?: Contracts
    tokenAdminRegistry?: Contracts
    registryModule?: Contracts
    tokenPoolFactory?: Contracts
    tokenPoolPrograms?: { burnMint?: Contracts; lockRelease?: Contracts } | null
    feeTokens?: FeeToken[] | null
  }
  chainMetadata: {
    nativeCurrency?: { symbol: string } | null
  }
}

export type Lane = {
  sourceChainSelector: string
  destChainSelector: string
  onRampAddress: string
  offRampAddress: string
  version: string
  status: string
}

type Verifier = {
  addresses: { chainSelector: string; address: string }[]
  metadata: { name: string }
}

async function getJson<T>(path: string): Promise<T> {
  const url = `${API_URL}/${path}`
  const res = await fetch(url, { signal: AbortSignal.timeout(TIMEOUT_MS) })
  if (!res.ok) throw new Error(`CCIP Directory API returned ${res.status} for ${url}`)
  return res.json() as Promise<T>
}

export async function fetchChains(): Promise<Chain[]> {
  return (await getJson<{ chains: Chain[] }>('chains')).chains
}

export function fetchChain(selector: string): Promise<ChainDetail> {
  return getJson<ChainDetail>(`chains/${selector}`)
}

export async function fetchLanes(filter: {
  sourceChainSelector?: string
  destChainSelector?: string
}): Promise<Lane[]> {
  return (await getJson<{ lanes: Lane[] }>(`lanes?${new URLSearchParams(filter)}`)).lanes
}

/** Address of the default committee verifier on the given chain, if it has one. */
export async function fetchCommitteeVerifier(selector: string): Promise<string | undefined> {
  const { verifiers } = await getJson<{ verifiers: Verifier[] }>('verifiers')
  return verifiers
    .find((v) => v.metadata.name === 'Committee Verifier (Default)')
    ?.addresses.find((a) => a.chainSelector === selector)?.address
}

export function directoryUrl(chain: Chain): string {
  return `${DIRECTORY_URL}/${chain.environment}/networks/${chain.chainSelector}`
}

function normalize(s: string): string {
  return s.trim().toLowerCase().replace(/[\s_-]+/g, '-')
}

export type Environment = 'mainnet' | 'testnet'

/** Network implied by the global `--env` flag: every non-mainnet env targets testnets/devnets. */
export function environmentOf(env: string): Environment {
  return env.includes('mainnet') ? 'mainnet' : 'testnet'
}

/** Short names whose canonical chain names can't be derived by appending the environment. */
const SHORT_NAMES: [aliases: string[], names: Record<Environment, string>][] = [
  [['ethereum', 'eth'], { mainnet: 'ethereum-mainnet', testnet: 'ethereum-testnet-sepolia' }],
  [['solana', 'sol'], { mainnet: 'solana-mainnet', testnet: 'solana-devnet' }],
  [
    ['arbitrum', 'arb'],
    { mainnet: 'ethereum-mainnet-arbitrum-1', testnet: 'ethereum-testnet-sepolia-arbitrum-1' },
  ],
  [
    ['optimism', 'op'],
    { mainnet: 'ethereum-mainnet-optimism-1', testnet: 'ethereum-testnet-sepolia-optimism-1' },
  ],
  [['base'], { mainnet: 'ethereum-mainnet-base-1', testnet: 'ethereum-testnet-sepolia-base-1' }],
  [['avalanche', 'avax'], { mainnet: 'avalanche-mainnet', testnet: 'avalanche-testnet-fuji' }],
  [['bsc', 'bnb'], { mainnet: 'binance_smart_chain-mainnet', testnet: 'binance_smart_chain-testnet' }],
  [['polygon', 'pol', 'matic'], { mainnet: 'polygon-mainnet', testnet: 'polygon-testnet-amoy' }],
  [['xlayer', 'x-layer'], { mainnet: 'ethereum-mainnet-xlayer-1', testnet: 'ethereum-testnet-sepolia-xlayer-1' }],
]

/**
 * Find a chain by selector, name, display name, chain ID or partial name.
 *
 * Selectors and full names identify a chain on their own. Anything shorter is
 * looked up within `environment` only. Throws if nothing matches, or if the best
 * kind of match is ambiguous.
 */
export function resolveChain(chains: Chain[], input: string, environment: Environment): Chain {
  const query = normalize(input)
  // A suffixed short name (`arbitrum-mainnet`, `gnosis-testnet`) picks its own network
  const [, base = query, network = environment] = query.match(/^(.+)-(mainnet|testnet)$/) ?? []
  const short = SHORT_NAMES.find(([aliases]) => aliases.includes(base))?.[1][network as Environment]
  const inEnv = (c: Chain) => c.environment === environment
  const names = (c: Chain) => [c.name, c.displayName].map(normalize)
  // A query that says which network it means may match outside `environment`
  const namesNetwork = /mainnet|testnet|devnet|sepolia|hoodi|fuji|amoy/.test(query)

  // Ordered from most to least specific; the first tier with any match wins.
  const tiers: ((c: Chain) => boolean)[] = [
    (c) => c.chainSelector === query,
    (c) => normalize(c.name) === query,
    (c) => short !== undefined && c.name === short,
    (c) => inEnv(c) && (names(c).includes(query) || names(c).includes(`${query}-${environment}`)),
    (c) => namesNetwork && names(c).includes(query),
    (c) => inEnv(c) && normalize(c.chainId) === query,
    (c) => c.environment === network && names(c).some((n) => n.includes(base)),
  ]

  for (const matches of query ? tiers : []) {
    const found = chains.filter(matches)
    if (found.length === 1) return found[0]
    if (found.length > 1) {
      const list = found.map((c) => `  ${c.name}  (${c.displayName}, ${c.chainSelector})`).join('\n')
      throw new Error(`"${input}" matches more than one ${environment} chain:\n${list}`)
    }
  }
  throw new Error(`No ${environment} chain found matching "${input}"`)
}
