import { useCallback, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Modal } from './Modal'
import { Button } from './ui'

export type ConfirmDialogProps = {
  open: boolean
  title?: string
  message: string
  confirmLabel?: string
  cancelLabel?: string
  danger?: boolean
  onConfirm: () => void
  onCancel: () => void
}

export function ConfirmDialog({
  open,
  title,
  message,
  confirmLabel,
  cancelLabel,
  danger,
  onConfirm,
  onCancel,
}: ConfirmDialogProps) {
  const { t } = useTranslation()
  return (
    <Modal
      open={open}
      onClose={onCancel}
      title={title ?? t('confirm.title')}
      width={440}
      footer={
        <>
          <Button type="button" onClick={onCancel} data-testid="confirm-dialog-cancel">
            {cancelLabel ?? t('confirm.cancel')}
          </Button>
          <Button
            type="button"
            variant={danger ? 'danger' : 'primary'}
            onClick={onConfirm}
            data-testid="confirm-dialog-proceed"
          >
            {confirmLabel ?? t('confirm.proceed')}
          </Button>
        </>
      }
    >
      <p className="text-[14px] text-ink-2">{message}</p>
    </Modal>
  )
}

type PendingConfirm = {
  message: string
  title?: string
  confirmLabel?: string
  danger?: boolean
  resolve: (ok: boolean) => void
}

export function useConfirmDialog() {
  const [pending, setPending] = useState<PendingConfirm | null>(null)
  const pendingRef = useRef<PendingConfirm | null>(null)
  pendingRef.current = pending

  const ask = useCallback((message: string, opts?: { title?: string; confirmLabel?: string; danger?: boolean }): Promise<boolean> => {
    if (pendingRef.current) {
      pendingRef.current.resolve(false)
    }
    return new Promise<boolean>((resolve) => {
      setPending({ message, title: opts?.title, confirmLabel: opts?.confirmLabel, danger: opts?.danger, resolve })
    })
  }, [])

  const finish = useCallback((ok: boolean) => {
    const cur = pendingRef.current
    pendingRef.current = null
    setPending(null)
    cur?.resolve(ok)
  }, [])

  const dialog = (
    <ConfirmDialog
      open={pending !== null}
      title={pending?.title}
      confirmLabel={pending?.confirmLabel}
      message={pending?.message ?? ''}
      danger={pending?.danger}
      onCancel={() => finish(false)}
      onConfirm={() => finish(true)}
    />
  )

  return { ask, dialog }
}
