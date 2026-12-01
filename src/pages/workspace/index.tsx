import { useEffect } from 'react'
import { useNavigate } from 'react-router-dom'

import type { FolderMeta } from '@/types/domain'
import { useViewRoute, type ViewRoute } from '@/hooks/use-view-route'
import { paths } from '@/lib/paths'
import { useSharedRoute } from '@/pages/shared'
import { useLibraryStore } from '@/stores/library'
import { ReaderWorkspace } from '@/pages/workspace/container/reader'

/** Walk up to the nearest non-deleted ancestor folder, or `null` (Biblioteca root). */
function nearestLiveFolder(folderId: string | null, folders: FolderMeta[]): string | null {
  const byId = new Map(folders.map(folder => [folder.id, folder]))
  const seen = new Set<string>()
  let current = folderId
  while (current && !seen.has(current)) {
    seen.add(current)
    const folder = byId.get(current)
    if (!folder) return null
    if (!folder.deletedAt) return folder.id
    current = folder.parentId
  }
  return null
}

/** The app has one layout, the Leitor; a layout saved before (Colunas, Comandos, Foco) is ignored. */
function Layout({ route }: { route: ViewRoute }) {
  return <ReaderWorkspace route={route} />
}

function SharedWorkspace({ shareId }: { shareId: string }) {
  return <Layout route={useSharedRoute(shareId)} />
}

export default function WorkspacePage() {
  const route = useViewRoute()
  const navigate = useNavigate()
  const redirectTarget = useLibraryStore(state => {
    if (route.view === 'doc' || route.view === 'entry') {
      const file = state.files.find(item => item.id === route.fileId)
      if (!file?.deletedAt) return null
      const liveFolder = nearestLiveFolder(file.folderId, state.folders)
      if (liveFolder) return paths.folder(liveFolder)
      return route.view === 'entry' ? paths.entries : paths.library
    }
    if (route.view === 'folder' && route.folderId) {
      const folder = state.folders.find(item => item.id === route.folderId)
      if (!folder?.deletedAt) return null
      const liveParent = nearestLiveFolder(folder.parentId, state.folders)
      return paths.folder(liveParent)
    }
    return null
  })
  useEffect(() => {
    if (redirectTarget) navigate(redirectTarget, { replace: true })
  }, [navigate, redirectTarget])
  return route.view === 'shared' && route.shareId ? <SharedWorkspace key={route.shareId} shareId={route.shareId} /> : <Layout route={route} />
}
