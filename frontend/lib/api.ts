import type {
  ClaimRequest,
  CreatePeerPayload,
  CreatePeerResponse,
  CreateUserPayload,
  LoginResponse,
  MappedPeer,
  Peer,
  PeerConfigResponse,
  PeersResponse,
  SettingKey,
  SettingsResponse,
  SettingsUpdateResponse,
  StreamTokenResponse,
  User,
} from '@/lib/types'
import { formatLastSeen, stripRevokedSuffix } from '@/lib/utils'

export const API_URL = process.env.NEXT_PUBLIC_API_URL || ''

export class ApiError extends Error {
  readonly status: number
  readonly body: string
  readonly reasons: string[]

  constructor(status: number, body: string) {
    let message = body || `HTTP ${status}`
    let reasons: string[] = []
    try {
      const parsed = JSON.parse(body) as { error?: string; reasons?: unknown }
      if (parsed.error) message = parsed.error
      if (Array.isArray(parsed.reasons)) {
        reasons = parsed.reasons.filter((reason): reason is string => typeof reason === 'string')
      }
    } catch {
      // keep raw body
    }
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.body = body
    this.reasons = reasons
  }
}

export function isApiError(err: unknown): err is ApiError {
  return err instanceof ApiError
}

function handleUnauthorized() {
  if (typeof window === 'undefined') return
  localStorage.removeItem('token')
  if (window.location.pathname !== '/') {
    window.location.href = '/'
  }
}

async function fetchWrapper<T>(endpoint: string, options: RequestInit = {}): Promise<T> {
  const token = typeof window !== 'undefined' ? localStorage.getItem('token') : null
  const headers = new Headers(options.headers || {})

  if (token) {
    headers.set('Authorization', `Bearer ${token}`)
  }

  if (!headers.has('Content-Type') && !(options.body instanceof FormData)) {
    headers.set('Content-Type', 'application/json')
  }

  const response = await fetch(`${API_URL}${endpoint}`, { ...options, headers })

  if (!response.ok) {
    if (response.status === 401) {
      handleUnauthorized()
    }
    const errorBody = await response.text()
    throw new ApiError(response.status, errorBody || response.statusText)
  }

  return response.json() as Promise<T>
}

export const api = {
  login: (email?: string, password?: string) =>
    fetchWrapper<LoginResponse>('/api/login', { method: 'POST', body: JSON.stringify({ email, password }) }),

  register: (data: CreateUserPayload) =>
    fetchWrapper<{ message: string }>('/api/createUser', { method: 'POST', body: JSON.stringify(data) }),

  identify: () =>
    fetchWrapper<Record<string, unknown>>('/api/auth/identify', { method: 'GET' }),

  claim: (data: ClaimRequest) =>
    fetchWrapper<LoginResponse>('/api/auth/claim', { method: 'POST', body: JSON.stringify(data) }),

  getUsers: () =>
    fetchWrapper<User[]>('/api/users', { method: 'GET' }),

  getPeers: () =>
    fetchWrapper<PeersResponse>('/api/peers', { method: 'GET' }),

  getPeerConfig: (publicKey: string) =>
    fetchWrapper<PeerConfigResponse>(`/api/peers/${encodeURIComponent(publicKey)}/config`, { method: 'GET' }),

  revokePeer: (publicKey: string) =>
    fetchWrapper<{ message: string }>(`/api/peers/${encodeURIComponent(publicKey)}`, { method: 'DELETE' }),

  createPeer: (data: CreatePeerPayload) =>
    fetchWrapper<CreatePeerResponse>('/api/createPeer', { method: 'POST', body: JSON.stringify(data) }),

  getStreamToken: () =>
    fetchWrapper<StreamTokenResponse>('/api/streamToken', { method: 'POST' }),

  getSettings: () =>
    fetchWrapper<SettingsResponse>('/api/settings', { method: 'GET' }),

  updateSetting: (key: SettingKey, value: string) =>
    fetchWrapper<SettingsUpdateResponse>(`/api/settings/${encodeURIComponent(key)}`, {
      method: 'PUT',
      body: JSON.stringify({ value }),
    }),

  // Revokes every token issued to the caller. Not routed through fetchWrapper:
  // the 204 response has no JSON body and a 401 must not trigger a redirect.
  logout: async (): Promise<void> => {
    const token = typeof window !== 'undefined' ? localStorage.getItem('token') : null
    if (!token) return
    await fetch(`${API_URL}/api/logout`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${token}` },
    })
  },
}

export const mapPeer = (p: Peer | null | undefined): MappedPeer | null => {
  if (!p) return null
  return {
    id: String(p.id ?? p.public_key),
    operatorId: p.user_id == null ? null : String(p.user_id),
    identifier: p.name || 'Unknown',
    ip: stripRevokedSuffix(p.ip_address || '0.0.0.0'),
    pubKey: p.public_key || '',
    role: p.network_role || 'guest',
    device: p.device_type || 'server',
    rxTraffic: p.transfer_rx || 0,
    txTraffic: p.transfer_tx || 0,
    status: p.status === 'active' ? 'idle' : 'offline',
    lastSeen: formatLastSeen(p.last_handshake || 0),
    endpoint: p.last_endpoint || 'AWAITING_CONNECTION',
    handshake: p.last_handshake || 0,
  }
}
