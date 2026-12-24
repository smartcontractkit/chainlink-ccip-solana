import { Command } from 'commander'
import { PublicKey } from '@solana/web3.js'
import setup from '../../config/index.ts'
import { findProgramData } from './_shared.ts'

export default new Command()
  .description(
    'Initialize the example_ccip_receiver program (signer must be the program upgrade authority)'
  )
  .option('--router <pubkey>', 'router program address (defaults to the configured router)')
  .action(async function (this: Command) {
    const {
      programs: { exampleReceiver: receiver },
      config,
      txLogger,
    } = await setup(this)

    if (!receiver) {
      console.error('Missing example receiver program. Please check your configuration.')
      process.exit(1)
    }

    const { router: routerOption } = this.opts<{ router?: string }>()
    const router = routerOption ? new PublicKey(routerOption) : config.programs.router
    if (!router) {
      console.error('No router address: pass --router or configure `router` for this env.')
      process.exit(1)
    }

    console.debug(`\nInitializing example_ccip_receiver with router: ${router.toBase58()}...`)

    const txSig = await receiver.methods
      .initialize(router)
      .accountsPartial({
        program: receiver.programId,
        programData: findProgramData(receiver.programId),
      })
      .rpc()

    txLogger(txSig)
  })
