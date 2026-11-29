import { apiCall } from '@/controllers/api.controller'

/** The space of the account in the App (spec 007, história 5; spec 008, FR-023), as the person and the owner see it. */
export interface AccountSpace {
  notes: number
  media: number
  /** Spec 008 (FR-023): active copy-shares from Drive/Local stored in R2 and counted toward the 10 GB quota. */
  shares?: number
  trash: number
  reserved: number
  used: number
  limit: number
  free: number
  warnAt: number
  checkedAt: string | null
}

export interface LargeItem {
  id: string
  name: string
  kind: string
  noteType: string | null
  noteBytes: number
  mediaBytes: number
  trashed: boolean
  folderPath: string
  /** Spec 008 (FR-023): present for kind === 'share_copy' items in "Liberar espaço". */
  shareId?: string
  itemId?: string
  sourcePlace?: string
  bytes?: number
  expiresAt?: string | null
}

export const getSpace = () => apiCall<AccountSpace>('GET', '/v1/space')
export const largestItems = async (): Promise<LargeItem[]> => (await apiCall<{ items: LargeItem[] }>('GET', '/v1/space/largest')).items
