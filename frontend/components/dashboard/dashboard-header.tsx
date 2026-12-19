'use client'

import { Clock, Database, LogOut } from 'lucide-react'
import { ObservabilityLinks } from './observability-links'
import { api } from '@/lib/api'
import Image from 'next/image'
import { useRouter } from 'next/navigation'
import { useEffect, useState } from 'react'

export function DashboardHeader() {
  const router = useRouter()
  const [time, setTime] = useState<string>('')

  useEffect(() => {
    const updateTime = () => {
      setTime(new Date().toISOString().replace('T', ' ').slice(0, 19) + ' UTC')
    }
    updateTime()
    const interval = setInterval(updateTime, 1000)
    return () => clearInterval(interval)
  }, [])

  const handleLogout = async () => {
    try {
      await api.logout()
    } catch {
      // The local session is cleared below even when the request fails.
    } finally {
      localStorage.removeItem('token')
      router.replace('/')
    }
  }

  return (
    <header className="h-14 border-b border-border bg-black/40 backdrop-blur-md flex items-center justify-between px-6">
      {/* Left - Logo */}
      <div className="flex items-center gap-3">
        <Image
          src="/openward-mark-gradient.svg"
          alt="OpenWard"
          width={32}
          height={32}
          className="h-8 w-8"
          priority
        />
        <span className="text-sm font-mono uppercase tracking-wider text-foreground">
          OPENWARD
        </span>
      </div>

      {/* Right - Tools, clock and logout */}
      <div className="flex items-center gap-6">
        <ObservabilityLinks />
        <div className="flex items-center gap-2">
          <Database className="w-3.5 h-3.5 text-muted-foreground" />
          <span className="text-xs uppercase tracking-widest text-muted-foreground">
            SQLITE
          </span>
        </div>

        <div className="flex items-center gap-2">
          <Clock className="w-3.5 h-3.5 text-accent" />
          <span className="text-xs font-mono text-accent">{time}</span>
        </div>

        <button
          type="button"
          onClick={handleLogout}
          className="flex items-center gap-2 text-xs uppercase tracking-widest text-muted-foreground hover:text-foreground transition-colors"
        >
          <LogOut className="w-3.5 h-3.5" />
          LOGOUT
        </button>
      </div>
    </header>
  )
}
