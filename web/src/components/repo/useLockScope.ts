import { useEffect, useState } from 'react'
import { getProject } from '../../api/endpoints'
import type { LockScope } from '../../api/models'

// The project's file-lock scope. `loading` is true until the request settled;
// callers should not render scope-dependent controls meanwhile. A project that
// omits lock_scope is branch-scoped (matches NormalizeLockScope); a failed
// request falls back to 'global' (the server default).
export function useLockScope(org: string, project: string): { scope: LockScope; loading: boolean } {
  const [state, setState] = useState<{ scope: LockScope; loading: boolean }>({ scope: 'global', loading: true })
  useEffect(() => {
    let active = true
    setState({ scope: 'global', loading: true })
    void (async () => {
      let scope: LockScope = 'global'
      try {
        const found = await getProject(org, project)
        if (found && found.lock_scope !== 'global') scope = 'branch'
      } catch {
        scope = 'global'
      }
      if (active) setState({ scope, loading: false })
    })()
    return () => {
      active = false
    }
  }, [org, project])
  return state
}
