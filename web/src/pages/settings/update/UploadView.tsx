import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowLeft, CircleArrowUp, FileCheck2, FileX2, Upload } from 'lucide-react'
import { Banner, Button, Card, CardHead, DowntimeCard, StatusBadge, Tile } from './shared'
import type { ApiStagedBundle } from '../../../lib/api'

const CODES = ['bundle_untrusted', 'bundle_damaged', 'bundle_wrong_product', 'bundle_wrong_platform', 'bundle_not_newer', 'bundle_needs_newer_server', 'bundle_too_large', 'update_running', 'upload_running', 'disk_low']

/** "Tanpa internet": choose one file, wait for verification, then see whether it is genuine. */
export function UploadView({ version, stage, notice, onFile, onCancel, onOther, onUpdate, onBack, onNewer }: {
  version: string
  notice?: string
  stage:
    | { k: 'upload' }
    | { k: 'verifying'; file: File }
    | { k: 'staged'; file: File; bundle: ApiStagedBundle }
    | { k: 'rejected'; file: File; code: string; place?: 'data' | 'program' | 'temp' | 'database' | string }
  onFile: (f: File) => void
  onCancel: () => void
  onOther: () => void
  onUpdate: (bundle: ApiStagedBundle, file: File) => void
  onBack: () => void
  onNewer: () => void
}) {
  const { t } = useTranslation()
  const k = (key: string, args?: Record<string, unknown>) => t('instance.updates.g.' + key, args)
  const input = useRef<HTMLInputElement>(null)
  const [drag, setDrag] = useState(false)
  const pick = (f: File | undefined) => { if (f) onFile(f) }

  if (stage.k === 'verifying') {
    return (
      <div className="space-y-4">
        <Card>
          <div className="flex items-start gap-3 p-4 sm:p-5">
            <Tile tone="warn" icon={FileCheck2} />
            <div className="min-w-0 flex-1">
              <h3 className="text-[16px] font-bold break-all">{stage.file.name}</h3>
              <p role="status" className="mt-1 text-[14px]">{k('upload.verifying')}</p>
              <p className="mt-2"><StatusBadge tone="warn" busy>{k('upload.checking')}</StatusBadge></p>
            </div>
          </div>
        </Card>
        <div className="flex flex-wrap gap-2">
          <Button type="button" size="lg" onClick={onCancel}>{k('upload.cancel')}</Button>
        </div>
      </div>
    )
  }

  if (stage.k === 'staged') {
    const b = stage.bundle
    return (
      <div className="space-y-4">
        <Card>
          <CardHead icon={FileCheck2} tone="ok" title={k('upload.genuine')} extra={<StatusBadge tone="ok">{k('upload.genuineWord')}</StatusBadge>} />
          <div className="p-4 sm:p-5">
            <p className="text-[14px] font-semibold break-all">{stage.file.name}</p>
            <p className="mt-1 text-[14px]">{k('upload.genuineText', { v: b.version })}</p>
            <p className="mt-1 text-[14px] text-ink-2">{k('upload.nothingChanged')}</p>
          </div>
        </Card>
        <DowntimeCard />
        <div className="flex flex-wrap gap-2">
          <Button type="button" variant="safety" size="lg" onClick={() => onUpdate(b, stage.file)}>
            <CircleArrowUp className="size-4" aria-hidden />{k('upload.update')}
          </Button>
          <Button type="button" size="lg" onClick={onOther}>{k('upload.other')}</Button>
        </div>
      </div>
    )
  }

  if (stage.k === 'rejected') {
    const why = CODES.includes(stage.code) ? stage.code : 'other'
    return (
      <div className="space-y-4">
        <Banner tone="danger" icon={FileX2} title={k('upload.rejectedTitle')}>
          <p>{k('upload.rejectedText')}</p>
        </Banner>
        <Card>
          <div className="p-4 text-[14px] sm:p-5">
            <p className="font-semibold break-all">{stage.file.name}</p>
            <p className="mt-1 text-ink-2">{why === 'disk_low' && stage.place && ['data', 'program', 'temp', 'database'].includes(stage.place) ? k('upload.' + ('loadPlace' + stage.place[0].toUpperCase() + stage.place.slice(1))) : k('upload.why_' + why)}</p>
            <ol className="mt-2 list-decimal space-y-1 pl-5">
              <li>{k('upload.rejected1')}</li>
              <li>{k('upload.rejected2')}</li>
            </ol>
            {why === 'bundle_needs_newer_server' && (
              <div className="mt-3"><Button type="button" size="sm" onClick={onNewer}>{k('upload.why_bundle_needs_newer_server')}</Button></div>
            )}
          </div>
        </Card>
        <div className="flex flex-wrap gap-2">
          <Button type="button" variant="primary" size="lg" onClick={onOther}>{k('upload.chooseOther')}</Button>
        </div>
      </div>
    )
  }

  return (
    <div className="space-y-4">
      {notice && notice !== 'upload_running' && notice !== 'update_running' ? (
        <p role="alert" className="rounded-ctl border border-danger/40 bg-danger-soft px-3 py-2 text-[14px] text-danger">{k('upload.why_' + (CODES.includes(notice) ? notice : 'other'))}</p>
      ) : notice ? (
        <p role="alert" className="rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-[14px] text-safety-ink">{k('upload.why_' + notice)}</p>
      ) : null}
      <Card>
        <CardHead icon={Upload} tone="info" title={k('upload.title')} />
        <div className="p-4 sm:p-5">
          <ol className="list-decimal space-y-1 pl-5 text-[14px]">
            <li>{k('upload.step1', { v: version || '?' })}</li>
            <li>{k('upload.step2')}</li>
            <li>{k('upload.step3')}</li>
          </ol>
          <label
            onDragOver={(e) => { e.preventDefault(); setDrag(true) }}
            onDragLeave={() => setDrag(false)}
            onDrop={(e) => { e.preventDefault(); setDrag(false); pick(e.dataTransfer.files?.[0]) }}
            className={'mt-4 flex cursor-pointer flex-col items-center gap-2 rounded-card border border-dashed px-4 py-8 text-center ' + (drag ? 'border-ink bg-sunken' : 'border-line-strong bg-paper hover:bg-sunken')}
          >
            <Upload className="size-7 text-ink-3" aria-hidden />
            <span className="text-[15px] font-bold">{k('upload.choose')}</span>
            <span className="text-[13px] text-ink-2">{k('upload.orDrop')}</span>
            <input ref={input} type="file" accept=".zip,.tar.gz,.tgz" className="sr-only" aria-label={k('upload.input')}
              onChange={(e) => { pick(e.target.files?.[0]); e.currentTarget.value = '' }} />
          </label>
        </div>
      </Card>
      <div className="flex flex-wrap gap-2">
        <Button type="button" size="lg" onClick={onBack}><ArrowLeft className="size-4" aria-hidden />{k('upload.back')}</Button>
      </div>
    </div>
  )
}

