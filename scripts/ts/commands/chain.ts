import { Command, Option } from 'commander'
import chalk from 'chalk'
import Table from 'cli-table3'
import { setupWithoutConfig } from '../config/index.ts'
import {
  directoryUrl,
  environmentOf,
  fetchChain,
  fetchChains,
  fetchCommitteeVerifier,
  fetchLanes,
  resolveChain,
  type Chain,
  type ChainDetail,
  type ContractVersion,
  type Environment,
  type Lane,
} from '../utils/ccip-directory.ts'

export default new Command()
  .description('Look up a chain selector and its CCIP Directory metadata')
  .argument('<name>', 'full or short chain name, selector or chain ID')
  .addOption(new Option('--lane <chain>', 'also show the lanes to and from this chain').conflicts('lanes'))
  .option('--lanes', 'also show all lanes to and from the chain')
  .option('--fee-tokens', 'also show the fee tokens')
  .option('--json', 'print JSON, including inactive contract versions')
  .addHelpText(
    'after',
    `
Short names follow the global --env flag: "mainnet" envs pick mainnet, any other
(including the default) picks testnet/devnet. Full names and selectors work with any env.

Examples:
  --env mainnet chain eth               # Ethereum mainnet
  chain sol                             # Solana devnet
  chain solana-mainnet
  chain 5009297550715157269
  --env mainnet chain eth --lane sol
  chain solana --lanes --json`
  )
  .action(async function (this: Command, name: string) {
    setupWithoutConfig(this)

    const { env, lane, lanes: allLanes, feeTokens, json } = this.optsWithGlobals()

    const chains = await fetchChains()
    // Report lookup failures as a plain CLI error instead of a stack trace
    const resolve = (candidates: Chain[], query: string, environment: Environment) => {
      try {
        return resolveChain(candidates, query, environment)
      } catch (err) {
        return this.error(`error: ${(err as Error).message}`)
      }
    }

    const chain = resolve(chains, name, environmentOf(env))
    const selector = chain.chainSelector
    const remote = lane
      ? resolve(
          chains.filter((c) => c.environment === chain.environment),
          lane,
          chain.environment as Environment
        )
      : undefined
    if (remote?.chainSelector === selector) this.error('error: --lane must name a different chain')

    const [detail, committeeVerifier, lanes] = await Promise.all([
      fetchChain(selector),
      fetchCommitteeVerifier(selector),
      remote || allLanes ? lanesOf(selector, remote?.chainSelector) : undefined,
    ])

    const url = directoryUrl(detail.chain)

    if (json) {
      const result = { ...detail, committeeVerifier, directoryUrl: url, lanes }
      console.info(JSON.stringify(result, null, 2))
      return
    }

    console.info(chainTable(detail.chain, url))
    console.info(contractsTable(detail, committeeVerifier))
    if (feeTokens) console.info(feeTokensTable(detail))
    if (lanes) console.info(lanesTable(lanes, selector, chains))
  })

/** Outbound lanes followed by inbound ones, optionally restricted to a single remote chain. */
async function lanesOf(selector: string, remote?: string): Promise<Lane[]> {
  const [outbound, inbound] = await Promise.all([
    fetchLanes({ sourceChainSelector: selector, ...(remote && { destChainSelector: remote }) }),
    fetchLanes({ destChainSelector: selector, ...(remote && { sourceChainSelector: remote }) }),
  ])
  return [...outbound, ...inbound]
}

function chainTable(chain: Chain, url: string): string {
  const table = new Table()
  table.push(
    { Chain: chalk.bold(chain.displayName) },
    { Name: chain.name },
    { Selector: chalk.yellowBright(chain.chainSelector) },
    { 'Chain ID': chain.chainId },
    { Family: chain.chainFamily },
    { Environment: chain.environment },
    ...(chain.deprecated ? [{ Status: chalk.red('deprecated') }] : []),
    { Directory: chalk.gray(url) }
  )
  return table.toString()
}

function contractsTable({ chainConfig }: ChainDetail, committeeVerifier?: string): string {
  const table = new Table({ head: ['Contract', 'Address', 'Version'], style: { head: ['bold'] } })

  const rows: [string, ContractVersion[] | null | undefined][] = [
    ['Router', chainConfig.router],
    ['RMN', chainConfig.rmn],
    ['Token admin registry', chainConfig.tokenAdminRegistry],
    ['Committee verifier', committeeVerifier ? [{ address: committeeVerifier, isActive: true }] : null],
    ['Registry module owner', chainConfig.registryModule],
    ['Token pool factory', chainConfig.tokenPoolFactory],
    ['Fee quoter', chainConfig.feeQuoter],
    ['BurnMint token pool', chainConfig.tokenPoolPrograms?.burnMint],
    ['LockRelease token pool', chainConfig.tokenPoolPrograms?.lockRelease],
  ]

  for (const [label, versions] of rows) {
    const current = versions?.find((v) => v.isActive) ?? versions?.[0]
    if (current) table.push([label, chalk.cyan(current.address), current.version ?? ''])
  }
  return table.toString()
}

function feeTokensTable({ chainConfig, chainMetadata }: ChainDetail): string {
  const table = new Table({ head: ['Fee token', 'Address'], style: { head: ['bold'] } })
  const native = chainMetadata.nativeCurrency?.symbol
  if (native) table.push([native, chalk.gray('native')])
  for (const token of chainConfig.feeTokens ?? []) {
    table.push([token.tokenSymbol ?? '', chalk.cyan(token.tokenAddress)])
  }
  return table.toString()
}

function lanesTable(lanes: Lane[], selector: string, chains: Chain[]): string {
  if (lanes.length === 0) return chalk.gray('No lanes found')

  const names = new Map(chains.map((c) => [c.chainSelector, c.displayName]))
  const table = new Table({
    head: ['Direction', 'Remote chain', 'OnRamp', 'OffRamp', 'Version', 'Status'],
    style: { head: ['bold'], compact: true },
  })

  for (const lane of lanes) {
    const outbound = lane.sourceChainSelector === selector
    const remote = outbound ? lane.destChainSelector : lane.sourceChainSelector
    table.push([
      outbound ? 'outbound' : 'inbound',
      names.get(remote) ?? remote,
      chalk.cyan(lane.onRampAddress),
      chalk.cyan(lane.offRampAddress),
      lane.version,
      lane.status === 'OPERATIONAL' ? chalk.green(lane.status) : chalk.yellow(lane.status),
    ])
  }
  return table.toString()
}
