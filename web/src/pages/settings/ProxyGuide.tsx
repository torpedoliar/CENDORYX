import { useRef, useState, type ChangeEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Download, Trash2, Upload } from 'lucide-react'
import { Badge, Button, Segmented } from '../../components/ui'
import type { ApiInstanceNetwork } from '../../lib/api'

type Proxy = 'zoraxy' | 'npm'

function hostOf(url: string): string {
  try { return url ? new URL(url).hostname : '' } catch { return '' }
}

function portOf(addr: string | undefined, fallback: string): string {
  if (!addr) return fallback
  const i = addr.lastIndexOf(':')
  return i >= 0 && i < addr.length - 1 ? addr.slice(i + 1) : fallback
}

function splitAgentHost(v: string): { host: string; port: string } {
  const m = /^\[?([^\]]+?)\]?(?::(\d+))?$/.exec(v.trim())
  return m ? { host: m[1], port: m[2] ?? '8443' } : { host: '', port: '8443' }
}

function fmtDate(v?: string): string {
  return v ? v.slice(0, 10) : '—'
}

const MAX_CA_PEM_BYTES = 64 * 1024

function countCertBlocks(pem: string): number {
  return (pem.match(/-----BEGIN CERTIFICATE-----/g) ?? []).length
}

/**
 * Reverse proxy guide (pilot plan Task 3): the Zoraxy and Nginx Proxy Manager steps, filled
 * in from the network settings being edited and the server's real listeners, so the admin
 * copies values instead of working them out.
 */
export function ProxyGuide({ draft, network, savedCA = '', onUpdateCA }: {
  draft: { dashboard_url: string; dashboard_internal_url: string; agent_host: string; trusted_proxies: string; agent_apk_ca_pem?: string }
  network: ApiInstanceNetwork | null
  savedCA?: string
  onUpdateCA?: (pem: string) => void
}) {
  const { t } = useTranslation()
  const [proxy, setProxy] = useState<Proxy>('zoraxy')
  const [caError, setCaError] = useState('')
  const [caNotice, setCaNotice] = useState('')
  const fileInputRef = useRef<HTMLInputElement | null>(null)
  const agent = splitAgentHost(draft.agent_host)
  const v = {
    dashHost: hostOf(draft.dashboard_url) || 'mdm.example.com',
    agentHost: agent.host || 'mdm-agent.example.com',
    agentPort: agent.port,
    upstream: hostOf(draft.dashboard_internal_url) || t('instance.guide.serverIp'),
    dashPort: portOf(network?.dashboard_listen, '8080'),
    agentListenPort: portOf(network?.agent_listen, '8443'),
    proxyIp: draft.trusted_proxies.split(/[\s,;]+/).filter(Boolean)[0] || t('instance.guide.proxyIp'),
  }
  const steps = Array.from({ length: proxy === 'zoraxy' ? 6 : 5 }, (_, i) => t(`instance.guide.${proxy}.${i + 1}`, v))

  const downloadCA = () => {
    if (!network?.server_ca_pem) return
    const url = URL.createObjectURL(new Blob([network.server_ca_pem], { type: 'application/x-pem-file' }))
    const a = document.createElement('a')
    a.href = url
    a.download = 'cendoryx-agent-server-ca.pem'
    a.click()
    URL.revokeObjectURL(url)
  }

  const currentCA = (draft.agent_apk_ca_pem ?? '').trim()
  const certCount = countCertBlocks(currentCA)
  const caDirty = currentCA !== savedCA.trim()

  const handleFileChange = async (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    e.target.value = ''
    setCaError('')
    setCaNotice('')
    if (!file) return
    if (file.size > MAX_CA_PEM_BYTES) {
      setCaError(t('instance.cert.caTooLarge'))
      return
    }
    const text = (await file.text()).trim()
    if (/PRIVATE KEY/i.test(text)) {
      setCaError(t('instance.cert.caPrivateKeyRejected'))
      return
    }
    if (!/-----BEGIN CERTIFICATE-----[\s\S]+-----END CERTIFICATE-----/.test(text)) {
      setCaError(t('instance.cert.caInvalidPem'))
      return
    }
    onUpdateCA?.(text)
    setCaNotice(t('instance.cert.caReadyToSave'))
  }

  const clearCA = () => {
    setCaError('')
    setCaNotice(savedCA.trim() ? t('instance.cert.caClearedToSave') : '')
    onUpdateCA?.('')
  }

  return (
    <div className="space-y-4">
      {network && (
        <div className="rounded-ctl border border-line bg-sunken p-3 text-[12px]">
          <div className="mb-2 flex items-center gap-2">
            <h2 className="title-card">{t('instance.cert.title')}</h2>
            <span className="text-ink-3">{network.managed_pki ? t('instance.cert.managed') : t('instance.cert.files')}</span>
            {network.server_ca_pem && (
              <Button type="button" className="ml-auto" onClick={downloadCA}><Download className="size-4" />{t('instance.cert.download')}</Button>
            )}
          </div>
          <dl className="grid gap-x-4 gap-y-1 sm:grid-cols-[max-content_1fr]">
            <dt className="text-ink-3">{t('instance.cert.agentUrl')}</dt>
            <dd className="font-mono break-all" data-testid="agent-url">{network.agent_public_url || '—'}</dd>
            <dt className="text-ink-3">{t('instance.cert.pins')}</dt>
            <dd className="font-mono break-all" data-testid="spki-pin">{network.server_spki_pins.join(', ') || '—'}</dd>
            <dt className="text-ink-3">{t('instance.cert.leafHosts')}</dt>
            <dd className="font-mono break-all" data-testid="leaf-hosts">{network.leaf_hosts.join(', ') || '—'}</dd>
            <dt className="text-ink-3">{t('instance.cert.expiry')}</dt>
            <dd>{t('instance.cert.expiryValue', { leaf: fmtDate(network.leaf_not_after), ca: fmtDate(network.server_ca_not_after), device: fmtDate(network.device_ca_not_after) })}</dd>
            <dt className="text-ink-3">{t('instance.cert.listeners')}</dt>
            <dd className="font-mono">{network.dashboard_listen}{network.agent_listen ? ` · ${network.agent_listen}` : ''}</dd>
          </dl>
        </div>
      )}
      {onUpdateCA && (
        <div className="rounded-ctl border border-line bg-sunken p-3 text-[12px] space-y-2" data-testid="agent-apk-ca-card">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="title-card">{t('instance.cert.caUploadTitle')}</h2>
            <span data-testid="agent-apk-ca-status">
              <Badge tone={certCount > 0 ? 'ok' : 'neutral'}>
                {certCount > 0 ? t('instance.cert.caConfigured', { count: certCount }) : t('instance.cert.caNotConfigured')}
              </Badge>
            </span>
          </div>
          <p className="text-ink-3">{t('instance.cert.caUploadHint')}</p>
          <div className="flex flex-wrap items-center gap-2">
            <input
              ref={fileInputRef}
              type="file"
              accept=".pem,.crt,.cer,application/x-pem-file,application/pkix-cert"
              aria-label={t('instance.cert.caUploadButton')}
              data-testid="agent-apk-ca-file"
              className="sr-only"
              onChange={(e) => void handleFileChange(e)}
            />
            <Button type="button" size="sm" onClick={() => fileInputRef.current?.click()} data-testid="agent-apk-ca-upload-btn">
              <Upload className="size-3.5" />{t('instance.cert.caUploadButton')}
            </Button>
            {(certCount > 0 || savedCA.trim() !== '') && (
              <Button type="button" size="sm" variant="ghost" onClick={clearCA} data-testid="agent-apk-ca-clear">
                <Trash2 className="size-3.5" />{t('instance.cert.caClearButton')}
              </Button>
            )}
          </div>
          {caError && <p role="alert" className="text-danger" data-testid="agent-apk-ca-error">{caError}</p>}
          {!caError && (caNotice || caDirty) && (
            <p className="text-safety-ink" data-testid="agent-apk-ca-notice">
              {caNotice || (currentCA ? t('instance.cert.caReadyToSave') : t('instance.cert.caClearedToSave'))}
            </p>
          )}
        </div>
      )}
      <div>
        <div className="mb-2 flex flex-wrap items-center gap-2">
          <h2 className="title-card">{t('instance.guide.title')}</h2>
          <div className="ml-auto">
            <Segmented label={t('instance.guide.title')} value={proxy} onChange={setProxy} options={[
              { value: 'zoraxy', label: 'Zoraxy' },
              { value: 'npm', label: 'Nginx Proxy Manager' },
            ]} />
          </div>
        </div>
        <ol className="list-decimal space-y-1.5 pl-5 text-[13px] text-ink-2" data-testid="proxy-guide">
          {steps.map((s, i) => <li key={i}>{s}</li>)}
        </ol>
        <p className="mt-2 text-[12px] text-ink-3">{t('instance.guide.note')}</p>
      </div>
    </div>
  )
}
