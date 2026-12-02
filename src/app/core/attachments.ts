// The one multipart route: openapi cannot describe a file part, so the generated client has no upload endpoint.
import type { Attachment } from './generated'
import { coreApi } from './coreApi'

export interface UploadArg {
  file: Blob
  /** The file's name as the user sees it; sent as the part's filename. */
  name: string
  chatId?: string
  source?: 'pdf'
}

export const attachmentsApi = coreApi.injectEndpoints({
  endpoints: (build) => ({
    uploadAttachment: build.mutation<Attachment, UploadArg>({
      query: ({ file, name, chatId, source }) => {
        const body = new FormData()
        body.append('file', file, name)
        if (chatId !== undefined) body.append('chatId', chatId)
        if (source !== undefined) body.append('source', source)
        return { url: '/api/attachments', method: 'POST', body }
      },
      invalidatesTags: []
    }),
    // The text the model reads, as core extracted it; the generated client would parse it as JSON.
    attachmentText: build.query<string, { id: string }>({
      query: ({ id }) => ({
        url: `/api/attachments/${encodeURIComponent(id)}/content`,
        responseHandler: 'text'
      }),
      providesTags: []
    })
  })
})

export const { useUploadAttachmentMutation, useAttachmentTextQuery } = attachmentsApi
