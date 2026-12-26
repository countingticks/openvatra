import { useEffect, useRef, useState } from 'react'
import { useRecognizePagesMutation, useUploadAttachmentMutation } from '@app/core/attachments'
import { useDeleteAttachmentMutation, type Attachment } from '@app/core/generated'
import type { PlatformStorage } from '@app/platform/platform'
import { usePlatform } from '@app/platform/usePlatform'
import { sendErrorMessage } from './composerMachine'
import { filesKey, isLeft, parseAttachments, sameBox, wasTakenFrom, type Box } from './composerStorage'
import { linkToDisk, readForUpload, recognizeBy, sizeError } from './fileReading'
import { isImageFile, prepareImage } from './imageFile'

export interface ComposerFile {
  /** React key, stable for the chip's life. */
  key: string
  name: string
  size: number
  /** An image chip: known from the name while uploading, from the attachment once done. */
  image: boolean
  status: 'uploading' | 'done' | 'error'
  /** status 'done' */
  attachment?: Attachment
  /** status 'error' */
  error?: string
  /** status 'uploading': how far the text recognition is. */
  note?: string
  /** status 'done': what of the file wasn't read. */
  warning?: string
}

const MAX_FILES = 10

const doneChip = (attachment: Attachment): ComposerFile => ({
  key: crypto.randomUUID(),
  name: attachment.name,
  size: attachment.size,
  image: attachment.kind === 'image',
  status: 'done',
  attachment
})

interface Uploaded {
  attachment: Attachment
  /** The SHA-256 of the picked file's bytes; none for an image, which isn't linked to its place on disk. */
  hash?: () => Promise<string>
  /** What of a PDF wasn't read. */
  warning?: string
}

/** The chips, and the box they belong to. */
interface Shown extends Box {
  files: ComposerFile[]
  /** Counts the changes of box: the same one shown again has lost what was uploading. */
  visit: number
}

/**
 * The chips of the message box for one chat: each file uploads as soon as it is added, the done ones are kept in
 * `storage` per chat (like the draft), and `settled` gives the ids a send needs once every upload has finished, or null
 * when another chat was shown meanwhile.
 */
export function useComposerFiles(
  chatId: string | undefined,
  storage: PlatformStorage
): {
  files: ComposerFile[]
  add(files: File[]): void
  remove(key: string): void
  fill(forChatId: string | undefined, attachments: Attachment[]): void
  settled(): Promise<Attachment[] | null>
  clear(forChatId: string | undefined): void
} {
  const { files: platformFiles } = usePlatform()
  const [upload] = useUploadAttachmentMutation()
  const [recognizePages] = useRecognizePagesMutation()
  const [deleteAttachment] = useDeleteAttachmentMutation()
  // Chips removed while still uploading: their upload is deleted once it answers.
  const removed = useRef(new Set<string>())
  const key = filesKey(chatId)
  const [shown, setShown] = useState<Shown>(() => ({
    key,
    storage,
    files: parseAttachments(storage.get(key)).map(doneChip),
    visit: 0
  }))
  // The PDFs being read, by chip.
  const readings = useRef(new Map<string, AbortController>())
  // The list as of the last change, read by uploads that finish later and by `settled`.
  const latest = useRef(shown)
  // Uploads still running, per chat.
  const pending = useRef(new Map<string, Set<Promise<void>>>())

  // Another chat: its stored chips. Done while rendering, so the old chips never show there.
  let current = shown
  if (!sameBox(shown, { key, storage })) {
    // A new chat that was made temporary keeps its chips as they are, those still uploading too.
    const same = shown.key === key && wasTakenFrom(storage, shown.storage)
    current = {
      key,
      storage,
      files: same ? shown.files : parseAttachments(storage.get(key)).map(doneChip),
      visit: shown.visit + 1
    }
    setShown(current)
  }
  useEffect(() => {
    latest.current = current
  })

  // Another chat in the same box: what the chat before is reading would be dropped. No cleanup on purpose: the box
  // going away leaves the reading running, and its result is stored.
  useEffect(() => {
    for (const [fileKey, reading] of readings.current) if (!isShown(fileKey)) reading.abort()
  }, [key, storage])

  /** Chip keys are unique, so a chat no longer shown has none that matches. */
  function isShown(fileKey: string): boolean {
    return latest.current.files.some((file) => file.key === fileKey)
  }

  function show(files: ComposerFile[]): void {
    latest.current = { ...latest.current, files }
    setShown(latest.current)
  }

  /** Replaces the shown chat's chips, and stores the done ones at once. */
  function commit(files: ComposerFile[]): void {
    show(files)
    const done = files.flatMap((file) => (file.attachment ? [file.attachment] : []))
    latest.current.storage.set(latest.current.key, done.length === 0 ? null : JSON.stringify(done))
  }

  /** Changes a chip; the result for one that is shown no longer is dropped. */
  const patch = (fileKey: string, change: Partial<ComposerFile>): void => {
    if (!isShown(fileKey)) return
    commit(latest.current.files.map((file) => (file.key === fileKey ? { ...file, ...change } : file)))
  }

  /** Not stored: a box that is gone must not write its old list over a newer one. */
  function setNote(fileKey: string, note: string): void {
    if (!isShown(fileKey)) return
    show(latest.current.files.map((file) => (file.key === fileKey ? { ...file, note } : file)))
  }

  function start(file: File, fileKey: string): void {
    const forKey = latest.current.key
    const send = async (): Promise<Uploaded | string> => {
      const chat = chatId ? { chatId } : {}
      if (isImageFile(file.name)) {
        const image = await prepareImage(file)
        if (!image.ok) return image.error
        return { attachment: await upload({ file: image.blob, name: file.name, ...chat }).unwrap() }
      }
      const stop = new AbortController()
      readings.current.set(fileKey, stop)
      const read = await readForUpload(file, {
        hashed: platformFiles !== undefined,
        signal: stop.signal,
        recognize: recognizeBy(recognizePages),
        onPage: (done, of) => setNote(fileKey, `Page ${done} of ${of}`)
      }).finally(() => readings.current.delete(fileKey))
      if (typeof read === 'string') return read
      const { blob, source, hash, warning } = read
      const attachment = await upload({ file: blob, name: file.name, source, ...chat }).unwrap()
      return { attachment, hash, warning }
    }
    const run = send().then(
      (result) => {
        if (typeof result === 'string') {
          removed.current.delete(fileKey)
          patch(fileKey, { status: 'error', error: result, note: undefined })
          return
        }
        const { attachment, hash, warning } = result
        // Nothing will send it: its chip was removed, or its chat is shown no longer or was a temporary one.
        if (removed.current.delete(fileKey) || !isShown(fileKey) || isLeft(latest.current.storage)) {
          // Fire and forget: a refused or failed delete leaves the file to the 24 h cleanup.
          void deleteAttachment({ id: attachment.id })
          return
        }
        const done = { status: 'done' as const, attachment, size: attachment.size, warning }
        patch(fileKey, { ...done, error: undefined, note: undefined })
        // Not awaited: neither the chip nor a send waits for it.
        if (platformFiles && hash) void linkToDisk(platformFiles, attachment.id, file, hash)
      },
      (error: unknown) => {
        removed.current.delete(fileKey)
        patch(fileKey, { status: 'error', error: sendErrorMessage(error), note: undefined })
      }
    )
    const set = pending.current.get(forKey) ?? new Set<Promise<void>>()
    pending.current.set(forKey, set)
    set.add(run)
    void run.then(() => set.delete(run))
  }

  return {
    files: current.files,
    add(added) {
      const next = [...latest.current.files]
      const uploads: { file: File; key: string }[] = []
      for (const file of added) {
        const chip: ComposerFile = {
          key: crypto.randomUUID(),
          name: file.name,
          size: file.size,
          image: isImageFile(file.name),
          status: 'uploading'
        }
        const error =
          next.filter((c) => c.status !== 'error').length >= MAX_FILES
            ? `A message can have at most ${MAX_FILES} files.`
            : sizeError(file)
        if (error !== null) {
          next.push({ ...chip, status: 'error', error })
        } else {
          next.push(chip)
          uploads.push({ file, key: chip.key })
        }
      }
      commit(next)
      uploads.forEach((u) => start(u.file, u.key))
    },
    remove(fileKey) {
      const chip = latest.current.files.find((file) => file.key === fileKey)
      if (chip?.attachment) void deleteAttachment({ id: chip.attachment.id })
      else if (chip?.status === 'uploading') removed.current.add(fileKey)
      readings.current.get(fileKey)?.abort()
      commit(latest.current.files.filter((file) => file.key !== fileKey))
    },
    fill(forChatId, attachments) {
      const forKey = filesKey(forChatId)
      if (!sameBox({ key: forKey, storage }, latest.current)) {
        storage.set(forKey, attachments.length === 0 ? null : JSON.stringify(attachments))
        return
      }
      commit(attachments.map(doneChip))
    },
    async settled() {
      const { key: forKey, visit } = latest.current
      for (;;) {
        const running = pending.current.get(forKey)
        if (!running || running.size === 0) break
        await Promise.all([...running])
      }
      if (latest.current.visit !== visit) return null
      return latest.current.files.flatMap((file) => (file.attachment ? [file.attachment] : []))
    },
    clear(forChatId) {
      const forKey = filesKey(forChatId)
      if (!sameBox({ key: forKey, storage }, latest.current)) {
        storage.set(forKey, null)
        return
      }
      commit([])
    }
  }
}
