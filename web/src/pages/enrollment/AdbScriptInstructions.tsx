import { useState } from 'react'
import { AlertTriangle, Copy } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '../../components/ui'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import { revokeEnrollmentToken, type ApiAdbScriptDownload, type ApiEnrollmentToken } from '../../lib/api'
import { fmtDateTime } from '../../lib/format'
import { formatUserError } from '../../lib/errors'
import { useToast } from '../../app/toast'

/**
 * How to run a downloaded ADB script, what to delete afterwards, and revoking its whole token batch.
 * `tokens`, when the page has the list, hides tokens that are no longer active. Key it by the batch.
 */
export function AdbScriptInstructions({ base, credentials, script, tokens, onRevoked }: {
  base: string
  credentials: RequestCredentials
  script: ApiAdbScriptDownload
  tokens?: ApiEnrollmentToken[]
  onRevoked?: () => Promise<unknown>
}) {
  const { t } = useTranslation()
  const toast = useToast()
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()
  const [revoking, setRevoking] = useState(false)
  const [revoked, setRevoked] = useState<string[]>([])
  const [failCause, setFailCause] = useState('')

  const activeIds = script.tokenIds.filter((id) => {
    if (revoked.includes(id)) return false
    const listed = tokens?.find((tok) => tok.id === id)
    return !listed || listed.status === 'active'
  })

  const command = script.filename.endsWith('.ps1')
    ? `powershell -ExecutionPolicy Bypass -File .\\${script.filename}`
    : `chmod 600 ./${script.filename} && bash ./${script.filename}`

  // A retry was already confirmed, so it does not ask again.
  const revokeBatch = async (retry = false) => {
    if (revoking || activeIds.length === 0) return
    const action = t('enrollLive.adbScript.revokeBatch', { count: activeIds.length })
    if (!retry && !(await askConfirm(t('enrollLive.adbScript.revokeBatchConfirm', { count: activeIds.length }), { danger: true, title: action, confirmLabel: action }))) return
    setRevoking(true)
    try {
      const settled = await Promise.allSettled(activeIds.map((id) => revokeEnrollmentToken(base, id, { credentials })))
      const done = activeIds.filter((_, i) => settled[i].status === 'fulfilled')
      setRevoked((prev) => [...prev, ...done])
      // Any token left over is still usable: warn instead of reporting success.
      const refused = settled.find((r) => r.status === 'rejected')
      setFailCause(refused ? formatUserError(refused.reason, t) : '')
      if (done.length === activeIds.length) toast({ tone: 'ok', title: t('enrollLive.adbScript.batchRevoked', { count: done.length }) })
      if (done.length > 0) await onRevoked?.()
    } catch (e) {
      toast({ tone: 'info', title: formatUserError(e, t) })
    } finally {
      setRevoking(false)
    }
  }

  const copy = () => {
    void navigator.clipboard?.writeText(command)
    toast({ tone: 'ok', title: t('common.copied') })
  }

  return (
    <div data-testid="adb-script-instructions" className="space-y-2 rounded-ctl border border-line bg-sunken p-3 text-[12px]">
      {confirmDialog}
      <div className="flex items-center justify-between gap-2">
        <span className="label-mech">{t('enrollLive.adbScript.runTitle')}</span>
        {script.expiresAt && (
          <span className="font-mono text-[11px] text-ink-3">
            {t('enrollLive.adbScript.tokenMeta', { count: script.deviceCount, expires: fmtDateTime(Date.parse(script.expiresAt)) })}
          </span>
        )}
      </div>
      <div className="flex items-center gap-2">
        <code className="min-w-0 flex-1 overflow-x-auto rounded-ctl border border-line bg-surface px-2.5 py-1.5 font-mono text-[11px] text-ink">
          {command}
        </code>
        <Button size="sm" onClick={copy}>
          <Copy className="size-3.5" />{t('enrollLive.adbScript.copyCommand')}
        </Button>
      </div>
      <p className="text-[11px] text-ink-2">{t('enrollLive.adbScript.prereqReminder')}</p>
      <p className="text-[11px] text-ink-3">{t('enrollLive.adbScript.leftoverWarning', { file: script.filename })}</p>
      {script.tokenIds.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line pt-2">
          {activeIds.length > 0 && failCause ? (
            <div role="alert" data-testid="adb-script-revoke-failed" className="flex w-full flex-wrap items-center gap-2 rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-safety-ink">
              <AlertTriangle className="size-4 shrink-0" aria-hidden />
              <span className="min-w-0 flex-1 font-semibold">{t('enrollLive.adbScript.revokeFailed', { count: activeIds.length })}</span>
              <Button size="sm" variant="danger" disabled={revoking} onClick={() => void revokeBatch(true)}>
                {revoking ? t('enrollLive.adbScript.revokingBatch') : t('enrollLive.adbScript.revokeRetry')}
              </Button>
              <p className="w-full whitespace-pre-line text-[11px]">{failCause}</p>
            </div>
          ) : activeIds.length > 0 ? (
            <Button size="sm" variant="danger" data-testid="adb-script-revoke-batch" disabled={revoking} onClick={() => void revokeBatch()}>
              {revoking ? t('enrollLive.adbScript.revokingBatch') : t('enrollLive.adbScript.revokeBatch', { count: activeIds.length })}
            </Button>
          ) : (
            <span className="text-[11px] text-ink-3">
              {revoked.length > 0 ? t('enrollLive.adbScript.batchRevoked', { count: revoked.length }) : t('enrollLive.adbScript.allBatchHandled')}
            </span>
          )}
        </div>
      )}
    </div>
  )
}
