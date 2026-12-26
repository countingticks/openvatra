// Small exports of ChatGPT and Claude, as their zips are: a conversations.json among other files. The dates are old,
// so their chats stand under Older on any day.
import { crc32 } from 'zlib'

/** A zip that only stores its entries. */
function zip(entries: Record<string, string>): Buffer {
  const files: Buffer[] = []
  const directory: Buffer[] = []
  let offset = 0
  for (const [name, text] of Object.entries(entries)) {
    const path = Buffer.from(name)
    const data = Buffer.from(text)
    // What both headers share, from "version needed" to "name length".
    const common = Buffer.alloc(26)
    common.writeUInt16LE(20, 0)
    common.writeUInt32LE(crc32(data), 10)
    common.writeUInt32LE(data.length, 14)
    common.writeUInt32LE(data.length, 18)
    common.writeUInt16LE(path.length, 22)

    const local = Buffer.alloc(4)
    local.writeUInt32LE(0x04034b50)
    files.push(local, common, path, data)

    const central = Buffer.alloc(6)
    central.writeUInt32LE(0x02014b50)
    central.writeUInt16LE(20, 4)
    const rest = Buffer.alloc(14)
    rest.writeUInt32LE(offset, 10)
    directory.push(central, common, rest, path)
    offset += local.length + common.length + path.length + data.length
  }
  const size = directory.reduce((sum, part) => sum + part.length, 0)
  const end = Buffer.alloc(22)
  end.writeUInt32LE(0x06054b50)
  end.writeUInt16LE(Object.keys(entries).length, 8)
  end.writeUInt16LE(Object.keys(entries).length, 10)
  end.writeUInt32LE(size, 12)
  end.writeUInt32LE(offset, 16)
  return Buffer.concat([...files, ...directory, end])
}

/** Unix seconds of noon on this day. */
const seconds = (year: number, month: number, day: number): number =>
  Date.UTC(year, month - 1, day, 12) / 1000

function gptChat(id: string, title: string, at: number, question: string, answer: string): object {
  const message = (role: string, text: string, time: number): object => ({
    author: { role },
    create_time: time,
    content: { content_type: 'text', parts: [text] }
  })
  return {
    id,
    title,
    create_time: at,
    update_time: at + 60,
    current_node: 'a',
    default_model_slug: 'gpt-4o',
    mapping: {
      root: { message: null, parent: null },
      q: { parent: 'root', message: message('user', question, at) },
      a: { parent: 'q', message: message('assistant', answer, at + 60) }
    }
  }
}

/** Two conversations, the newer one of May 2024; only its answer has the word "Ceahlău". */
export const chatGptExport = (): Buffer =>
  zip({
    'conversations.json': JSON.stringify([
      gptChat('g1', 'Old bread recipe', seconds(2024, 2, 3), 'How long does dough rise?', 'About two hours.'),
      gptChat('g2', 'Mountains nearby', seconds(2024, 5, 20), 'Where can I hike?', 'Try the Ceahlău massif.')
    ]),
    'user.json': '{}'
  })

export const chatGptDates = {
  'Mountains nearby': seconds(2024, 5, 20),
  'Old bread recipe': seconds(2024, 2, 3)
}

/** One conversation whose question came with a file. */
export const claudeExport = (): Buffer =>
  zip({
    'conversations.json': JSON.stringify([
      {
        uuid: 'c1',
        name: 'Plan review',
        created_at: '2024-01-10T12:00:00Z',
        updated_at: '2024-01-10T12:01:00Z',
        chat_messages: [
          {
            sender: 'human',
            text: 'Is this plan sound?',
            attachments: [{ file_name: 'plan.md', extracted_content: 'Ship on Friday.' }]
          },
          { sender: 'assistant', text: 'Friday is risky.' }
        ]
      }
    ]),
    'projects.json': '[]',
    'users.json': '[]'
  })
