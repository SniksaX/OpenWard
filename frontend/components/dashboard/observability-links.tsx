'use client'

import { useEffect, useState } from 'react'
import { Activity, Bell, Gauge } from 'lucide-react'
import { getJwtRole } from '@/lib/auth'
import { buildObservabilityUrls, type ObservabilityTarget } from '@/lib/observability-links'

type ObservabilityLinks = ReturnType<typeof buildObservabilityUrls>

const items: { target: ObservabilityTarget; label: string; icon: typeof Gauge }[] = [
  { target: 'grafana', label: 'GRAFANA', icon: Gauge },
  { target: 'prometheus', label: 'PROMETHEUS', icon: Activity },
  { target: 'alertmanager', label: 'ALERTMANAGER', icon: Bell },
]

export function ObservabilityLinks() {
  const [links, setLinks] = useState<ObservabilityLinks | null>(null)

  useEffect(() => {
    if (getJwtRole() !== 'admin') {
      return
    }
    setLinks(buildObservabilityUrls(window.location.hostname))
  }, [])

  if (links === null) {
    return null
  }

  return (
    <div className="flex items-center gap-4">
      {items.map((item) => {
        const Icon = item.icon
        return (
          <a
            key={item.target}
            href={links[item.target]}
            target="_blank"
            rel="noopener noreferrer"
            aria-label={`Open ${item.label} in a new tab`}
            className="flex items-center gap-2 text-xs uppercase tracking-widest text-muted-foreground hover:text-foreground transition-colors"
          >
            <Icon className="w-3.5 h-3.5" />
            {item.label}
          </a>
        )
      })}
    </div>
  )
}
