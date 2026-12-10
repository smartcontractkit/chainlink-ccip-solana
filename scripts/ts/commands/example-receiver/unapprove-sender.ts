import { Command } from 'commander'
import { BN } from '@anchor-lang/core'
import setup from '../../config/index.ts'
import { findApprovedSender, parseChainSelector, parseRemoteSender } from './_shared.ts'

export default new Command()
  .description('Unapprove a remote sender for a source chain on the example_ccip_receiver (owner only)')
  .argument('<chain-selector>', 'CCIP chain selector of the source chain')
  .argument('<sender>', 'remote sender address: 0x-prefixed hex (e.g. EVM) or base58 (e.g. SVM)')
  .action(async function (this: Command, chainSelectorArg: string, senderArg: string) {
    const {
      programs: { exampleReceiver: receiver },
      txLogger,
    } = await setup(this)

    if (!receiver) {
      console.error('Missing example receiver program. Please check your configuration.')
      process.exit(1)
    }

    const chainSelector = parseChainSelector(chainSelectorArg)
    const sender = parseRemoteSender(senderArg)
    const [approvedSender] = findApprovedSender(receiver.programId, chainSelector, sender)

    console.debug(
      `\nUnapproving sender 0x${sender.toString('hex')} on chain ${chainSelector} (PDA: ${approvedSender.toBase58()})...`
    )

    const txSig = await receiver.methods
      .unapproveSender(new BN(chainSelector.toString()), sender)
      .accountsPartial({ approvedSender })
      .rpc()

    txLogger(txSig)
  })
