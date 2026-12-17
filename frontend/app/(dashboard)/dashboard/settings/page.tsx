'use client'

import { useCallback, useEffect, useState } from 'react'
import { motion } from 'framer-motion'
import { Settings as SettingsIcon, ShieldAlert } from 'lucide-react'
import { CyberBadge, CyberButton, CyberInput, CyberPanel, CyberPanelHeader } from '@/components/cyber'
import { api, isApiError } from '@/lib/api'
import { getJwtRole } from '@/lib/auth'
import type { SettingKey, SettingSource, SettingsResponse } from '@/lib/types'

const SETTING_ORDER: SettingKey[] = [
  'metrics_allowed_ips',
  'grafana_url',
  'prometheus_url',
  'alertmanager_url',
]

const SETTING_META: Record<SettingKey, { label: string; description: string; placeholder: string; helper: string }> = {
  metrics_allowed_ips: {
    label: 'Metrics Scraper Allowlist',
    description: 'IPv4 hosts that may read /metrics with METRICS_TOKEN.',
    placeholder: '10.200.200.20,10.200.200.60',
    helper: 'Comma-separated IPv4 hosts only, no CIDR, maximum 16. Hosts must be in hidden_server (10.200.200.16-49) or shared_server (10.200.200.50-99). The token is still required.',
  },
  grafana_url: {
    label: 'Grafana Button URL',
    description: 'Target of the header GRAFANA button.',
    placeholder: 'Leave empty for the default host and port',
    helper: 'Absolute http or https URL, maximum 2048 characters, no embedded credentials. Empty uses the current browser host and port 3000.',
  },
  prometheus_url: {
    label: 'Prometheus Button URL',
    description: 'Target of the header PROMETHEUS button.',
    placeholder: 'Leave empty for the default host and port',
    helper: 'Absolute http or https URL, maximum 2048 characters, no embedded credentials. Empty uses the current browser host and port 9090.',
  },
  alertmanager_url: {
    label: 'Alertmanager Button URL',
    description: 'Target of the header ALERTMANAGER button.',
    placeholder: 'Leave empty for the default host and port',
    helper: 'Absolute http or https URL, maximum 2048 characters, no embedded credentials. Empty uses the current browser host and port 9093.',
  },
}

function emptyDrafts(): Record<SettingKey, string> {
  return {
    metrics_allowed_ips: '',
    grafana_url: '',
    prometheus_url: '',
    alertmanager_url: '',
  }
}

function asDrafts(response: SettingsResponse): Record<SettingKey, string> {
  return {
    metrics_allowed_ips: response.settings.metrics_allowed_ips?.value ?? '',
    grafana_url: response.settings.grafana_url?.value ?? '',
    prometheus_url: response.settings.prometheus_url?.value ?? '',
    alertmanager_url: response.settings.alertmanager_url?.value ?? '',
  }
}

function sourceVariant(source: SettingSource): 'success' | 'info' | 'default' {
  if (source === 'db') return 'success'
  if (source === 'env') return 'info'
  return 'default'
}

function formatAuditTime(unixSeconds: number): string {
  return new Date(unixSeconds * 1000).toISOString().replace('T', ' ').slice(0, 19) + ' UTC'
}

export default function SettingsPage() {
  const [roleReady, setRoleReady] = useState(false)
  const [isAdmin, setIsAdmin] = useState(false)
  const [data, setData] = useState<SettingsResponse | null>(null)
  const [drafts, setDrafts] = useState<Record<SettingKey, string>>(emptyDrafts)
  const [errors, setErrors] = useState<Partial<Record<SettingKey, string[]>>>({})
  const [loadError, setLoadError] = useState('')
  const [saving, setSaving] = useState<SettingKey | null>(null)
  const [saved, setSaved] = useState<SettingKey | null>(null)

  const load = useCallback(async () => {
    setLoadError('')
    try {
      const response = await api.getSettings()
      setData(response)
      setDrafts(asDrafts(response))
    } catch (err) {
      setLoadError(err instanceof Error ? err.message : 'Failed to load settings')
    }
  }, [])

  useEffect(() => {
    const admin = getJwtRole() === 'admin'
    setIsAdmin(admin)
    setRoleReady(true)
    if (admin) {
      void load()
    }
  }, [load])

  const handleSave = async (key: SettingKey) => {
    setSaving(key)
    setSaved(null)
    setErrors((current) => {
      const next = { ...current }
      delete next[key]
      return next
    })
    try {
      await api.updateSetting(key, drafts[key])
      await load()
      setSaved(key)
    } catch (err) {
      let reasons: string[] = []
      if (isApiError(err)) {
        reasons = err.reasons.length > 0 ? err.reasons : [err.message]
      } else if (err instanceof Error) {
        reasons = [err.message]
      } else {
        reasons = ['Failed to save setting']
      }
      setErrors((current) => ({ ...current, [key]: reasons }))
    } finally {
      setSaving(null)
    }
  }

  if (!roleReady) {
    return <div className="p-6 text-primary font-mono animate-pulse">LOADING_SETTINGS...</div>
  }

  if (!isAdmin) {
    return (
      <div className="p-6">
        <div className="flex items-center gap-3 text-destructive font-mono text-xl mb-3">
          <ShieldAlert className="w-5 h-5" />
          [!] ADMIN_ACCESS_REQUIRED
        </div>
        <p className="text-sm text-muted-foreground">Settings are editable only by admin peers.</p>
      </div>
    )
  }

  return (
    <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} className="flex flex-col h-full">
      <div className="px-6 py-4 border-b border-border">
        <div className="flex items-center gap-3">
          <SettingsIcon className="w-9 h-9 text-primary p-2 bg-primary/10 border border-primary/30 rounded-sm" />
          <div>
            <h1 className="text-lg font-mono uppercase tracking-tighter">{'>_'} SETTINGS</h1>
            <p className="text-xs text-muted-foreground uppercase tracking-widest">
              Admin editable settings and audit trail
            </p>
          </div>
        </div>
      </div>

      <div className="p-6 space-y-6">
        {loadError && (
          <CyberPanel className="p-4 border-destructive/40">
            <div className="flex items-center justify-between gap-4">
              <span className="text-destructive font-mono text-xs uppercase tracking-widest">{loadError}</span>
              <CyberButton size="sm" variant="secondary" onClick={() => void load()}>
                Retry
              </CyberButton>
            </div>
          </CyberPanel>
        )}

        {!data && !loadError && (
          <div className="text-primary font-mono animate-pulse">LOADING_SETTINGS...</div>
        )}

        {data && SETTING_ORDER.map((key) => {
          const meta = SETTING_META[key]
          const view = data.settings[key]
          const fieldErrors = errors[key] ?? []
          return (
            <CyberPanel key={key} glow="mint">
              <CyberPanelHeader
                title={meta.label}
                icon={<SettingsIcon className="w-4 h-4 text-primary" />}
                className="justify-between"
              />
              <div className="p-4 space-y-4">
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <p className="text-xs text-muted-foreground">{meta.description}</p>
                  <CyberBadge variant={sourceVariant(view.source)}>Source: {view.source}</CyberBadge>
                </div>
                <CyberInput
                  label={`${key}`}
                  value={drafts[key]}
                  placeholder={meta.placeholder}
                  onChange={(event: React.ChangeEvent<HTMLInputElement>) => {
                    setSaved(null)
                    setDrafts((current) => ({ ...current, [key]: event.target.value }))
                  }}
                  className={fieldErrors.length > 0 ? 'border-destructive' : undefined}
                  aria-invalid={fieldErrors.length > 0}
                />
                <p className="text-[11px] text-muted-foreground">{meta.helper}</p>
                {fieldErrors.length > 0 && (
                  <ul className="text-xs text-destructive space-y-1 border border-destructive/30 bg-destructive/10 p-2">
                    {fieldErrors.map((reason, index) => (
                      <li key={`${key}-error-${index}`}>{reason}</li>
                    ))}
                  </ul>
                )}
                <div className="flex items-center gap-3">
                  <CyberButton
                    type="button"
                    size="sm"
                    disabled={saving === key}
                    onClick={() => void handleSave(key)}
                  >
                    {saving === key ? 'SAVING...' : 'SAVE SETTING'}
                  </CyberButton>
                  {saved === key && (
                    <span className="text-xs text-primary uppercase tracking-widest">Saved</span>
                  )}
                </div>
              </div>
            </CyberPanel>
          )
        })}

        {data && (
          <CyberPanel>
            <CyberPanelHeader
              title="Settings Audit (last 20)"
              icon={<ShieldAlert className="w-4 h-4 text-accent" />}
            />
            <div className="p-4 overflow-x-auto">
              {data.audit.length === 0 ? (
                <p className="text-xs text-muted-foreground">No settings changes recorded yet.</p>
              ) : (
                <table className="w-full text-left text-xs font-mono">
                  <thead className="text-muted-foreground uppercase tracking-widest">
                    <tr>
                      <th className="py-2 pr-4">Time</th>
                      <th className="py-2 pr-4">Key</th>
                      <th className="py-2 pr-4">Actor</th>
                      <th className="py-2 pr-4">Old</th>
                      <th className="py-2">New</th>
                    </tr>
                  </thead>
                  <tbody>
                    {data.audit.map((entry) => (
                      <tr key={entry.id} className="border-t border-border/60 align-top">
                        <td className="py-2 pr-4 whitespace-nowrap text-muted-foreground">
                          {formatAuditTime(entry.at)}
                        </td>
                        <td className="py-2 pr-4 text-primary">{entry.key}</td>
                        <td className="py-2 pr-4">{entry.actor}</td>
                        <td className="py-2 pr-4 break-all text-muted-foreground">
                          {entry.old_value === null ? 'none' : entry.old_value}
                        </td>
                        <td className="py-2 break-all">{entry.new_value === null ? 'none' : entry.new_value}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
            </div>
          </CyberPanel>
        )}
      </div>
    </motion.div>
  )
}
