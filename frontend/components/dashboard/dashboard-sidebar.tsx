'use client'

import { useEffect, useState } from 'react'
import { cn } from '@/lib/utils'
import { Network, Settings, Users } from 'lucide-react'
import Link from 'next/link'
import { usePathname } from 'next/navigation'
import { getJwtRole } from '@/lib/auth'

const navItems = [
  {
    href: '/dashboard',
    label: 'Peers Controller',
    icon: Network,
    prefix: '>_',
  },
  {
    href: '/dashboard/users',
    label: 'Users Controller',
    icon: Users,
    prefix: '>_',
  },
]

const settingsItem = {
  href: '/dashboard/settings',
  label: 'Settings',
  icon: Settings,
  prefix: '>_',
}

export function DashboardSidebar() {
  const pathname = usePathname()
  const [isAdmin, setIsAdmin] = useState(false)

  useEffect(() => {
    setIsAdmin(getJwtRole() === 'admin')
  }, [])

  // The static export uses trailingSlash, so pathname is usually "/dashboard/".
  const normalizedPath = pathname.replace(/\/+$/, '') || '/'
  const items = isAdmin ? [...navItems, settingsItem] : navItems

  return (
    <aside className="w-64 border-r border-border bg-black/20 flex flex-col">
      {/* Navigation Section */}
      <div className="flex-1 p-4">
        <div className="text-[10px] uppercase tracking-widest text-muted-foreground mb-4">
          [ MODULES ]
        </div>

        <nav className="space-y-1">
          {items.map((item) => {
            const isActive =
              item.href === '/dashboard'
                ? normalizedPath === '/dashboard' || normalizedPath === '/peers'
                : normalizedPath === item.href

            return (
              <Link
                key={item.href}
                href={item.href}
                prefetch={false}
                className={cn(
                  'flex items-center gap-3 px-3 py-2.5 rounded-sm transition-all duration-200',
                  'text-sm font-mono uppercase tracking-wider',
                  isActive
                    ? 'bg-primary/10 text-primary border border-primary/30 shadow-[0_0_10px_rgba(32,201,151,0.1)]'
                    : 'text-muted-foreground hover:text-foreground hover:bg-secondary border border-transparent'
                )}
              >
                <span className="text-xs opacity-50">{item.prefix}</span>
                <item.icon className="w-4 h-4" />
                <span className="text-xs">{item.label}</span>
              </Link>
            )
          })}
        </nav>
      </div>

      <div className="p-4 border-t border-border">
        <div className="text-[10px] text-muted-foreground/50 font-mono">
          <div>INTERFACE: wg0</div>
        </div>
      </div>
    </aside>
  )
}
