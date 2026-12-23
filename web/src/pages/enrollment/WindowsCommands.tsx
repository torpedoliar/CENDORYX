import { useMemo, type ReactNode } from 'react'
import { CheckCircle2, Copy, Download, ShieldAlert } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '../../components/ui'
import type { ApiIssuedEnrollmentToken } from '../../lib/api'
import { useToast } from '../../app/toast'
import { buildWindowsEnrollCommands, buildWindowsEnrollScript } from '../../lib/windowsEnrollment'

export function WindowsMsiWarning() {
  const { t } = useTranslation()
  return (
    <div role="note" data-testid="windows-msi-blocker-banner" className="rounded-card border border-safety/50 bg-safety-soft p-4 text-[12px] text-safety-ink">
      <div className="flex items-start gap-2 font-semibold">
        <ShieldAlert className="mt-[1px] size-4 shrink-0" aria-hidden />
        <span>{t('enrollLive.windows.msiBlockerTitle')}</span>
      </div>
      <p className="mt-1.5 leading-relaxed">{t('enrollLive.windows.msiBlockerBody')}</p>
    </div>
  )
}

/** Commands, .ps1 download and their warnings for one issued Windows token. `children` join the button row. */
export function WindowsIssuedCommands({ issued, children }: { issued: ApiIssuedEnrollmentToken; children?: ReactNode }) {
  const { t } = useTranslation()
  const toast = useToast()

  const commandsResult = useMemo(() => {
    try {
      return { ok: true as const, commands: buildWindowsEnrollCommands(issued), script: buildWindowsEnrollScript(issued) }
    } catch (e) {
      return { ok: false as const, error: e instanceof Error ? e.message : String(e) }
    }
  }, [issued])

  const isActive = issued.status === 'active'

  const copyCommands = () => {
    if (!commandsResult.ok || !isActive) return
    void navigator.clipboard?.writeText(commandsResult.commands.combinedCommand)
    toast({ tone: 'ok', title: t('common.copied') })
  }

  const downloadPs1 = () => {
    if (!commandsResult.ok || !isActive) return
    const { filename, content } = commandsResult.script
    const blob = new Blob([content], { type: 'text/plain;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = filename
    document.body.appendChild(a)
    a.click()
    a.remove()
    URL.revokeObjectURL(url)
    toast({ tone: 'ok', title: t('enrollLive.windows.ps1Downloaded', { file: filename }) })
  }

  const inactiveNotice =
    issued.status === 'revoked'
      ? t('enrollLive.windows.revokedNotice')
      : issued.status === 'exhausted'
        ? t('enrollLive.windows.exhaustedNotice')
        : issued.status === 'expired'
          ? t('enrollLive.windows.expiredNotice')
          : t('enrollLive.windows.inactiveNotice')

  return (
    <>
      {!commandsResult.ok && (
        <p role="alert" data-testid="windows-payload-error" className="rounded-ctl border border-danger/30 bg-danger-soft px-3 py-2 text-[12px] text-danger">
          {t('enrollLive.windows.invalidPayload', { message: commandsResult.error })}
        </p>
      )}

      {commandsResult.ok && (
        <div className="space-y-2 rounded-ctl border border-line bg-sunken p-3 text-[12px]">
          <p className="flex items-center gap-1.5 font-semibold text-ink-2">
            <CheckCircle2 className="size-3.5 shrink-0" aria-hidden />
            {t('enrollLive.windows.step1Title')}
          </p>
          <p className="font-semibold text-ink-2">{t('enrollLive.windows.step2Title')}</p>
          <pre
            data-testid="windows-enroll-commands"
            className="overflow-x-auto rounded-ctl border border-line bg-surface p-3 font-mono text-[11px] leading-relaxed text-ink whitespace-pre-wrap break-all"
          >
            {commandsResult.commands.combinedCommand}
          </pre>
        </div>
      )}

      {isActive ? (
        commandsResult.ok && (
          <p className="text-[12px] font-medium text-safety-ink">{t('enrollLive.windows.ephemeralHint')}</p>
        )
      ) : (
        <p
          className="text-[12px] font-medium text-danger"
          data-testid={issued.status === 'revoked' ? 'windows-revoked-notice' : 'windows-status-notice'}
        >
          {inactiveNotice}
        </p>
      )}

      {!issued.id && (
        <p role="alert" data-testid="windows-missing-id-notice" className="text-[12px] text-danger">
          {t('enrollLive.windows.revokeMissingId')}
        </p>
      )}

      <div className="flex flex-wrap gap-2">
        {commandsResult.ok && (
          <>
            <Button variant="primary" data-testid="windows-copy-commands" disabled={!isActive} onClick={copyCommands}>
              <Copy className="size-4" />
              {t('enrollLive.windows.copyCommands')}
            </Button>
            <Button data-testid="windows-download-ps1" disabled={!isActive} onClick={downloadPs1}>
              <Download className="size-4" />
              {t('enrollLive.windows.downloadPs1')}
            </Button>
          </>
        )}
        {children}
      </div>

      {commandsResult.ok && (
        <p className="rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-[11px] text-safety-ink" data-testid="windows-ps1-delete-warning">
          {t('enrollLive.windows.ps1DeleteWarning', { file: commandsResult.script.filename })}
        </p>
      )}
    </>
  )
}
