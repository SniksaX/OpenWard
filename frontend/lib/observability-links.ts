export const OBSERVABILITY_PORTS = {
  grafana: 3000,
  prometheus: 9090,
  alertmanager: 9093,
} as const

export type ObservabilityTarget = keyof typeof OBSERVABILITY_PORTS

export function buildObservabilityUrl(
  hostname: string,
  target: ObservabilityTarget
): string {
  const host = hostname.trim()
  if (host === '') {
    return ''
  }
  const formatted = host.includes(':') ? `[${host}]` : host
  return `http://${formatted}:${OBSERVABILITY_PORTS[target]}/`
}

export function buildObservabilityUrls(hostname: string) {
  return {
    grafana: buildObservabilityUrl(hostname, 'grafana'),
    prometheus: buildObservabilityUrl(hostname, 'prometheus'),
    alertmanager: buildObservabilityUrl(hostname, 'alertmanager'),
  }
}
