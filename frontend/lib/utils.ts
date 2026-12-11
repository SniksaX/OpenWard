import { clsx, type ClassValue } from 'clsx'
import { twMerge } from 'tailwind-merge'

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}

/** Format a byte counter (WireGuard transfer_rx/tx) for display. */
export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let value = bytes
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit += 1
  }
  return `${value.toFixed(unit === 0 ? 0 : 1)} ${units[unit]}`
}

/** Relative "last seen" for a WireGuard handshake unix timestamp. */
export function formatLastSeen(handshakeUnix: number): string {
  if (!Number.isFinite(handshakeUnix) || handshakeUnix <= 0) return 'NEVER'
  const seconds = Math.max(0, Math.floor(Date.now() / 1000 - handshakeUnix))
  if (seconds < 60) return `${seconds}s ago`
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${minutes}m ago`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${hours}h ago`
  return `${Math.floor(hours / 24)}d ago`
}

/** Revoked peers keep an internal "10.0.0.1-rev-N" IP in the database. */
export function stripRevokedSuffix(ip: string): string {
  return ip.replace(/(?:-rev-\d+)+$/, '')
}
