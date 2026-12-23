'use client'

import { CyberPanel, CyberPanelHeader, CyberButton } from '@/components/cyber'
import { AlertTriangle, Trash2 } from 'lucide-react'

interface NodeOperationsProps {
  onRevoke: () => void
  canRevoke?: boolean
}

export function NodeOperations({
  onRevoke,
  canRevoke = true,
}: NodeOperationsProps) {
  // A revoked peer has no operation left.
  if (!canRevoke) return null

  return (
    <CyberPanel className="h-full">
      <CyberPanelHeader
        title="[!] NODE_OPERATIONS"
        icon={<AlertTriangle className="w-4 h-4 text-warning" />}
      />

      <div className="p-4">
        <div className="grid gap-3 grid-cols-1">
          <button
            onClick={onRevoke}
            className="flex flex-col items-center gap-2 p-4 bg-destructive/10 border border-destructive/30 rounded-sm hover:bg-destructive/20 hover:border-destructive/50 transition-all"
          >
            <Trash2 className="w-5 h-5 text-destructive" />
            <span className="text-[10px] uppercase tracking-widest text-destructive">
              [!!!] REVOKE
            </span>
          </button>
        </div>

        <div className="mt-4 pt-4 border-t border-destructive/30">
          <CyberButton variant="danger" className="w-full" onClick={onRevoke}>
            [!!!] PERMANENT_REVOCATION_SEQUENCE
          </CyberButton>
          <p className="text-[10px] text-muted-foreground text-center mt-2">
            This action cannot be undone. The peer will be permanently removed.
          </p>
        </div>
      </div>
    </CyberPanel>
  )
}
